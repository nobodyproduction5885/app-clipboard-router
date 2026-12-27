package core

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAtomicContextCopy(t *testing.T) {
	e, _ := fresh(t)
	old := ready(t, e, "A")
	c, text, err := e.StartContextCopy(ctx("A"), old.ID)
	if err != nil || c.Target == "" || !strings.Contains(text, old.ID[:8]) {
		t.Fatal(c, text, err)
	}
	if _, _, err = e.StartContextCopy(ctx("A"), old.ID); err == nil {
		t.Fatal("overlapping pending copy accepted")
	}
	if err = e.FinishCopy(old.ID, c.ID, 12, true); err != nil {
		t.Fatal(err)
	}
	newer := capture(t, e, "A")
	if _, _, err = e.StartContextCopy(ctx("A"), old.ID); err == nil {
		t.Fatal("old output selected after a newer capture")
	}
	if _, _, err = e.StartContextCopy(ctx("A"), newer.ID); err == nil {
		t.Fatal("pending output copied")
	}
	other := ctx("A")
	other.Tab = 19
	if _, _, err = e.StartContextCopy(other, newer.ID); err == nil {
		t.Fatal("duplicate tab accepted")
	}
	other.Profile = "another-profile"
	if _, _, err = e.StartContextCopy(other, newer.ID); err == nil {
		t.Fatal("cross-profile copy accepted")
	}
	other.URL = "http://unsafe.invalid/"
	if _, _, err = e.StartContextCopy(other, newer.ID); err == nil {
		t.Fatal("unsafe origin accepted")
	}
}
func TestCopyRecoveryRetainsLatestReceiptIdentity(t *testing.T) {
	e, m := fresh(t)
	j := ready(t, e, "A")
	c, _, err := e.StartCopy(j.ID, "A")
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := NewEngine(m)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := recovered.Job(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if latest.Delivery != DeliveryUncertain || latest.Copies[0].ID != c.ID {
		t.Fatal("recovery invented a receipt")
	}
	if err = recovered.Confirm(j.ID, c.ID, "A"); err == nil {
		t.Fatal("uncertain write was confirmed without a successful copy")
	}
	if _, _, err = recovered.StartCopy(j.ID, "A"); err != nil {
		t.Fatal("explicit retry should create a new attempt", err)
	}
}
func TestProtocolNeverAuthorizesCommandExecution(t *testing.T) {
	for _, mode := range []bool{true, false} {
		for _, action := range []string{"run", "eval", "shell", "approve", "save-settings", "register", "unknown", ""} {
			if AllowedAction(action, mode) {
				t.Fatalf("%s allowed browser=%v", action, mode)
			}
		}
	}
	for _, action := range []string{"capture", "check", "copy", "confirm", "rebind", "open", "auto"} {
		if !AllowedAction(action, true) {
			t.Fatal(action)
		}
	}
	for _, action := range []string{"status", "open", "stop-all", "setup-pwsh", "setup-edge", "remove-edge"} {
		if !AllowedAction(action, false) {
			t.Fatal(action)
		}
	}
	for _, action := range []string{"setup-pwsh", "setup-edge", "remove-edge"} {
		if AllowedAction(action, true) {
			t.Fatalf("Browser was permitted to configure %s", action)
		}
	}
	if AllowedAction("capture", false) || AllowedAction("stop-all", true) {
		t.Fatal("caller boundaries lost")
	}
	r := Failure(errors.New("fixture"))
	if r.OK || r.Version != 1 || r.Message != "fixture" {
		t.Fatal(r)
	}
}
func TestStatusAndResponseAxes(t *testing.T) {
	e, _ := fresh(t)
	j := capture(t, e, "A")
	if !strings.Contains(Status(j), "review and run") {
		t.Fatal(Status(j))
	}
	j = run(t, e, j)
	if !strings.Contains(Status(j), "running") {
		t.Fatal(Status(j))
	}
	r := ResponseFor(j)
	if r.Available || r.Execution != Running || r.JobID != j.ID {
		t.Fatal(r)
	}
	j = finish(t, e, j, 0)
	if Status(j) != "READY" {
		t.Fatal(Status(j))
	}
	c, _, _ := e.StartCopy(j.ID, "A")
	j, _ = e.Job(j.ID)
	if ResponseFor(j).CopyID != "" {
		t.Fatal("pending write exposed a successful copy receipt")
	}
	if err := e.FinishCopy(j.ID, c.ID, 7, true); err != nil {
		t.Fatal(err)
	}
	j, _ = e.Job(j.ID)
	if ResponseFor(j).CopyID != c.ID {
		t.Fatal("successful copy missing")
	}
	if err := e.Confirm(j.ID, c.ID, "A"); err != nil {
		t.Fatal(err)
	}
	j, _ = e.Job(j.ID)
	if !strings.Contains(Status(j), "user confirmed") {
		t.Fatal(Status(j))
	}
	j.Execution = Failed
	j.Delivery = NotCopied
	if !strings.Contains(Status(j), "FAILED") {
		t.Fatal(Status(j))
	}
	j.Output.Available = false
	if !strings.Contains(Status(j), "interrupted") {
		t.Fatal(Status(j))
	}
}
func TestCorruptDurableRecordsFailClosed(t *testing.T) {
	e, _ := fresh(t)
	j := ready(t, e, "A")
	deliver(t, e, j)
	original := e.Snapshot()
	mutations := map[string]func(*State){
		"short id":                    func(s *State) { s.Jobs[0].ID = "short" },
		"copy id":                     func(s *State) { s.Jobs[0].Copies[0].ID = "x" },
		"bad run digest":              func(s *State) { s.Jobs[0].Run.ApprovalHash = "bad" },
		"bad run id":                  func(s *State) { s.Jobs[0].Run.ID = "x" },
		"unsupported delivery":        func(s *State) { s.Jobs[0].Delivery = "INVENTED" },
		"unsupported execution":       func(s *State) { s.Jobs[0].Execution = "INVENTED" },
		"bad creation":                func(s *State) { s.Jobs[0].CreatedAt = "yesterday" },
		"source profile":              func(s *State) { s.Jobs[0].Source.Profile = "wrong profile" },
		"source key":                  func(s *State) { s.Jobs[0].Source.Key = Hash("mismatched") },
		"command corrupt":             func(s *State) { s.Jobs[0].Command += "modified" },
		"completed exit":              func(s *State) { s.Jobs[0].Run.ExitCode = nil },
		"running ready":               func(s *State) { s.Jobs[0].Execution = Running },
		"unknown copy state":          func(s *State) { s.Jobs[0].Copies[0].State = "PASTED_SO_SENT" },
		"missing confirmed timestamp": func(s *State) { s.Jobs[0].Copies[0].ConfirmedAt = "" },
		"missing receipt":             func(s *State) { s.Jobs[0].Copies = nil },
		"receipt mismatch":            func(s *State) { s.Jobs[0].Delivery = Copied },
		"oversized output":            func(s *State) { s.Jobs[0].Output.Stdout.Text = strings.Repeat("x", MaxStreamBytes+1) },
		"invalid stream hash":         func(s *State) { s.Jobs[0].Output.Stdout.SHA256 = "bad" },
		"oversized detail":            func(s *State) { s.Jobs[0].Run.Detail = strings.Repeat("x", 4097) },
		"oversized copies": func(s *State) {
			for len(s.Jobs[0].Copies) <= MaxCopies {
				s.Jobs[0].Copies = append(s.Jobs[0].Copies, s.Jobs[0].Copies[0])
			}
		},
		"negative bound": func(s *State) { s.Jobs[0].Source.BoundTab = -1 },
		"bad nonce":      func(s *State) { s.Receipts[0].Nonce = "?" },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			s := Clone(original)
			mutate(&s)
			b, _ := json.Marshal(s)
			if _, err := NewEngine(&memory{data: b}); err == nil {
				t.Fatal("corruption silently accepted")
			}
		})
	}
}
func TestRecoverySaveFailureIsNotHidden(t *testing.T) {
	e, m := fresh(t)
	run(t, e, capture(t, e, "A"))
	m.fail = true
	if _, err := NewEngine(m); err == nil {
		t.Fatal("recovery reported success without persisting uncertainty")
	}
}
