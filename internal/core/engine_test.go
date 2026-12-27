package core

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type memory struct {
	data []byte
	fail bool
}

func (m *memory) Load() ([]byte, error) { return append([]byte{}, m.data...), nil }
func (m *memory) Save(b []byte) error {
	if m.fail {
		return errors.New("disk full")
	}
	m.data = append([]byte{}, b...)
	return nil
}
func fresh(t *testing.T) (*Engine, *memory) {
	t.Helper()
	m := &memory{}
	e, err := NewEngine(m)
	if err != nil {
		t.Fatal(err)
	}
	return e, m
}
func ctx(name string) Context {
	return Context{Profile: "profile-one", Session: "session-one", Tab: 1, URL: "https://chatgpt.com/c/conversation-" + name, Title: name}
}
func capture(t *testing.T, e *Engine, name string) Job {
	t.Helper()
	j, err := e.Capture(ctx(name), "Write-Output '"+name+"'", ID())
	if err != nil {
		t.Fatal(err)
	}
	return j
}
func run(t *testing.T, e *Engine, j Job) Job {
	t.Helper()
	v, err := e.BeginRun(j.ID, j.CommandHash, `C:\fixture\`+j.ID, `C:\PowerShell\pwsh.exe`, Hash("program"), 30)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func finish(t *testing.T, e *Engine, j Job, code uint32) Job {
	t.Helper()
	out := Output{Available: true, Stdout: Stream{Text: "result " + j.ID, Bytes: 39, SHA256: Hash("stream")}}
	status := Completed
	if code != 0 {
		status = Failed
		out.Stderr = Stream{Text: "failure details", Bytes: 15, SHA256: Hash("failure details")}
	}
	if err := e.Finish(j.ID, j.Run.ID, status, &code, out, ""); err != nil {
		t.Fatal(err)
	}
	v, _ := e.Job(j.ID)
	return v
}
func ready(t *testing.T, e *Engine, name string) Job {
	return finish(t, e, run(t, e, capture(t, e, name)), 0)
}
func deliver(t *testing.T, e *Engine, j Job) Copy {
	t.Helper()
	c, _, err := e.StartCopy(j.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.FinishCopy(j.ID, c.ID, 42, true); err != nil {
		t.Fatal(err)
	}
	if err = e.Confirm(j.ID, c.ID, "manual"); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestConversationRouting(t *testing.T) {
	e, _ := fresh(t)
	a := run(t, e, capture(t, e, "A"))
	b := ready(t, e, "B")
	ja, err := e.LatestContext(ctx("A"))
	if err != nil || ja.Execution != Running {
		t.Fatal(ja, err)
	}
	if _, _, err = e.StartCopy(a.ID, "A"); err == nil {
		t.Fatal("pending A exposed output")
	}
	jb, err := e.LatestContext(ctx("B"))
	if err != nil || jb.ID != b.ID {
		t.Fatal("wrong B", err)
	}
	finish(t, e, a, 0)
	ja, _ = e.LatestContext(ctx("A"))
	if !ja.Output.Available || strings.Contains(ja.Output.Stdout.Text, b.ID) {
		t.Fatal("cross-route contamination")
	}
}
func TestNewestPendingNeverFallsBack(t *testing.T) {
	e, _ := fresh(t)
	old := ready(t, e, "A")
	newer := capture(t, e, "A")
	j, _ := e.LatestContext(ctx("A"))
	if j.ID != newer.ID || j.ID == old.ID {
		t.Fatal("fell back")
	}
	if _, _, err := e.StartCopy(j.ID, "target"); err == nil {
		t.Fatal("pending result copied")
	}
}
func TestProfileAndTabIsolation(t *testing.T) {
	e, _ := fresh(t)
	j := ready(t, e, "A")
	other := ctx("A")
	other.Profile = "profile-two"
	if _, err := e.LatestContext(other); err == nil {
		t.Fatal("cross-profile")
	}
	other = ctx("A")
	other.Tab = 8
	if _, err := e.LatestContext(other); err == nil {
		t.Fatal("duplicate tab accepted")
	}
	r, err := e.Rebind(other)
	if err != nil || r.ID != j.ID {
		t.Fatal(err)
	}
	if _, err = e.LatestContext(other); err != nil {
		t.Fatal(err)
	}
	if _, err = e.LatestContext(ctx("A")); err == nil {
		t.Fatal("old binding accepted")
	}
	other.Session = "new-browser-session"
	if _, err = e.LatestContext(other); err == nil {
		t.Fatal("ephemeral tab recycled")
	}
}
func TestCaptureIdempotencyAndTombstone(t *testing.T) {
	e, _ := fresh(t)
	j, err := e.Capture(ctx("A"), "echo A", "nonce")
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.Capture(ctx("A"), "echo A", "nonce")
	if err != nil || again.ID != j.ID || len(e.Snapshot().Jobs) != 1 {
		t.Fatal("duplicate", err)
	}
	if _, err = e.Capture(ctx("A"), "echo B", "nonce"); err == nil {
		t.Fatal("replay substitution")
	}
	if err = e.Delete(j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Capture(ctx("A"), "echo A", "nonce"); err == nil {
		t.Fatal("deleted capture resurrected")
	}
}
func TestApprovalAndRunOnce(t *testing.T) {
	e, _ := fresh(t)
	j := capture(t, e, "A")
	if _, err := e.BeginRun(j.ID, "wrong", `C:\a`, `C:\pwsh.exe`, Hash("p"), 30); err == nil {
		t.Fatal("unreviewed command")
	}
	j = run(t, e, j)
	if _, err := e.BeginRun(j.ID, j.CommandHash, `C:\a`, `C:\pwsh.exe`, Hash("p"), 30); err == nil {
		t.Fatal("duplicate run")
	}
	if err := e.ProcessStarted(j.ID, j.Run.ID, 123); err != nil {
		t.Fatal(err)
	}
	if err := e.ProcessStarted(j.ID, "stale", 5); err == nil {
		t.Fatal("stale start")
	}
	if err := e.Finish(j.ID, "wrong", Completed, nil, Output{}, ""); err == nil {
		t.Fatal("stale finish")
	}
	if err := e.Finish(j.ID, j.Run.ID, Completed, nil, Output{}, ""); err == nil {
		t.Fatal("false zero exit")
	}
	j = finish(t, e, j, 0)
	if err := e.Finish(j.ID, j.Run.ID, Completed, nil, Output{}, ""); err == nil {
		t.Fatal("repeat finish")
	}
	dup, err := e.Duplicate(j.ID)
	if err != nil || dup.ID == j.ID || dup.Execution != Captured || dup.Command != j.Command {
		t.Fatal(err)
	}
}
func TestDirectoryAndConcurrencyGuards(t *testing.T) {
	e, _ := fresh(t)
	a := capture(t, e, "A")
	b := capture(t, e, "B")
	if _, err := e.BeginRun(a.ID, a.CommandHash, `C:\same`, `C:\pwsh.exe`, Hash("p"), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.BeginRun(b.ID, b.CommandHash, `c:\SAME`, `C:\pwsh.exe`, Hash("p"), 1); err == nil {
		t.Fatal("same directory race")
	}
	cfg := e.Snapshot().Settings
	cfg.MaxParallel = 1
	if err := e.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := e.BeginRun(b.ID, b.CommandHash, `C:\different`, `C:\pwsh.exe`, Hash("p"), 1); err == nil {
		t.Fatal("parallel limit ignored")
	}
	if err := e.Delete(a.ID); err == nil {
		t.Fatal("deleted active run")
	}
	if _, err := e.Duplicate(a.ID); err == nil {
		t.Fatal("duplicated active run")
	}
}
func TestFailureOutputIsAvailable(t *testing.T) {
	e, _ := fresh(t)
	j := finish(t, e, run(t, e, capture(t, e, "A")), 7)
	if !j.Output.Available || j.Execution != Failed {
		t.Fatal(j)
	}
	_, text, err := e.StartCopy(j.ID, "manual")
	if err != nil || !strings.Contains(text, "exit 7") || !strings.Contains(text, "failure details") {
		t.Fatal(text, err)
	}
}
func TestSeparateCopyAndConfirmation(t *testing.T) {
	e, _ := fresh(t)
	j := ready(t, e, "A")
	if err := e.Confirm(j.ID, "fake", "manual"); err == nil {
		t.Fatal("confirmed without copy")
	}
	c, text, err := e.StartCopy(j.ID, "target-A")
	if err != nil || c.Hash != Hash(text) {
		t.Fatal(err)
	}
	if err = e.Confirm(j.ID, c.ID, "target-A"); err == nil {
		t.Fatal("pending copy confirmed")
	}
	if err = e.Delete(j.ID); err == nil {
		t.Fatal("deleted pending copy")
	}
	if err = e.FinishCopy(j.ID, c.ID, 4, true); err != nil {
		t.Fatal(err)
	}
	if err = e.Confirm(j.ID, c.ID, "target-B"); err == nil {
		t.Fatal("wrong target")
	}
	if err = e.Confirm(j.ID, c.ID, "target-A"); err != nil {
		t.Fatal(err)
	}
	v, _ := e.Job(j.ID)
	if v.Delivery != Confirmed {
		t.Fatal(v.Delivery)
	}
	if err = e.Confirm(j.ID, c.ID, "target-A"); err != nil {
		t.Fatal("idempotent confirm", err)
	}
}
func TestCopyFailureCannotConfirm(t *testing.T) {
	e, _ := fresh(t)
	j := ready(t, e, "A")
	c, _, _ := e.StartCopy(j.ID, "manual")
	if err := e.FinishCopy(j.ID, c.ID, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := e.Confirm(j.ID, c.ID, "manual"); err == nil {
		t.Fatal("failed copy confirmed")
	}
	if err := e.FinishCopy(j.ID, c.ID, 1, true); err == nil {
		t.Fatal("overwrote failed receipt")
	}
}
func TestLatestCopyWins(t *testing.T) {
	e, _ := fresh(t)
	j := ready(t, e, "A")
	old, _, _ := e.StartCopy(j.ID, "manual")
	_ = e.FinishCopy(j.ID, old.ID, 1, true)
	latest, _, _ := e.StartCopy(j.ID, "manual")
	if err := e.FinishCopy(j.ID, old.ID, 2, true); err == nil {
		t.Fatal("old copy finalized")
	}
	_ = e.FinishCopy(j.ID, latest.ID, 3, true)
	if err := e.Confirm(j.ID, old.ID, "manual"); err == nil {
		t.Fatal("old copy confirmed")
	}
	if err := e.Confirm(j.ID, latest.ID, "manual"); err != nil {
		t.Fatal(err)
	}
}
func TestCrashRecoveryDoesNotRerunOrClaimDelivery(t *testing.T) {
	e, m := fresh(t)
	a := run(t, e, capture(t, e, "A"))
	out := Output{Stdout: Stream{Text: "partial", Bytes: 7, SHA256: Hash("partial")}}
	if err := e.Progress(a.ID, a.Run.ID, out); err != nil {
		t.Fatal(err)
	}
	b := ready(t, e, "B")
	c, _, _ := e.StartCopy(b.ID, "manual")
	restarted, err := NewEngine(m)
	if err != nil {
		t.Fatal(err)
	}
	ja, _ := restarted.Job(a.ID)
	if ja.Execution != Interrupted || !ja.Output.Available || ja.Run.ExitCode != nil {
		t.Fatal(ja)
	}
	jb, _ := restarted.Job(b.ID)
	if jb.Delivery != DeliveryUncertain {
		t.Fatal(jb)
	}
	if err = restarted.Confirm(b.ID, c.ID, "manual"); err == nil {
		t.Fatal("uncertain delivery confirmed without a new copy")
	}
	if err = restarted.Progress(a.ID, a.Run.ID, out); err == nil {
		t.Fatal("stale worker progress")
	}
}
func TestAtomicPersistenceFailure(t *testing.T) {
	e, m := fresh(t)
	j := capture(t, e, "A")
	before := e.Snapshot().Revision
	m.fail = true
	if _, err := e.BeginRun(j.ID, j.CommandHash, `C:\fixture`, `C:\pwsh.exe`, Hash("p"), 10); err == nil {
		t.Fatal("disk failure ignored")
	}
	after := e.Snapshot()
	if after.Revision != before || after.Jobs[0].Execution != Captured {
		t.Fatal("failed mutation published")
	}
	m.fail = false
}
func TestPausedCollection(t *testing.T) {
	e, _ := fresh(t)
	j := capture(t, e, "A")
	if err := e.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Capture(ctx("B"), "x", ID()); err == nil {
		t.Fatal("captured while paused")
	}
	if _, err := e.BeginRun(j.ID, j.CommandHash, `C:\a`, `C:\p`, Hash("p"), 10); err == nil {
		t.Fatal("ran while paused")
	}
	if _, err := e.Duplicate(j.ID); err == nil {
		t.Fatal("duplicate while paused")
	}
	if err := e.SetPaused(false); err != nil {
		t.Fatal(err)
	}
}
func TestExternalOutputAndGenericDuplicate(t *testing.T) {
	e, _ := fresh(t)
	cfg := e.Snapshot().Settings
	cfg.AllowedOrigins = append(cfg.AllowedOrigins, "https://fixture.invalid")
	_ = e.SaveSettings(cfg)
	c := ctx("A")
	c.URL = "https://fixture.invalid/task?id=secret-one"
	j, err := e.Capture(c, "x", ID())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(j.Source.Route, "secret-one") {
		t.Fatal("query secret retained")
	}
	if err = e.AttachOutput(j.ID, "external output"); err != nil {
		t.Fatal(err)
	}
	v, _ := e.Job(j.ID)
	if v.Execution != External || v.Run.ExitCode != nil {
		t.Fatal(v)
	}
	dup, err := e.Duplicate(j.ID)
	if err != nil || dup.Source.Route != j.Source.Route {
		t.Fatal("opaque route reconstructed incorrectly", err)
	}
	if err = e.AttachOutput(j.ID, "overwrite"); err == nil {
		t.Fatal("overwrote output")
	}
	text := ResultText(v, true)
	if !strings.Contains(text, "outside the managed runner") || !strings.Contains(text, "--- command") {
		t.Fatal(text)
	}
}
func TestRetentionOnlyConfirmed(t *testing.T) {
	e, _ := fresh(t)
	pending := capture(t, e, "pending")
	pinned := ready(t, e, "pinned")
	_ = e.Pin(pinned.ID, true)
	deliver(t, e, pinned)
	for n := 0; n < 9; n++ {
		deliver(t, e, ready(t, e, fmt.Sprint(n)))
	}
	s := e.Snapshot()
	if len(s.Jobs) != 7 {
		t.Fatal("wrong retained count", len(s.Jobs))
	}
	if _, err := e.Job(pending.ID); err != nil {
		t.Fatal("evicted pending")
	}
	if _, err := e.Job(pinned.ID); err != nil {
		t.Fatal("evicted pinned")
	}
	cfg := s.Settings
	cfg.KeepDelivered = 2
	_ = e.SaveSettings(cfg)
	if len(e.Snapshot().Jobs) != 4 {
		t.Fatal("settings did not prune confirmed only")
	}
}
func TestRetentionAge(t *testing.T) {
	e, _ := fresh(t)
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return clock }
	j := ready(t, e, "old")
	deliver(t, e, j)
	pending := capture(t, e, "pending")
	clock = clock.Add(8 * 24 * time.Hour)
	capture(t, e, "fresh")
	if _, err := e.Job(j.ID); err == nil {
		t.Fatal("age retention failed")
	}
	if _, err := e.Job(pending.ID); err != nil {
		t.Fatal("aged pending silently deleted")
	}
}
func TestCapacityPreservesUnacknowledged(t *testing.T) {
	e, _ := fresh(t)
	for i := 0; i < MaxJobs; i++ {
		capture(t, e, fmt.Sprint(i))
	}
	if _, err := e.Capture(ctx("overflow"), "x", ID()); err == nil {
		t.Fatal("capacity ignored")
	}
	if len(e.Snapshot().Jobs) != MaxJobs {
		t.Fatal("evicted pending jobs")
	}
}
func TestConcurrentCaptureUnique(t *testing.T) {
	e, _ := fresh(t)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) { defer wg.Done(); _, err := e.Capture(ctx(fmt.Sprint(n)), "x", ID()); errs <- err }(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(e.Snapshot().Jobs) != 20 {
		t.Fatal("lost capture")
	}
}
func TestSlotsAreAViewNotStorageLimit(t *testing.T) {
	e, _ := fresh(t)
	for i := 0; i < 8; i++ {
		capture(t, e, fmt.Sprint(i))
	}
	latest := capture(t, e, "0")
	s := e.Snapshot()
	v := Slots(s)
	if len(v) != 3 || len(s.Jobs) != 9 || v[0].ID != latest.ID {
		t.Fatal("slot/storage confusion")
	}
	s.Settings.Slots = 5
	if len(Slots(s)) != 5 {
		t.Fatal("five slots")
	}
}
func TestInvalidCapturedInputs(t *testing.T) {
	for name, command := range map[string]string{"empty": " ", "nul": "a\x00b", "too-long": strings.Repeat("x", MaxCommandBytes+1), "invalid-utf8": string([]byte{0xff})} {
		t.Run(name, func(t *testing.T) {
			e, _ := fresh(t)
			if _, err := e.Capture(ctx("a"), command, ID()); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
func TestCorruptStateRefused(t *testing.T) {
	for _, raw := range []string{`{"schema":2}`, `{"schema":1,"schema":1}`, `{"unexpected":true}`, `not-json`} {
		t.Run(raw, func(t *testing.T) {
			if _, err := NewEngine(&memory{data: []byte(raw)}); err == nil {
				t.Fatal("corruption accepted")
			}
		})
	}
}

func TestCanonicalRoutes(t *testing.T) {
	tests := []struct {
		name, url, want string
		bad             bool
	}{
		{"chat", "https://chatgpt.com/c/12345678-aaaa?utm_source=x#foo", "https://chatgpt.com/c/12345678-aaaa", false},
		{"project-chat", "https://chatgpt.com/g/g-p-abc/project/c/12345678-aaaa", "https://chatgpt.com/c/12345678-aaaa", false},
		{"upper-host", "https://CHATGPT.COM:443/c/12345678-aaaa", "https://chatgpt.com/c/12345678-aaaa", false},
		{"new-chat", "https://chatgpt.com/", "", true}, {"project-home", "https://chatgpt.com/g/g-p-project/project", "", true},
		{"http", "http://chatgpt.com/c/12345678", "", true}, {"credentials", "https://user:password@chatgpt.com/c/12345678", "", true},
		{"wrong-port", "https://chatgpt.com:444/c/12345678", "", true}, {"dot-host", "https://chatgpt.com./c/12345678", "", true},
		{"encoded-separator", "https://chatgpt.com/x%2Fc/12345678", "", true}, {"dot-segment", "https://chatgpt.com/../c/12345678", "", true},
		{"control", "https://chatgpt.com/\nc/12345678", "", true}, {"long", strings.Repeat("x", 4097), "", true},
		{"generic", "https://example.invalid/work/42", "https://example.invalid/work/42", false},
	}
	for _, v := range tests {
		t.Run(v.name, func(t *testing.T) {
			route, _, _, err := CanonicalURL(v.url)
			if (err != nil) != v.bad || (!v.bad && route != v.want) {
				t.Fatalf("route=%q err=%v", route, err)
			}
		})
	}
	a, d, _, _ := CanonicalURL("https://example.invalid/task?token=one#pane")
	b, _, _, _ := CanonicalURL("https://example.invalid/task?token=two#pane")
	if a == b || strings.Contains(a, "token") || strings.Contains(d, "one") {
		t.Fatal("generic query collision or exposure")
	}
}
func TestContextRejectsPrivateAndUnknownOrigins(t *testing.T) {
	for name, change := range map[string]func(*Context){"private": func(c *Context) { c.Incognito = true }, "profile": func(c *Context) { c.Profile = "bad/profile" }, "session": func(c *Context) { c.Session = "" }, "tab": func(c *Context) { c.Tab = -1 }, "origin": func(c *Context) { c.URL = "https://unknown.invalid/a" }} {
		t.Run(name, func(t *testing.T) {
			c := ctx("a")
			change(&c)
			if _, err := ValidateContext(c, Defaults().AllowedOrigins); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
func TestHotkeyParsing(t *testing.T) {
	m, k, err := ParseHotkey("Ctrl+Alt+Shift+B")
	if err != nil || m != 7 || k != 'B' {
		t.Fatal(m, k, err)
	}
	for _, s := range []string{"", "Ctrl+C", "Ctrl+Alt+Ctrl+B", "Win+B", "Ctrl+Alt+F22", "Ctrl+Alt+"} {
		t.Run(s, func(t *testing.T) {
			if _, _, err := ParseHotkey(s); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
func TestSettingsValidation(t *testing.T) {
	for name, change := range map[string]func(*Settings){"slots": func(s *Settings) { s.Slots = 6 }, "history": func(s *Settings) { s.KeepDelivered = 0 }, "age": func(s *Settings) { s.KeepDays = 91 }, "timeout": func(s *Settings) { s.TimeoutSeconds = 0 }, "parallel": func(s *Settings) { s.MaxParallel = 6 }, "no-origin": func(s *Settings) { s.AllowedOrigins = nil }, "origin-path": func(s *Settings) { s.AllowedOrigins = []string{"https://example.invalid/path"} }, "duplicate-origin": func(s *Settings) { s.AllowedOrigins = append(s.AllowedOrigins, s.AllowedOrigins[0]) }, "extension": func(s *Settings) { s.ExtensionID = "bad" }, "hotkey-collision": func(s *Settings) { s.StopHotkey = s.ShowHotkey }} {
		t.Run(name, func(t *testing.T) {
			s := Defaults()
			change(&s)
			if err := ValidateSettings(s); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
func TestStreamDrainsAndHashesEverything(t *testing.T) {
	w := NewCaptureWriter(16)
	data := strings.Repeat("abcdef", 100)
	n, err := io.WriteString(w, data)
	if err != nil || n != len(data) {
		t.Fatal(n, err)
	}
	s := w.Snapshot()
	if len(s.Text) != 16 || s.Bytes != 600 || s.SHA256 != Hash(data) || !s.Truncated {
		t.Fatal(s)
	}
}
func TestUnicodeSplitAndBinaryOutput(t *testing.T) {
	w := NewCaptureWriter(64)
	p := []byte("one 日本語 😀\n")
	for _, b := range p {
		_, _ = w.Write([]byte{b})
	}
	s := w.Snapshot()
	if s.Text != string(p) || s.Truncated {
		t.Fatal(s)
	}
	_, _ = w.Write([]byte{0, 0xff, 1})
	s = w.Snapshot()
	if strings.ContainsRune(s.Text, 0) || !strings.ContainsRune(s.Text, '�') {
		t.Fatal(s)
	}
}
func TestWireFraming(t *testing.T) {
	var buf bytes.Buffer
	want := map[string]any{"text": "日本語\n😀"}
	if err := WriteFrame(&buf, want, MaxFrameBytes); err != nil {
		t.Fatal(err)
	}
	raw, err := ReadFrame(&buf, MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err = DecodeStrict(raw, &got, MaxFrameBytes); err != nil || got["text"] != want["text"] {
		t.Fatal(got, err)
	}
	for _, n := range []uint32{0, MaxFrameBytes + 1} {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], n)
		if _, err = ReadFrame(bytes.NewReader(b[:]), MaxFrameBytes); err == nil {
			t.Fatal("oversized frame accepted")
		}
	}
	if _, err = ReadFrame(strings.NewReader("x"), 16); err == nil {
		t.Fatal("short header")
	}
	if err = WriteFrame(io.Discard, want, 1); err == nil {
		t.Fatal("oversized response")
	}
}
func TestStrictJSON(t *testing.T) {
	type message struct {
		A int `json:"a"`
	}
	for _, raw := range []string{`{"a":1,"a":2}`, `{"a":1,"b":2}`, `{"a":1} {"a":2}`, `{"a":"x"}`, `{"a":null,"a":3}`, strings.Repeat("[", 34) + "0" + strings.Repeat("]", 34), `[}`, `{"a":1`, ``} {
		t.Run(fmt.Sprintf("%.30s", raw), func(t *testing.T) {
			var v message
			if err := DecodeStrict([]byte(raw), &v, 4096); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	var v message
	if err := DecodeStrict([]byte(`{"a":1}`), &v, 100); err != nil || v.A != 1 {
		t.Fatal(v, err)
	}
}
func TestStateRoundTripAndDefensiveCopy(t *testing.T) {
	e, m := fresh(t)
	j := capture(t, e, "A")
	s := e.Snapshot()
	s.Jobs[0].Command = "tamper"
	v, _ := e.Job(j.ID)
	if v.Command == "tamper" {
		t.Fatal("live state escaped")
	}
	e2, err := NewEngine(m)
	if err != nil {
		t.Fatal(err)
	}
	v, _ = e2.Job(j.ID)
	if v.ID != j.ID {
		t.Fatal("persistence lost")
	}
	s = e.Snapshot()
	s.Jobs[0].Command = "tamper"
	b, _ := json.Marshal(s)
	if _, err = NewEngine(&memory{data: b}); err == nil {
		t.Fatal("command hash tampering accepted")
	}
}
