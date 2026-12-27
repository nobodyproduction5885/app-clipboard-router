//go:build windows

package qualification

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/win"
)

// Workflow executes only two embedded, harmless PowerShell fixtures in a fresh,
// protected directory. It deliberately never touches a normal router database,
// real system clipboard, Edge, GUI, native-host registration, or user repositories.
// A successful fixture cannot be used as a substitute for those acceptance lanes.
func Workflow(out, pwsh string) (*Report, error) {
	if !filepath.IsAbs(out) || strings.HasPrefix(out, `\\`) {
		return nil, errors.New("workflow-test requires a new absolute local evidence directory")
	}
	if err := win.NoReparse(out); err != nil {
		return nil, err
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return nil, fmt.Errorf("Workflow output directory must not already exist: %w", err)
	}
	if err := win.PrivateDir(out); err != nil {
		return nil, err
	}
	r := &Report{
		Schema: 1, Product: "app-clipboard-router", Version: core.Version,
		Compiler: runtime.Version(), At: core.Timestamp(time.Now()),
		Scope:  "CLI fixture: two real managed PowerShell processes and encrypted SQLite URL-bound state; NO real clipboard, Edge, GUI, or ordinary app database.",
		Checks: []Check{}, Status: "PASS", Cleanup: "RETAINED_FOR_REVIEW",
		NativeEdge: "NOT_RUN", NativeClipboard: "NOT_RUN", NativeUI: "NOT_RUN",
	}
	fixture := filepath.Join(out, "fixture")
	finish := func() (*Report, error) {
		if r.Status == "PASS" {
			if err := win.NoReparse(fixture); err != nil {
				r.Status = "FAIL"
			} else if err := os.RemoveAll(fixture); err != nil {
				r.Status = "FAIL"
			} else {
				r.Cleanup = "PASS"
			}
		}
		data, err := json.MarshalIndent(r, "", "  ")
		if err == nil {
			err = os.WriteFile(filepath.Join(out, "workflow-smoke.json"), data, 0600)
		}
		if err != nil {
			return r, err
		}
		if r.Status != "PASS" {
			return r, errors.New("Isolated workflow qualification incomplete; evidence was retained for review")
		}
		return r, nil
	}
	test := func(id string, fn func() error) bool {
		start := time.Now()
		check := Check{ID: id, Status: "PASS"}
		func() {
			defer func() {
				if v := recover(); v != nil {
					check.Status = "FAIL"
					check.Detail = fmt.Sprint(v)
				}
			}()
			if err := fn(); err != nil {
				check.Status = "FAIL"
				check.Detail = err.Error()
			}
		}()
		check.DurationMS = time.Since(start).Milliseconds()
		r.Checks = append(r.Checks, check)
		if check.Status != "PASS" {
			r.Status = "FAIL"
			return false
		}
		return true
	}
	program, digest, resolveErr := win.ResolvePowerShell(pwsh)
	if resolveErr != nil {
		r.Checks = append(r.Checks, Check{ID: "workflow-powershell-identity", Status: "BLOCKED", Detail: resolveErr.Error()})
		r.Status = "BLOCKED"
		return finish()
	}
	if !test("workflow-fixture-isolation", func() error { return win.PrivateDir(fixture) }) {
		return finish()
	}
	var db *win.Database
	var engine *core.Engine
	if !test("workflow-encrypted-store-open", func() (err error) {
		db, err = win.OpenDatabase(filepath.Join(fixture, "data"))
		if err != nil {
			return err
		}
		engine, err = core.NewEngine(db)
		return err
	}) {
		if db != nil {
			db.Close()
		}
		return finish()
	}
	defer func() {
		if db != nil {
			db.Close()
		}
	}()
	ctxA := core.Context{Profile: "fixture-profile", Session: "fixture-session", Tab: 21, URL: "https://chatgpt.com/c/fixture-route-alpha", Title: "Isolated A"}
	ctxB := core.Context{Profile: "fixture-profile", Session: "fixture-session", Tab: 22, URL: "https://chatgpt.com/c/fixture-route-bravo", Title: "Isolated B"}
	var a, b core.Job
	if !test("workflow-capture-two-conversations", func() (err error) {
		a, err = engine.Capture(ctxA, "Start-Sleep -Seconds 4; Write-Output 'ROUTER_FIXTURE_ALPHA'", core.ID())
		if err != nil {
			return err
		}
		b, err = engine.Capture(ctxB, "Write-Output 'ROUTER_FIXTURE_BRAVO'", core.ID())
		if err != nil {
			return err
		}
		wrong := ctxB
		wrong.Profile = "different-profile"
		if _, err = engine.LatestContext(wrong); err == nil {
			return errors.New("A different profile was allowed to read B")
		}
		return nil
	}) {
		return finish()
	}
	var childA, childB *win.Child
	var waitedA, waitedB bool
	defer func() {
		// Never leave an owned test process running after a failed stage.
		if childA != nil && !waitedA {
			_ = childA.Cancel(core.Cancelled)
			childA.Wait(5*time.Second, nil)
		}
		if childB != nil && !waitedB {
			_ = childB.Cancel(core.Cancelled)
			childB.Wait(5*time.Second, nil)
		}
	}()
	var runA, runB core.Job
	if !test("workflow-approve-exact-fixed-fixtures", func() error {
		for _, p := range []string{"A", "B"} {
			if err := win.PrivateDir(filepath.Join(fixture, p)); err != nil {
				return err
			}
		}
		var err error
		runA, err = engine.BeginRun(a.ID, a.CommandHash, filepath.Join(fixture, "A"), program, digest, 15)
		if err != nil {
			return err
		}
		runB, err = engine.BeginRun(b.ID, b.CommandHash, filepath.Join(fixture, "B"), program, digest, 15)
		return err
	}) {
		return finish()
	}
	if !test("workflow-start-two-owned-powershell-processes", func() (err error) {
		childA, err = win.StartPowerShell(fixture, runA, func(pid uint32, resume func() error) error {
			if err := engine.ProcessStarted(runA.ID, runA.Run.ID, pid); err != nil {
				return err
			}
			return resume()
		})
		if err != nil {
			return err
		}
		childB, err = win.StartPowerShell(fixture, runB, func(pid uint32, resume func() error) error {
			if err := engine.ProcessStarted(runB.ID, runB.Run.ID, pid); err != nil {
				return err
			}
			return resume()
		})
		return err
	}) {
		return finish()
	}
	if !test("workflow-B-ready-while-A-not-ready", func() error {
		result := childB.Wait(15*time.Second, nil)
		waitedB = true
		if err := engine.Finish(runB.ID, runB.Run.ID, result.Status, result.Code, result.Output, result.Detail); err != nil {
			return err
		}
		if result.Status != core.Completed || !strings.Contains(result.Output.Stdout.Text, "ROUTER_FIXTURE_BRAVO") || strings.Contains(result.Output.Stdout.Text, "ROUTER_FIXTURE_ALPHA") {
			return errors.New("B output or exit did not match its own PowerShell process")
		}
		latestA, err := engine.LatestContext(ctxA)
		if err != nil || latestA.Execution != core.Running {
			return errors.New("A did not remain pending while B completed")
		}
		if _, _, err := engine.StartContextCopy(ctxA, a.ID); err == nil {
			return errors.New("A copied an unfinished result")
		}
		wrongTab := ctxB
		wrongTab.Tab = 99
		if _, _, err := engine.StartContextCopy(wrongTab, b.ID); err == nil {
			return errors.New("A different tab was allowed to copy B")
		}
		return nil
	}) {
		return finish()
	}
	if !test("workflow-A-completion-and-no-stale-fallback", func() error {
		result := childA.Wait(15*time.Second, nil)
		waitedA = true
		if err := engine.Finish(runA.ID, runA.Run.ID, result.Status, result.Code, result.Output, result.Detail); err != nil {
			return err
		}
		if result.Status != core.Completed || !strings.Contains(result.Output.Stdout.Text, "ROUTER_FIXTURE_ALPHA") || strings.Contains(result.Output.Stdout.Text, "ROUTER_FIXTURE_BRAVO") {
			return errors.New("A output or exit did not match its own PowerShell process")
		}
		newer, err := engine.Capture(ctxA, "Write-Output 'ROUTER_FIXTURE_NEWER'", core.ID())
		if err != nil {
			return err
		}
		if _, _, err := engine.StartContextCopy(ctxA, a.ID); err == nil {
			return errors.New("Old completed A output was selected after newer capture")
		}
		if _, _, err := engine.StartContextCopy(ctxA, newer.ID); err == nil {
			return errors.New("Newest captured A was not reported NOT READY")
		}
		return nil
	}) {
		return finish()
	}
	if !test("workflow-synthetic-copy-receipts-not-website-delivery", func() error {
		c, text, err := engine.StartContextCopy(ctxB, b.ID)
		if err != nil || !strings.Contains(text, "ROUTER_FIXTURE_BRAVO") || strings.Contains(text, "ROUTER_FIXTURE_ALPHA") {
			return errors.New("Wrong result formatted for B copy")
		}
		if err := engine.Confirm(b.ID, c.ID, c.Target); err == nil {
			return errors.New("Uncompleted copy receipt was confirmed as sent")
		}
		// This fixture does NOT write to the real Windows clipboard. Model the
		// unsuccessful boundary explicitly rather than forging a Copied receipt.
		if err := engine.FinishCopy(b.ID, c.ID, 0, false); err != nil {
			return err
		}
		j, err := engine.Job(b.ID)
		if err != nil || j.Delivery != core.CopyFailed {
			return errors.New("Synthetic copy failure was not recorded truthfully")
		}
		if err := engine.Confirm(b.ID, c.ID, c.Target); err == nil {
			return errors.New("Failed copy was confirmed as delivered")
		}
		return nil
	}) {
		return finish()
	}
	if !test("workflow-private-restart-and-identities", func() error {
		if err := db.Integrity(); err != nil {
			return err
		}
		db.Close()
		db = nil
		reopened, err := win.OpenDatabase(filepath.Join(fixture, "data"))
		if err != nil {
			return err
		}
		db = reopened
		reopenedEngine, err := core.NewEngine(db)
		if err != nil {
			return err
		}
		aJob, err := reopenedEngine.LatestContext(ctxA)
		if err != nil || aJob.Execution != core.Captured {
			return errors.New("Newest pending A changed on restart")
		}
		bJob, err := reopenedEngine.LatestContext(ctxB)
		if err != nil || bJob.ID != b.ID || bJob.Delivery != core.CopyFailed || !strings.Contains(bJob.Output.Stdout.Text, "ROUTER_FIXTURE_BRAVO") {
			return errors.New("B state/identity changed on restart")
		}
		return db.Integrity()
	}) {
		return finish()
	}
	// Windows WAL/SQLite file handles must be closed before owned cleanup.
	if db != nil {
		db.Close()
		db = nil
	}
	return finish()
}
