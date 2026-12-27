package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Persistence must atomically replace bytes or leave the prior state intact.
type Persistence interface {
	Load() ([]byte, error)
	Save([]byte) error
}
type Engine struct {
	mu    sync.Mutex
	state State
	disk  Persistence
	now   func() time.Time
}

func NewEngine(p Persistence) (*Engine, error) {
	e := &Engine{state: NewState(), disk: p, now: time.Now}
	b, err := p.Load()
	if err != nil {
		return nil, err
	}
	if len(b) > 0 {
		if len(b) > MaxStateBytes {
			return nil, errors.New("Stored state exceeds its hard limit.")
		}
		if err = DecodeStrict(b, &e.state, MaxStateBytes); err != nil {
			return nil, fmt.Errorf("State is unreadable; preserve the database: %w", err)
		}
	}
	if err = ValidateState(e.state); err != nil {
		return nil, err
	}
	recovered := false
	for i := range e.state.Jobs {
		j := &e.state.Jobs[i]
		if j.Execution == Running {
			j.Execution = Interrupted
			j.Run.EndedAt = Timestamp(e.now())
			j.Run.Detail = "Application stopped while this run was active. No automatic rerun; external effects require review."
			j.Output.Available = j.Output.Stdout.Bytes > 0 || j.Output.Stderr.Bytes > 0
			recovered = true
		}
		for k := range j.Copies {
			if j.Copies[k].State == CopyPending {
				j.Copies[k].State = DeliveryUncertain
				recovered = true
			}
		}
		if len(j.Copies) > 0 {
			j.Delivery = j.Copies[len(j.Copies)-1].State
		}
	}
	if recovered {
		if err = ValidateState(e.state); err != nil {
			return nil, err
		}
		e.state.Revision++
		b, _ = json.Marshal(e.state)
		if err = p.Save(b); err != nil {
			return nil, err
		}
	}
	return e, nil
}
func (e *Engine) Snapshot() State { e.mu.Lock(); defer e.mu.Unlock(); return Clone(e.state) }
func (e *Engine) change(fn func(*State) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := Clone(e.state)
	if err := fn(&s); err != nil {
		return err
	}
	s.Revision++
	if err := ValidateState(s); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	reserved := 0
	for _, job := range s.Jobs {
		if job.Execution == Running {
			reserved += 12*MaxStreamBytes + 16384
		}
	}
	if len(b)+reserved > MaxStateBytes {
		return errors.New("Storage capacity reached. Export or explicitly delete reviewed jobs; pending jobs will not be silently evicted.")
	}
	if err = e.disk.Save(b); err != nil {
		return fmt.Errorf("Durable storage failed; operation was not committed: %w", err)
	}
	e.state = s
	return nil
}
func (e *Engine) Job(id string) (Job, error) {
	s := e.Snapshot()
	j, err := Find(&s, id)
	if err != nil {
		return Job{}, err
	}
	return *j, nil
}
func (e *Engine) LatestContext(c Context) (Job, error) {
	s := e.Snapshot()
	src, err := ValidateContext(c, s.Settings.AllowedOrigins)
	if err != nil {
		return Job{}, err
	}
	j, err := Latest(&s, src.Key)
	if err != nil {
		return Job{}, err
	}
	if !Bound(*j, c) {
		return Job{}, errors.New("This conversation is bound to a different tab or browser session. Use Rebind current tab explicitly; no older output was selected.")
	}
	return *j, nil
}
func (e *Engine) Capture(c Context, command, nonce string) (Job, error) {
	var out Job
	err := e.change(func(s *State) error {
		if s.Settings.Paused {
			return errors.New("Capture is paused.")
		}
		if strings.TrimSpace(command) == "" || len(command) > MaxCommandBytes || !utf8.ValidString(command) || strings.ContainsRune(command, 0) {
			return errors.New("Copy nonempty UTF-8 PowerShell text (maximum 64 KiB, without NUL characters).")
		}
		if !tokenPattern.MatchString(nonce) {
			return errors.New("Invalid capture nonce.")
		}
		src, err := ValidateContext(c, s.Settings.AllowedOrigins)
		if err != nil {
			return err
		}
		fingerprint := Hash(src.Key + "\x00" + c.Session + fmt.Sprint("/", c.Tab) + "\x00" + command)
		for _, r := range s.Receipts {
			if r.Nonce == nonce {
				if r.Fingerprint != fingerprint {
					return errors.New("Capture nonce replayed with different content or source.")
				}
				j, err := Find(s, r.JobID)
				if err != nil {
					return errors.New("That capture was already processed and subsequently removed; it will not be recreated.")
				}
				out = *j
				return nil
			}
		}
		prune(s, e.now())
		if len(s.Jobs) >= MaxJobs {
			return errors.New("64 jobs retained. Explicitly review/delete pending jobs before capturing more.")
		}
		s.NextOrder++
		out = Job{ID: ID(), Order: s.NextOrder, Source: src, Command: command, CommandHash: Hash(command), CreatedAt: Timestamp(e.now()), Execution: Captured, Delivery: NotCopied, Copies: []Copy{}}
		s.Jobs = append(s.Jobs, out)
		s.Receipts = append(s.Receipts, CaptureReceipt{Nonce: nonce, JobID: out.ID, Fingerprint: fingerprint, At: Timestamp(e.now())})
		if len(s.Receipts) > MaxReceipts {
			s.Receipts = s.Receipts[len(s.Receipts)-MaxReceipts:]
		}
		return nil
	})
	return out, err
}
func (e *Engine) Rebind(c Context) (Job, error) {
	var out Job
	err := e.change(func(s *State) error {
		src, err := ValidateContext(c, s.Settings.AllowedOrigins)
		if err != nil {
			return err
		}
		j, err := Latest(s, src.Key)
		if err != nil {
			return err
		}
		j.Source.BoundSession = c.Session
		j.Source.BoundTab = c.Tab
		out = *j
		return nil
	})
	return out, err
}
func (e *Engine) SaveSettings(v Settings) error {
	return e.change(func(s *State) error {
		if err := ValidateSettings(v); err != nil {
			return err
		}
		s.Settings = v
		prune(s, e.now())
		return nil
	})
}
func (e *Engine) SetAuto(v bool) error {
	return e.change(func(s *State) error { s.Settings.AutoClipboard = v; return nil })
}
func (e *Engine) SetPaused(v bool) error {
	return e.change(func(s *State) error { s.Settings.Paused = v; return nil })
}
func (e *Engine) BeginRun(id, commandHash, directory, program, programHash string, seconds int) (Job, error) {
	var out Job
	err := e.change(func(s *State) error {
		if s.Settings.Paused {
			return errors.New("Runs are paused.")
		}
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if j.Execution != Captured || j.CommandHash != commandHash {
			return errors.New("Only the exact reviewed, not-yet-run command may start. Use New run for a retry.")
		}
		if directory == "" || program == "" || !validHash(programHash) || seconds < 1 || seconds > 7200 {
			return errors.New("Execution identity/directory/timeout is invalid.")
		}
		running := 0
		for _, x := range s.Jobs {
			if x.Execution == Running {
				running++
				if strings.EqualFold(x.Run.Directory, directory) {
					return errors.New("Another command is already running in that directory. Wait or stop it; this is not a lock on other applications.")
				}
			}
		}
		if running >= s.Settings.MaxParallel {
			return errors.New("Parallel run limit reached.")
		}
		j.Execution = Running
		j.Run = Run{ID: ID(), Directory: directory, Program: program, ProgramHash: programHash, TimeoutSeconds: seconds, StartedAt: Timestamp(e.now()), ApprovalHash: Hash(j.CommandHash + "\x00" + directory + "\x00" + program + "\x00" + programHash + fmt.Sprint("/", seconds))}
		s.Settings.Directories[j.Source.Key] = directory
		out = *j
		return nil
	})
	return out, err
}
func (e *Engine) ProcessStarted(id, run string, pid uint32) error {
	return e.change(func(s *State) error {
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if j.Execution != Running || j.Run.ID != run {
			return errors.New("Stale process start.")
		}
		j.Run.PID = pid
		return nil
	})
}
func (e *Engine) Progress(id, run string, output Output) error {
	return e.change(func(s *State) error {
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if j.Execution != Running || j.Run.ID != run {
			return errors.New("Stale progress.")
		}
		output.Available = false
		j.Output = output
		return nil
	})
}
func (e *Engine) Finish(id, run string, status Execution, code *uint32, output Output, detail string) error {
	return e.change(func(s *State) error {
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if j.Execution != Running || j.Run.ID != run {
			return errors.New("Stale or repeated process completion.")
		}
		switch status {
		case Completed, Failed, Cancelled, TimedOut, Interrupted:
		default:
			return errors.New("Invalid process completion state.")
		}
		if status == Completed && (code == nil || *code != 0) {
			return errors.New("A completed run requires an observed zero process exit.")
		}
		j.Execution = status
		j.Run.ExitCode = code
		j.Run.EndedAt = Timestamp(e.now())
		j.Run.Detail = detail
		j.Output = output
		return nil
	})
}
func (e *Engine) AttachOutput(id, text string) error {
	return e.change(func(s *State) error {
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if j.Execution != Captured {
			return errors.New("External output may only attach to an unrun capture. Create a new job for another result.")
		}
		if len(text) > MaxStreamBytes || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return errors.New("External output must be UTF-8 text, at most 64 KiB.")
		}
		j.Execution = External
		j.Run.EndedAt = Timestamp(e.now())
		j.Output = Output{Available: true, Stdout: Stream{Text: text, Bytes: uint64(len(text)), SHA256: Hash(text)}, Stderr: Stream{SHA256: Hash("")}}
		return nil
	})
}

// Generic opaque URLs cannot be reconstructed without their secret query. Clone
// directly rather than inventing a different conversation identity.
func (e *Engine) Duplicate(id string) (Job, error) {
	var out Job
	err := e.change(func(s *State) error {
		if s.Settings.Paused {
			return errors.New("Capture is paused.")
		}
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if j.Execution == Running {
			return errors.New("The selected command is still running.")
		}
		original := *j
		prune(s, e.now())
		if len(s.Jobs) >= MaxJobs {
			return errors.New("Job capacity reached.")
		}
		s.NextOrder++
		out = Job{ID: ID(), Order: s.NextOrder, Source: original.Source, Command: original.Command, CommandHash: original.CommandHash, CreatedAt: Timestamp(e.now()), Execution: Captured, Delivery: NotCopied, Copies: []Copy{}}
		s.Jobs = append(s.Jobs, out)
		return nil
	})
	return out, err
}
func (e *Engine) StartCopy(id, target string) (Copy, string, error) {
	return e.startCopy(id, target, nil)
}

// StartContextCopy validates the latest job and browser binding in the same
// transaction as the pending copy receipt. A newer capture cannot select old output.
func (e *Engine) StartContextCopy(c Context, expectedID string) (Copy, string, error) {
	return e.startCopy(expectedID, "", &c)
}
func (e *Engine) startCopy(id, target string, context *Context) (Copy, string, error) {
	var copy Copy
	var text string
	err := e.change(func(s *State) error {
		if context != nil {
			source, err := ValidateContext(*context, s.Settings.AllowedOrigins)
			if err != nil {
				return err
			}
			current, err := Latest(s, source.Key)
			if err != nil {
				return err
			}
			if current.ID != id || !Bound(*current, *context) {
				return errors.New("The current conversation binding or latest job changed; no stale output was selected.")
			}
			target = ContextTarget(*context, source)
		}
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if !j.Output.Available || j.Execution == Running || j.Execution == Captured {
			return errors.New("NOT READY: no completed output for this job. The clipboard was not changed.")
		}
		if j.Delivery == CopyPending {
			return errors.New("Another copy attempt is pending. Preserve uncertainty until it completes or the application recovers.")
		}
		text = ResultText(*j, s.Settings.IncludeCommand)
		if len(text) > MaxFrameBytes/2 {
			return errors.New("Formatted result exceeds the clipboard transfer bound.")
		}
		copy = Copy{ID: ID(), State: CopyPending, At: Timestamp(e.now()), Hash: Hash(text), Target: target}
		j.Copies = append(j.Copies, copy)
		if len(j.Copies) > MaxCopies {
			j.Copies = j.Copies[len(j.Copies)-MaxCopies:]
		}
		j.Delivery = CopyPending
		return nil
	})
	return copy, text, err
}
func (e *Engine) FinishCopy(id, copyID string, sequence uint32, success bool) error {
	return e.change(func(s *State) error {
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if len(j.Copies) == 0 {
			return errors.New("Copy attempt missing.")
		}
		c := &j.Copies[len(j.Copies)-1]
		if c.ID != copyID || c.State != CopyPending {
			return errors.New("Stale copy receipt.")
		}
		c.State = CopyFailed
		if success {
			c.State = Copied
			c.Sequence = sequence
		}
		j.Delivery = c.State
		return nil
	})
}
func (e *Engine) Confirm(id, copyID, target string) error {
	return e.change(func(s *State) error {
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if len(j.Copies) == 0 {
			return errors.New("Copy output before confirming delivery.")
		}
		c := &j.Copies[len(j.Copies)-1]
		if c.ID != copyID || c.Target != target || (c.State != Copied && c.State != Confirmed) {
			return errors.New("Confirmation does not match this job's latest successful copy and destination.")
		}
		c.State = Confirmed
		c.ConfirmedAt = Timestamp(e.now())
		j.Delivery = Confirmed
		prune(s, e.now())
		return nil
	})
}
func (e *Engine) Pin(id string, value bool) error {
	return e.change(func(s *State) error {
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		j.Pinned = value
		return nil
	})
}
func (e *Engine) Delete(id string) error {
	return e.change(func(s *State) error {
		j, err := Find(s, id)
		if err != nil {
			return err
		}
		if j.Execution == Running || j.Delivery == CopyPending {
			return errors.New("Cannot delete an active run/copy.")
		}
		for i := range s.Jobs {
			if s.Jobs[i].ID == id {
				s.Jobs = append(s.Jobs[:i], s.Jobs[i+1:]...)
				break
			}
		}
		return nil
	})
}
func prune(s *State, now time.Time) {
	var confirmed []Job
	for _, j := range s.Jobs {
		if j.Delivery == Confirmed && !j.Pinned {
			confirmed = append(confirmed, j)
		}
	}
	sort.Slice(confirmed, func(i, j int) bool {
		a := confirmed[i].Copies[len(confirmed[i].Copies)-1].ConfirmedAt
		b := confirmed[j].Copies[len(confirmed[j].Copies)-1].ConfirmedAt
		if a == b {
			return confirmed[i].Order > confirmed[j].Order
		}
		return a > b
	})
	remove := map[string]bool{}
	for i, j := range confirmed {
		last := j.Copies[len(j.Copies)-1]
		t, err := time.Parse(time.RFC3339Nano, last.ConfirmedAt)
		if i >= s.Settings.KeepDelivered || (err == nil && now.Sub(t) > time.Duration(s.Settings.KeepDays)*24*time.Hour) {
			remove[j.ID] = true
		}
	}
	kept := s.Jobs[:0]
	for _, j := range s.Jobs {
		if !remove[j.ID] {
			kept = append(kept, j)
		}
	}
	s.Jobs = kept
}
func Slots(s State) []Job {
	jobs := append([]Job{}, s.Jobs...)
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Order > jobs[j].Order })
	seen := map[string]bool{}
	out := []Job{}
	for _, j := range jobs {
		if !seen[j.Source.Key] {
			out = append(out, j)
			seen[j.Source.Key] = true
			if len(out) == s.Settings.Slots {
				break
			}
		}
	}
	return out
}
