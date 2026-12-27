// Package core owns platform-independent routing, execution and delivery semantics.
// Browser messages are data. Only the native desktop may authorize a run.
package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	Version         = "0.1.0"
	SchemaVersion   = 1
	MaxCommandBytes = 64 * 1024
	MaxStreamBytes  = 64 * 1024
	MaxStateBytes   = 20 * 1024 * 1024
	MaxFrameBytes   = 900 * 1024
	MaxJobs         = 64
	MaxReceipts     = 256
	MaxCopies       = 12
)

type Execution string

const (
	Captured    Execution = "CAPTURED"
	Running     Execution = "RUNNING"
	Completed   Execution = "COMPLETED"
	Failed      Execution = "FAILED"
	Cancelled   Execution = "CANCELLED"
	TimedOut    Execution = "TIMED_OUT"
	Interrupted Execution = "EXECUTION_UNCERTAIN"
	External    Execution = "EXTERNAL_UNVERIFIED"
)

type Delivery string

const (
	NotCopied         Delivery = "NOT_COPIED"
	CopyPending       Delivery = "COPY_PENDING"
	Copied            Delivery = "COPIED"
	Confirmed         Delivery = "USER_CONFIRMED"
	CopyFailed        Delivery = "COPY_FAILED"
	DeliveryUncertain Delivery = "DELIVERY_UNCERTAIN"
)

type Context struct {
	Profile   string `json:"profile"`
	Session   string `json:"session"`
	Tab       int64  `json:"tab"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	Incognito bool   `json:"incognito"`
}
type Source struct {
	Key             string `json:"key"`
	Route           string `json:"route"`
	DisplayURL      string `json:"displayUrl"`
	Origin          string `json:"origin"`
	Profile         string `json:"profile"`
	Title           string `json:"title"`
	OriginalSession string `json:"originalSession"`
	OriginalTab     int64  `json:"originalTab"`
	BoundSession    string `json:"boundSession"`
	BoundTab        int64  `json:"boundTab"`
}
type Settings struct {
	PowerShell     string            `json:"powerShell"`
	Slots          int               `json:"slots"`
	KeepDelivered  int               `json:"keepDelivered"`
	KeepDays       int               `json:"keepDays"`
	TimeoutSeconds int               `json:"timeoutSeconds"`
	MaxParallel    int               `json:"maxParallel"`
	Paused         bool              `json:"paused"`
	AutoClipboard  bool              `json:"autoClipboard"`
	IncludeCommand bool              `json:"includeCommand"`
	ShowHotkey     string            `json:"showHotkey"`
	StopHotkey     string            `json:"stopHotkey"`
	AllowedOrigins []string          `json:"allowedOrigins"`
	Directories    map[string]string `json:"directories"`
	ExtensionID    string            `json:"extensionId"`
}

func Defaults() Settings {
	return Settings{Slots: 3, KeepDelivered: 5, KeepDays: 7, TimeoutSeconds: 1800, MaxParallel: 3,
		ShowHotkey: "Ctrl+Alt+Shift+B", StopHotkey: "Ctrl+Alt+Shift+X",
		AllowedOrigins: []string{"https://chatgpt.com"}, Directories: map[string]string{}}
}

type Run struct {
	ID             string  `json:"id"`
	PID            uint32  `json:"pid"`
	Directory      string  `json:"directory"`
	Program        string  `json:"program"`
	ProgramHash    string  `json:"programHash"`
	ApprovalHash   string  `json:"approvalHash"`
	TimeoutSeconds int     `json:"timeoutSeconds"`
	StartedAt      string  `json:"startedAt"`
	EndedAt        string  `json:"endedAt"`
	ExitCode       *uint32 `json:"exitCode"`
	Detail         string  `json:"detail"`
}
type Stream struct {
	Text      string `json:"text"`
	Bytes     uint64 `json:"bytes"`
	SHA256    string `json:"sha256"`
	Truncated bool   `json:"truncated"`
}
type Output struct {
	Available bool   `json:"available"`
	Stdout    Stream `json:"stdout"`
	Stderr    Stream `json:"stderr"`
}
type Copy struct {
	ID          string   `json:"id"`
	State       Delivery `json:"state"`
	At          string   `json:"at"`
	ConfirmedAt string   `json:"confirmedAt"`
	Hash        string   `json:"hash"`
	Target      string   `json:"target"`
	Sequence    uint32   `json:"sequence"`
}
type Job struct {
	ID          string    `json:"id"`
	Order       int64     `json:"order"`
	Source      Source    `json:"source"`
	Command     string    `json:"command"`
	CommandHash string    `json:"commandHash"`
	CreatedAt   string    `json:"createdAt"`
	Execution   Execution `json:"execution"`
	Run         Run       `json:"run"`
	Output      Output    `json:"output"`
	Delivery    Delivery  `json:"delivery"`
	Copies      []Copy    `json:"copies"`
	Pinned      bool      `json:"pinned"`
}
type CaptureReceipt struct {
	Nonce       string `json:"nonce"`
	JobID       string `json:"jobId"`
	Fingerprint string `json:"fingerprint"`
	At          string `json:"at"`
}
type State struct {
	Schema    int              `json:"schema"`
	Revision  int64            `json:"revision"`
	NextOrder int64            `json:"nextOrder"`
	Settings  Settings         `json:"settings"`
	Jobs      []Job            `json:"jobs"`
	Receipts  []CaptureReceipt `json:"receipts"`
}

func NewState() State {
	return State{Schema: SchemaVersion, Settings: Defaults(), Jobs: []Job{}, Receipts: []CaptureReceipt{}}
}
func ID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func Hash(s string) string         { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func Timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func Clone(s State) State          { b, _ := json.Marshal(s); var v State; _ = json.Unmarshal(b, &v); return v }
func Find(s *State, id string) (*Job, error) {
	for i := range s.Jobs {
		if s.Jobs[i].ID == id {
			return &s.Jobs[i], nil
		}
	}
	return nil, errors.New("Job not found; it may have been explicitly deleted or pruned after confirmation.")
}
func Latest(s *State, key string) (*Job, error) {
	var latest *Job
	for i := range s.Jobs {
		j := &s.Jobs[i]
		if j.Source.Key == key && (latest == nil || j.Order > latest.Order) {
			latest = j
		}
	}
	if latest == nil {
		return nil, errors.New("No command is bound to this conversation and browser profile.")
	}
	return latest, nil
}
func Status(j Job) string {
	if j.Execution == Running {
		return "NOT READY — running"
	}
	if j.Execution == Captured {
		return "NOT READY — review and run"
	}
	if !j.Output.Available {
		return "NOT READY — review interrupted execution"
	}
	if j.Delivery == Confirmed {
		return "SENT — user confirmed"
	}
	if j.Execution == Completed {
		return "READY"
	}
	return "OUTPUT AVAILABLE — " + string(j.Execution)
}
func ResultText(j Job, includeCommand bool) string {
	exit := "unknown"
	if j.Run.ExitCode != nil {
		exit = fmt.Sprint(*j.Run.ExitCode)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Clipboard Router | job %s | %s | exit %s]\n", j.ID[:8], j.Execution, exit)
	if j.Execution == External {
		b.WriteString("Execution was outside the managed runner; completion/exit were not verified.\n")
	}
	if j.Execution == Interrupted {
		b.WriteString("Execution was interrupted; effects and completion are uncertain. Do not blindly rerun.\n")
	}
	if j.Run.Detail != "" {
		fmt.Fprintf(&b, "Runner: %s\n", j.Run.Detail)
	}
	if includeCommand {
		fmt.Fprintf(&b, "\n--- command (SHA-256 %s) ---\n%s\n", j.CommandHash, j.Command)
	}
	for _, part := range []struct {
		Name  string
		Value Stream
	}{{"stdout", j.Output.Stdout}, {"stderr", j.Output.Stderr}} {
		fmt.Fprintf(&b, "\n--- %s ---\n", part.Name)
		if part.Value.Text == "" {
			b.WriteString("(empty)\n")
		} else {
			b.WriteString(part.Value.Text)
			if !strings.HasSuffix(part.Value.Text, "\n") {
				b.WriteByte('\n')
			}
		}
		if part.Value.Truncated {
			fmt.Fprintf(&b, "[TRUNCATED: retained prefix; %d bytes observed; full-stream SHA-256 %s]\n", part.Value.Bytes, part.Value.SHA256)
		}
	}
	return strings.ReplaceAll(strings.ReplaceAll(b.String(), "\r\n", "\n"), "\n", "\r\n")
}
