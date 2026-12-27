//go:build windows

// Package qualification exercises native adapters only after an explicit CLI
// self-test request, exclusively in a new owner-supplied fixture directory.
package qualification

import (
	"bytes"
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

type Check struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Detail     string `json:"detail"`
	DurationMS int64  `json:"durationMs"`
}
type Report struct {
	Schema          int     `json:"schemaVersion"`
	Product         string  `json:"product"`
	Version         string  `json:"version"`
	Compiler        string  `json:"compiler"`
	At              string  `json:"at"`
	Scope           string  `json:"scope"`
	Checks          []Check `json:"checks"`
	Status          string  `json:"status"`
	Cleanup         string  `json:"cleanup"`
	NativeEdge      string  `json:"installedEdge"`
	NativeClipboard string  `json:"realClipboard"`
	NativeUI        string  `json:"desktopUI"`
}

func Run(out, pwsh string) (*Report, error) {
	if !filepath.IsAbs(out) || strings.HasPrefix(out, `\\`) {
		return nil, errors.New("Use a new absolute local output directory.")
	}
	if err := win.NoReparse(out); err != nil {
		return nil, err
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return nil, fmt.Errorf("Output directory must not exist: %w", err)
	}
	if err := win.PrivateDir(out); err != nil {
		return nil, err
	}
	report := &Report{Schema: 1, Product: "app-clipboard-router", Version: core.Version, Compiler: runtime.Version(), At: core.Timestamp(time.Now()), Scope: "Isolated current-user Windows API and fixed PowerShell fixtures; no real clipboard, UI, Edge profile or native-host registration touched.", Checks: []Check{}, Status: "PASS", Cleanup: "NOT_RUN", NativeEdge: "NOT_RUN", NativeClipboard: "NOT_RUN", NativeUI: "NOT_RUN"}
	fixture := filepath.Join(out, "fixture")
	if err := win.PrivateDir(fixture); err != nil {
		return nil, err
	}
	test := func(id string, fn func() error) {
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
		if check.Status != "PASS" {
			report.Status = "FAIL"
		}
		report.Checks = append(report.Checks, check)
	}
	test("dpapi-roundtrip-and-tamper-refusal", func() error {
		input := []byte("Synthetic Ω — fixture only")
		encrypted, err := win.Protect(input)
		if err != nil {
			return err
		}
		if bytes.Contains(encrypted, input) {
			return errors.New("Protected blob exposed the exact fixture text.")
		}
		plain, err := win.Unprotect(encrypted)
		if err != nil || !bytes.Equal(plain, input) {
			return errors.New("DPAPI roundtrip mismatch.")
		}
		encrypted[len(encrypted)-1] ^= 1
		if _, err = win.Unprotect(encrypted); err == nil {
			return errors.New("Tampered DPAPI blob was accepted.")
		}
		return nil
	})
	test("sqlite-persistence-recovery-and-integrity", func() error {
		root := filepath.Join(fixture, "sqlite")
		db, err := win.OpenDatabase(root)
		if err != nil {
			return err
		}
		engine, err := core.NewEngine(db)
		if err != nil {
			db.Close()
			return err
		}
		ctx := core.Context{Profile: "fixture", Session: "test", Tab: 1, URL: "https://chatgpt.com/c/fixture-synthetic", Title: "Synthetic acceptance"}
		job, err := engine.Capture(ctx, "Write-Output 'fixture'", core.ID())
		if err != nil {
			db.Close()
			return err
		}
		if err = engine.AttachOutput(job.ID, "synthetic output"); err != nil {
			db.Close()
			return err
		}
		if _, _, err = engine.StartCopy(job.ID, "fixture-only-no-clipboard"); err != nil {
			db.Close()
			return err
		}
		if err = db.Integrity(); err != nil {
			db.Close()
			return err
		}
		db.Close()
		db, err = win.OpenDatabase(root)
		if err != nil {
			return err
		}
		defer db.Close()
		engine, err = core.NewEngine(db)
		if err != nil {
			return err
		}
		restored, err := engine.Job(job.ID)
		if err != nil {
			return err
		}
		if restored.CommandHash != job.CommandHash || restored.Delivery != core.DeliveryUncertain {
			return errors.New("Reopened state/uncertain copy receipt mismatch.")
		}
		return db.Integrity()
	})
	test("sqlite-stale-writer-refusal", func() error {
		root := filepath.Join(fixture, "conflict")
		a, err := win.OpenDatabase(root)
		if err != nil {
			return err
		}
		defer a.Close()
		b, err := win.OpenDatabase(root)
		if err != nil {
			return err
		}
		defer b.Close()
		if _, err = a.Load(); err != nil {
			return err
		}
		if _, err = b.Load(); err != nil {
			return err
		}
		if err = a.Save([]byte(`{"fixture":1}`)); err != nil {
			return err
		}
		if err = b.Save([]byte(`{"fixture":2}`)); err == nil {
			return errors.New("A stale writer overwrote a newer database revision.")
		}
		return nil
	})
	test("private-native-manifest-origin-refusal", func() error {
		root := filepath.Join(fixture, "origin")
		if err := win.PrivateDir(root); err != nil {
			return err
		}
		manifest := win.NativeManifest{Name: win.HostName, Description: "fixture", Type: "stdio", Path: filepath.Join(root, "fixture.exe"), AllowedOrigins: []string{"chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"}}
		data, _ := json.Marshal(manifest)
		if err := os.WriteFile(filepath.Join(root, "native-host.json"), data, 0600); err != nil {
			return err
		}
		if err := win.NativeOriginAllowed(root, manifest.AllowedOrigins[0], manifest.Path); err != nil {
			return err
		}
		if err := win.NativeOriginAllowed(root, "chrome-extension://bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/", manifest.Path); err == nil {
			return errors.New("Wrong extension origin was accepted.")
		}
		return nil
	})
	program, hash, resolveErr := win.ResolvePowerShell(pwsh)
	fixtures := []struct {
		id, command string
		status      core.Execution
		timeout     time.Duration
		cancel      bool
		assert      func(win.Completion) error
	}{
		{"powershell-unicode-and-stream-separation", `[Console]::Out.Write('hello Ω —'); [Console]::Error.Write('diagnostic'); exit 0`, core.Completed, 15 * time.Second, false, func(c win.Completion) error {
			if !strings.Contains(c.Output.Stdout.Text, "hello Ω —") || !strings.Contains(c.Output.Stderr.Text, "diagnostic") {
				return errors.New("Unicode/stdout/stderr did not match.")
			}
			return nil
		}},
		{"powershell-nonzero-exit", `[Console]::Error.Write('expected failure'); exit 7`, core.Failed, 15 * time.Second, false, func(c win.Completion) error {
			if c.Code == nil || *c.Code != 7 {
				return errors.New("Exit 7 was not preserved.")
			}
			return nil
		}},
		{"powershell-throw", `throw 'expected fixture exception'`, core.Failed, 15 * time.Second, false, nil},
		{"powershell-timeout", `Start-Sleep -Seconds 30`, core.TimedOut, 800 * time.Millisecond, false, nil},
		{"powershell-cancel", `Start-Sleep -Seconds 30`, core.Cancelled, 15 * time.Second, true, nil},
		{"powershell-bounded-large-streams", `[Console]::Out.Write(('x' * 100000)); [Console]::Error.Write(('y' * 90000)); exit 0`, core.Completed, 15 * time.Second, false, func(c win.Completion) error {
			if c.Output.Stdout.Bytes != 100000 || c.Output.Stderr.Bytes != 90000 || !c.Output.Stdout.Truncated || !c.Output.Stderr.Truncated {
				return errors.New("Bounded output capture/byte accounting mismatch.")
			}
			if c.Output.Stdout.SHA256 != core.Hash(strings.Repeat("x", 100000)) {
				return errors.New("Full stream hash mismatch.")
			}
			return nil
		}},
	}
	for _, f := range fixtures {
		if resolveErr != nil {
			report.Checks = append(report.Checks, Check{ID: f.id, Status: "BLOCKED", Detail: resolveErr.Error()})
			if report.Status == "PASS" {
				report.Status = "BLOCKED"
			}
			continue
		}
		test(f.id, func() error {
			job := core.Job{ID: core.ID(), Command: f.command, CommandHash: core.Hash(f.command), Execution: core.Running, Run: core.Run{ID: core.ID(), Program: program, ProgramHash: hash, Directory: fixture, ApprovalHash: core.Hash("explicit-fixed-synthetic-self-test"), TimeoutSeconds: 15}}
			child, err := win.StartPowerShell(fixture, job, nil)
			if err != nil {
				return err
			}
			if f.cancel {
				time.Sleep(100 * time.Millisecond)
				if err = child.Cancel(core.Cancelled); err != nil {
					return err
				}
			}
			result := child.Wait(f.timeout, nil)
			if result.Status != f.status {
				return fmt.Errorf("Expected %s, observed %s: %s; stderr: %.2000s", f.status, result.Status, result.Detail, result.Output.Stderr.Text)
			}
			if !result.Output.Available {
				return errors.New("Terminal fixture did not expose copyable output.")
			}
			if f.assert != nil {
				return f.assert(result)
			}
			return nil
		})
	}
	if report.Status == "PASS" {
		if err := win.NoReparse(fixture); err != nil {
			report.Status = "FAIL"
			report.Cleanup = "FAIL"
		} else if err = os.RemoveAll(fixture); err != nil {
			report.Status = "FAIL"
			report.Cleanup = "FAIL"
		} else {
			report.Cleanup = "PASS"
		}
	} else {
		report.Cleanup = "RETAINED_FOR_REVIEW"
	}
	data, _ := json.MarshalIndent(report, "", "  ")
	if err := os.WriteFile(filepath.Join(out, "native-self-test.json"), data, 0600); err != nil {
		return report, err
	}
	if report.Status != "PASS" {
		return report, errors.New("Native fixture qualification did not pass. Preserve the report and retained fixture; no system policy was changed.")
	}
	return report, nil
}
