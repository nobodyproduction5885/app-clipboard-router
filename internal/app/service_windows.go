//go:build windows

package app

import (
	"errors"
	"fmt"
	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/win"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type activeRun struct {
	child      *win.Child
	cancelled  atomic.Bool
	generation uint64
}
type Service struct {
	Engine       *core.Engine
	Root         string
	ExeDir       string
	Owner        atomic.Uintptr
	StopReady    atomic.Bool
	db           *win.Database
	pipe         *win.PipeServer
	mu           sync.Mutex
	runs         map[string]*activeRun
	wait         sync.WaitGroup
	launchMu     sync.Mutex
	epoch        uint64
	closing      atomic.Bool
	clipMu       sync.Mutex
	lastSequence uint32
	lastMarker   string
	noticeMu     sync.Mutex
	lastError    string
	Notify       func()
	Open         func(string)
}

func New(root, exeDir string) (*Service, error) {
	db, err := win.OpenDatabase(root)
	if err != nil {
		return nil, err
	}
	engine, err := core.NewEngine(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Service{Engine: engine, Root: root, ExeDir: exeDir, db: db, runs: map[string]*activeRun{}}
	if entries, e := os.ReadDir(filepath.Join(root, "runs")); e == nil && len(entries) > 0 {
		s.lastError = "Protected temporary scripts remain from an interrupted run. They may contain command text; review the private runs folder in Settings. They were not rerun or silently deleted."
	}
	return s, nil
}
func (s *Service) Start() error {
	name, err := win.PipeName(s.Root)
	if err != nil {
		return err
	}
	s.pipe, err = win.StartPipe(name, s.handle)
	return err
}
func (s *Service) changed() {
	if s.Notify != nil {
		s.Notify()
	}
}
func (s *Service) Problem(err error) {
	if err == nil {
		return
	}
	s.noticeMu.Lock()
	s.lastError = err.Error()
	s.noticeMu.Unlock()
	s.changed()
}
func (s *Service) LastError() string {
	s.noticeMu.Lock()
	defer s.noticeMu.Unlock()
	return s.lastError
}
func (s *Service) RunReviewed(id, hash, directory string) error {
	if s.closing.Load() {
		return errors.New("Application is shutting down.")
	}
	dir, err := win.CanonicalDirectory(directory)
	if err != nil {
		return err
	}
	cfg := s.Engine.Snapshot().Settings
	program, digest, err := win.ResolvePowerShell(cfg.PowerShell)
	if err != nil {
		return err
	}
	return s.RunExact(id, hash, dir, program, digest, cfg.TimeoutSeconds)
}

// RunExact is called only by the native review confirmation. It is not exposed
// through the browser/native-message or CLI request dispatcher.
func (s *Service) RunExact(id, hash, directory, program, digest string, timeout int) error {
	s.mu.Lock()
	if s.closing.Load() || !s.StopReady.Load() {
		s.mu.Unlock()
		return errors.New("Run refused: application is closing or the independent STOP hotkey is not registered.")
	}
	s.wait.Add(1)
	s.mu.Unlock()
	launched := false
	defer func() {
		if !launched {
			s.wait.Done()
		}
	}()
	s.launchMu.Lock()
	generation := s.epoch
	s.launchMu.Unlock()
	j, err := s.Engine.BeginRun(id, hash, directory, program, digest, timeout)
	if err != nil {
		return err
	}
	h := &activeRun{}
	s.launchMu.Lock()
	h.generation = generation
	s.launchMu.Unlock()
	s.mu.Lock()
	s.runs[j.ID] = h
	s.mu.Unlock()
	launched = true
	s.changed()
	go func() {
		defer s.wait.Done()
		defer func() { s.mu.Lock(); delete(s.runs, j.ID); s.mu.Unlock(); s.changed() }()
		child, err := win.StartPowerShell(s.Root, j, func(pid uint32, resume func() error) error {
			if err := s.Engine.ProcessStarted(j.ID, j.Run.ID, pid); err != nil {
				return err
			}
			s.launchMu.Lock()
			defer s.launchMu.Unlock()
			if h.cancelled.Load() || h.generation != s.epoch || s.closing.Load() {
				return errors.New("Launch cancelled before the suspended child was allowed to execute.")
			}
			return resume()
		})
		if err != nil {
			status := core.Failed
			if h.cancelled.Load() {
				status = core.Cancelled
			}
			output := core.Output{Available: true, Stderr: core.Stream{Text: err.Error(), Bytes: uint64(len(err.Error())), SHA256: core.Hash(err.Error())}}
			s.Problem(s.Engine.Finish(j.ID, j.Run.ID, status, nil, output, "Child launch did not complete."))
			return
		}
		s.mu.Lock()
		h.child = child
		cancelled := h.cancelled.Load()
		s.mu.Unlock()
		s.launchMu.Lock()
		stale := h.generation != s.epoch
		s.launchMu.Unlock()
		if cancelled || stale || s.closing.Load() {
			s.Problem(child.Cancel(core.Cancelled))
		}
		result := child.Wait(time.Duration(j.Run.TimeoutSeconds)*time.Second, func(output core.Output) {
			if err := s.Engine.Progress(j.ID, j.Run.ID, output); err != nil {
				s.Problem(err)
				_ = child.Cancel(core.Cancelled)
			}
			s.changed()
		})
		s.Problem(s.Engine.Finish(j.ID, j.Run.ID, result.Status, result.Code, result.Output, result.Detail))
	}()
	return nil
}
func (s *Service) Stop(id string) error {
	s.mu.Lock()
	h := s.runs[id]
	s.mu.Unlock()
	if h == nil {
		return errors.New("That run is not active in this instance.")
	}
	s.launchMu.Lock()
	h.cancelled.Store(true)
	s.launchMu.Unlock()
	s.mu.Lock()
	child := h.child
	s.mu.Unlock()
	if child != nil {
		return child.Cancel(core.Cancelled)
	}
	return nil
}
func (s *Service) StopAll() {
	s.launchMu.Lock()
	s.epoch++
	s.launchMu.Unlock()
	s.mu.Lock()
	all := make([]*activeRun, 0, len(s.runs))
	for _, h := range s.runs {
		h.cancelled.Store(true)
		all = append(all, h)
	}
	children := []*win.Child{}
	for _, h := range all {
		if h.child != nil {
			children = append(children, h.child)
		}
	}
	s.mu.Unlock()
	for _, c := range children {
		s.Problem(c.Cancel(core.Cancelled))
	}
	s.changed()
}
func (s *Service) Close() {
	s.mu.Lock()
	if s.closing.Swap(true) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.StopAll()
	if s.pipe != nil {
		s.pipe.Close()
	}
	s.wait.Wait()
	s.db.Close()
}
func (s *Service) CopyManual(id string) error {
	_, err := s.copy(id, "manual", false, false, nil)
	return err
}
func (s *Service) copy(id, target string, automatic, requireEdge bool, context *core.Context) (core.Response, error) {
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	owner := s.Owner.Load()
	if automatic {
		cfg := s.Engine.Snapshot().Settings
		if cfg.Paused || !cfg.AutoClipboard {
			return core.Response{}, errors.New("Automatic clipboard loading is disabled or paused.")
		}
		if !win.OwnClipboard(owner, s.lastSequence, s.lastMarker) {
			return core.Response{}, errors.New("Auto-load preserved your clipboard because it was changed outside the router. Use Copy result explicitly to re-arm it.")
		}
	}
	var c core.Copy
	var text string
	var err error
	if context == nil {
		c, text, err = s.Engine.StartCopy(id, target)
	} else {
		c, text, err = s.Engine.StartContextCopy(*context, id)
	}
	if err != nil {
		return core.Response{}, err
	}
	s.changed()
	expected := uint32(0)
	if automatic {
		expected = s.lastSequence
	}
	seq, err := win.WriteClipboard(owner, text, c.ID, expected, requireEdge)
	finishErr := s.Engine.FinishCopy(id, c.ID, seq, err == nil)
	s.changed()
	if err != nil {
		return core.Response{}, err
	}
	s.lastSequence = seq
	s.lastMarker = c.ID
	if finishErr != nil {
		return core.Response{}, errors.New("Output reached the clipboard, but its receipt was not saved. Delivery remains uncertain: " + finishErr.Error())
	}
	j, err := s.Engine.Job(id)
	if err != nil {
		return core.Response{}, err
	}
	return core.ResponseFor(j), nil
}
func (s *Service) notReady(j core.Job) (core.Response, error) {
	s.clipMu.Lock()
	defer s.clipMu.Unlock()
	cfg := s.Engine.Snapshot().Settings
	owner := s.Owner.Load()
	if !cfg.AutoClipboard || cfg.Paused || !win.OwnClipboard(owner, s.lastSequence, s.lastMarker) {
		return core.Response{}, errors.New("NOT READY. Unrelated clipboard content was preserved.")
	}
	marker := core.ID()
	seq, err := win.WriteClipboard(owner, "[NOT READY | job "+j.ID[:8]+" | "+string(j.Execution)+"]", marker, s.lastSequence, true)
	if err != nil {
		return core.Response{}, err
	}
	s.lastSequence = seq
	s.lastMarker = marker
	response := core.ResponseFor(j)
	response.Message = "NOT READY was loaded into the app-owned clipboard slot."
	return response, nil
}
func (s *Service) handle(data []byte, pid uint32) any {
	var req core.Request
	if err := core.DecodeStrict(data, &req, 65536); err != nil {
		return core.Failure(err)
	}
	path, err := win.ProcessPath(pid)
	expected := filepath.Join(s.ExeDir, "nw-clipboard-router.exe")
	if err != nil || !strings.EqualFold(filepath.Clean(path), filepath.Clean(expected)) {
		return core.Failure(errors.New("Only this installation's local bridge/CLI may connect."))
	}
	if req.Version != 1 {
		return core.Failure(errors.New("Unsupported message version."))
	}
	browser := req.Origin != ""
	_, fixtureMode, fixtureErr := win.FixtureOverride()
	if fixtureErr != nil {
		return core.Failure(fixtureErr)
	}
	if fixtureMode && browser {
		return core.Failure(errors.New("Browser requests are refused in the isolated live-setup fixture host."))
	}
	if !core.AllowedAction(req.Action, browser) {
		return core.Failure(errors.New("Action refused. Browser/CLI messages cannot execute shell commands."))
	}
	if s.closing.Load() {
		return core.Failure(errors.New("Application is shutting down."))
	}
	cfg := s.Engine.Snapshot().Settings
	if browser {
		if cfg.ExtensionID == "" || req.Origin != "chrome-extension://"+cfg.ExtensionID+"/" {
			return core.Failure(errors.New("Extension origin is not paired with this application."))
		}
		delta := time.Now().UnixMilli() - req.SentAt
		if delta < -2000 || delta > 10000 {
			return core.Failure(errors.New("Stale browser request; invoke the action again from the current tab."))
		}
	}
	result, err := s.dispatch(req, browser)
	if err != nil {
		return core.Failure(err)
	}
	cfg = s.Engine.Snapshot().Settings
	result.AutoClipboard = cfg.AutoClipboard
	result.Paused = cfg.Paused
	return result
}
func (s *Service) dispatch(req core.Request, browser bool) (core.Response, error) {
	// Dedicated CLI actions can only be reached through the same-user pipe,
	// from the exact local bridge executable. The browser action whitelist
	// excludes all setup operations and never permits shell execution.
	if !browser {
		switch req.Action {
		case "setup-pwsh":
			if !req.Confirmed || !filepath.IsAbs(req.ProgramPath) {
				return core.Response{}, errors.New("Explicit --yes and an absolute pwsh.exe path are required.")
			}
			if err := win.NoReparse(req.ProgramPath); err != nil {
				return core.Response{}, err
			}
			program, hash, err := win.ResolvePowerShell(req.ProgramPath)
			if err != nil {
				return core.Response{}, err
			}
			cfg := s.Engine.Snapshot().Settings
			if !strings.EqualFold(cfg.PowerShell, program) {
				cfg.PowerShell = program
				if err := s.Engine.SaveSettings(cfg); err != nil {
					return core.Response{}, err
				}
				s.changed()
			}
			return core.Response{Version: 1, OK: true, Message: "PowerShell path stored in the running application's private settings; no command executed.", PowerShellPath: program, PowerShellHash: hash}, nil
		case "setup-edge":
			if !req.Confirmed {
				return core.Response{}, errors.New("Explicit --yes is required before writing this application's Edge Native Messaging registration.")
			}
			if err := s.Register(req.ExtensionID); err != nil {
				return core.Response{}, err
			}
			return core.Response{Version: 1, OK: true, Message: "Dedicated current-user Edge Native Messaging host registered and read back; no other host was modified.", ExtensionID: req.ExtensionID, HostRegistered: true}, nil
		case "remove-edge":
			if !req.Confirmed {
				return core.Response{}, errors.New("Explicit --yes is required before removing this application's Edge registration.")
			}
			if err := s.Unregister(); err != nil {
				return core.Response{}, err
			}
			return core.Response{Version: 1, OK: true, Message: "Only this application's dedicated current-user Edge registration was removed."}, nil
		}
	}
	if req.Action == "status" {
		state := s.Engine.Snapshot()
		r := core.Response{Version: 1, OK: true, Message: "Local application is running.", JobCount: len(state.Jobs), AutoClipboard: state.Settings.AutoClipboard, Paused: state.Settings.Paused}
		if !browser {
			r.StopReady = s.StopReady.Load()
			r.PowerShellPath = state.Settings.PowerShell
			r.ExtensionID = state.Settings.ExtensionID
			if r.PowerShellPath != "" {
				if _, digest, err := win.ResolvePowerShell(r.PowerShellPath); err == nil {
					r.PowerShellHash = digest
				}
			}
			if r.ExtensionID != "" {
				if value, err := win.RegistryValue(); err == nil && strings.EqualFold(filepath.Clean(value), filepath.Join(s.Root, "native-host.json")) {
					r.HostRegistered = true
				}
			}
		}
		for _, j := range state.Jobs {
			if j.Execution == core.Running {
				r.Running++
			}
		}
		return r, nil
	}
	if req.Action == "stop-all" && !browser {
		s.StopAll()
		return core.Response{Version: 1, OK: true, Message: "Stop requested for this application's owned processes only."}, nil
	}
	if req.Action == "open" {
		if s.Open != nil {
			id := ""
			if browser {
				if j, err := s.Engine.LatestContext(req.Context); err == nil {
					id = j.ID
				}
			}
			s.Open(id)
		}
		return core.Response{Version: 1, OK: true, Message: "Desktop window requested."}, nil
	}
	if !browser {
		return core.Response{}, errors.New("Browser context required.")
	}
	if !win.EdgeForeground() {
		return core.Response{}, errors.New("Microsoft Edge must be the foreground application for this action.")
	}
	cfg := s.Engine.Snapshot().Settings
	if req.Action == "auto" {
		if !req.Confirmed {
			return core.Response{}, errors.New("Explicit consent is required to change automatic clipboard loading.")
		}
		if err := s.Engine.SetAuto(req.Enabled); err != nil {
			return core.Response{}, err
		}
		s.changed()
		return core.Response{Version: 1, OK: true, Message: "Automatic loading preference saved. Only the router-owned clipboard lease may be replaced."}, nil
	}
	source, err := core.ValidateContext(req.Context, cfg.AllowedOrigins)
	if err != nil {
		return core.Response{}, err
	}
	switch req.Action {
	case "capture":
		text, _, err := win.ReadClipboard(s.Owner.Load(), core.MaxCommandBytes)
		if err != nil {
			return core.Response{}, err
		}
		if !win.EdgeForeground() {
			return core.Response{}, errors.New("Foreground changed during capture; no command was queued.")
		}
		j, err := s.Engine.Capture(req.Context, text, req.Nonce)
		if err != nil {
			return core.Response{}, err
		}
		s.changed()
		r := core.ResponseFor(j)
		r.Message = "Captured and bound to this conversation. Review the exact command and folder in the desktop app before running."
		return r, nil
	case "rebind":
		if !req.Confirmed {
			return core.Response{}, errors.New("Explicit tab/session rebind confirmation is required.")
		}
		j, err := s.Engine.Rebind(req.Context)
		s.changed()
		return core.ResponseFor(j), err
	case "check", "copy", "confirm":
		j, err := s.Engine.LatestContext(req.Context)
		if err != nil {
			return core.Response{}, err
		}
		if req.Action == "check" {
			return core.ResponseFor(j), nil
		}
		if req.JobID == "" || req.JobID != j.ID {
			return core.Response{}, errors.New("A newer command was captured. Check the current job again; stale output was not selected.")
		}
		if req.Action == "copy" {
			if req.Auto && j.Delivery == core.Confirmed {
				return core.ResponseFor(j), nil
			}
			if !j.Output.Available || j.Execution == core.Running || j.Execution == core.Captured {
				if req.Auto {
					return s.notReady(j)
				}
				return core.ResponseFor(j), nil
			}
			return s.copy(j.ID, core.ContextTarget(req.Context, source), req.Auto, true, &req.Context)
		}
		if !req.Confirmed {
			return core.Response{}, errors.New("Confirm that you pasted AND sent this output yourself; no site receipt is inferred.")
		}
		if err = s.Engine.Confirm(j.ID, req.CopyID, core.ContextTarget(req.Context, source)); err != nil {
			return core.Response{}, err
		}
		s.changed()
		r := core.ResponseFor(j)
		r.Delivery = core.Confirmed
		r.Message = "Marked sent by your explicit confirmation. This is not server-verified delivery."
		return r, nil
	}
	return core.Response{}, errors.New("Unknown operation.")
}
func (s *Service) Register(extensionID string) error {
	if _, fixture, err := win.FixtureOverride(); err != nil {
		return err
	} else if fixture {
		return errors.New("Isolated test-instance may not change Edge Native Messaging registration.")
	}
	if err := win.RegisterHost(s.Root, s.ExeDir, extensionID); err != nil {
		return err
	}
	cfg := s.Engine.Snapshot().Settings
	cfg.ExtensionID = extensionID
	if err := s.Engine.SaveSettings(cfg); err != nil {
		return fmt.Errorf("Registration file was written, but app settings failed: %w", err)
	}
	s.changed()
	return nil
}
func (s *Service) Unregister() error {
	if _, fixture, err := win.FixtureOverride(); err != nil {
		return err
	} else if fixture {
		return errors.New("Isolated test-instance may not change Edge Native Messaging registration.")
	}
	if err := win.UnregisterHost(s.Root); err != nil {
		return err
	}
	cfg := s.Engine.Snapshot().Settings
	cfg.ExtensionID = ""
	cfg.AutoClipboard = false
	err := s.Engine.SaveSettings(cfg)
	s.changed()
	return err
}
func (s *Service) Export(id, path string) error {
	j, err := s.Engine.Job(id)
	if err != nil {
		return err
	}
	text := core.ResultText(j, true)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(text)
	return err
}
