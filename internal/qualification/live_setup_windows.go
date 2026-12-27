//go:build windows

package qualification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/win"
)

// LiveSetup is a fully contained interprocess test for CLI setup and readback.
// It launches the matching GUI EXE in a deliberately headless fixture-host mode.
// It NEVER uses the regular app DB/mutex/pipe, installed Edge, real clipboard,
// user-supplied command execution or real desktop hotkeys. Owned-process kill at
// teardown does not qualify ordinary graceful GUI/tray shutdown.
func LiveSetup(out, pwsh string) (*Report, error) {
	if !filepath.IsAbs(out) || strings.HasPrefix(out, `\\`) {
		return nil, errors.New("live-setup-test requires a new absolute local output directory")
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

	report := &Report{
		Schema: 1, Product: "app-clipboard-router", Version: core.Version,
		Compiler: runtime.Version(), At: core.Timestamp(time.Now()),
		Scope:  "Isolated headless GUI-executable host + matching CLI setup/doctor IPC. No normal app store, GUI rendering, global STOP, clipboard or Edge.",
		Checks: []Check{}, Status: "PASS", Cleanup: "RETAINED_FOR_REVIEW",
		NativeEdge: "NOT_RUN", NativeClipboard: "NOT_RUN", NativeUI: "NOT_RUN",
	}
	fixture := filepath.Join(out, "isolated-app-data")
	var host *exec.Cmd
	hostStopped := false
	stopHost := func() error {
		if host == nil || hostStopped {
			return nil
		}
		hostStopped = true
		if host.Process == nil {
			return nil
		}
		// Only the exact subprocess created above is terminated. No PID/name
		// discovery, global process kill or unrelated application shutdown.
		err := host.Process.Kill()
		waitErr := host.Wait()
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		_ = waitErr // forced fixture termination is expected, not an app PASS
		return nil
	}
	test := func(id string, fn func() error) bool {
		start := time.Now()
		result := Check{ID: id, Status: "PASS"}
		func() {
			defer func() {
				if p := recover(); p != nil {
					result.Status = "FAIL"
					result.Detail = fmt.Sprint(p)
				}
			}()
			if err := fn(); err != nil {
				result.Status = "FAIL"
				result.Detail = err.Error()
			}
		}()
		result.DurationMS = time.Since(start).Milliseconds()
		report.Checks = append(report.Checks, result)
		if result.Status != "PASS" {
			report.Status = "FAIL"
			return false
		}
		return true
	}
	finalize := func() (*Report, error) {
		if err := stopHost(); err != nil {
			report.Status = "FAIL"
			report.Checks = append(report.Checks, Check{ID: "owned-fixture-host-stop", Status: "FAIL", Detail: err.Error()})
		} else if host != nil {
			report.Checks = append(report.Checks, Check{ID: "owned-fixture-host-stop", Status: "PASS", Detail: "Only the known spawned headless fixture process was terminated; graceful desktop GUI shutdown not tested."})
		}
		if report.Status == "PASS" {
			if err := win.NoReparse(fixture); err != nil {
				report.Status = "FAIL"
				report.Checks = append(report.Checks, Check{ID: "fixture-cleanup", Status: "FAIL", Detail: err.Error()})
			} else if err := os.RemoveAll(fixture); err != nil {
				report.Status = "FAIL"
				report.Checks = append(report.Checks, Check{ID: "fixture-cleanup", Status: "FAIL", Detail: err.Error()})
			} else {
				report.Cleanup = "PASS"
				report.Checks = append(report.Checks, Check{ID: "fixture-cleanup", Status: "PASS"})
			}
		}
		data, err := json.MarshalIndent(report, "", "  ")
		if err == nil {
			err = os.WriteFile(filepath.Join(out, "live-setup.json"), data, 0600)
		}
		if err != nil {
			return report, err
		}
		if report.Status != "PASS" {
			return report, errors.New("Isolated live CLI setup did not qualify; preserve evidence")
		}
		return report, nil
	}

	// Refuse nested fixture selectors: a new fixture cannot silently inherit
	// another test's database authority.
	var token, program, expectedHash, gui, cli string
	if !test("fixture-and-powershell-identity", func() error {
		_, active, err := win.FixtureOverride()
		if err != nil {
			return err
		}
		if active {
			return errors.New("Nested test-instance environment is refused")
		}
		program, expectedHash, err = win.ResolvePowerShell(pwsh)
		if err != nil {
			return err
		}
		cli, err = os.Executable()
		if err != nil {
			return err
		}
		gui = filepath.Join(filepath.Dir(cli), "ClipboardRouter.exe")
		if err = win.NoReparse(gui); err != nil {
			return err
		}
		info, err := os.Stat(gui)
		if err != nil || info.IsDir() || info.Size() == 0 {
			return errors.New("Matching nonempty ClipboardRouter.exe sibling is required")
		}
		_, err = win.FileHash(gui)
		return err
	}) {
		return finalize()
	}
	if !test("create-disjoint-private-fixture-root", func() (err error) {
		token, err = win.NewFixtureRoot(fixture)
		return err
	}) {
		return finalize()
	}
	env := win.FixtureEnvironment(fixture, token)
	if !test("launch-owned-headless-fixture-host", func() error {
		host = exec.Command(gui, "--fixture-host")
		host.Env = env
		host.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return host.Start()
	}) {
		return finalize()
	}

	// Each CLI subprocess must be the sibling of the spawned host. The IPC
	// client validates server executable identity before accepting any reply.
	invoke := func(args ...string) (map[string]any, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, cli, args...)
		c.Env = env
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		bytes, err := c.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("Named CLI operation %s refused: %w: %.300s", args[0], err, bytes)
		}
		var result map[string]any
		if len(bytes) > 8192 || json.Unmarshal(bytes, &result) != nil {
			return nil, errors.New("CLI did not provide a valid bounded JSON response")
		}
		return result, nil
	}
	if !test("doctor-connects-only-to-matching-fixture-host", func() error {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if host.ProcessState != nil && host.ProcessState.Exited() {
				return errors.New("Owned fixture host exited before readiness")
			}
			status, err := invoke("doctor")
			if err == nil && status["desktopConnected"] == true {
				if status["stopHotkeyRegistered"] != false {
					return errors.New("Headless fixture falsely claimed a registered global STOP shortcut")
				}
				if status["fixtureMode"] != true {
					return errors.New("Doctor did not identify the isolated fixture context")
				}
				if status["edgeHostRegistered"] == true {
					return errors.New("Headless fixture unexpectedly reports a registered Edge host")
				}
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("Matching private fixture host did not become ready")
	}) {
		return finalize()
	}
	if !test("setup-pwsh-authorized-same-instance", func() error {
		r, err := invoke("setup", "pwsh", "--path", program, "--yes")
		if err != nil {
			return err
		}
		if r["ok"] != true || !strings.EqualFold(fmt.Sprint(r["powerShellPath"]), program) || !strings.EqualFold(fmt.Sprint(r["powerShellHash"]), expectedHash) {
			return errors.New("Setup acknowledgment did not bind the exact approved PowerShell executable/hash")
		}
		return nil
	}) {
		return finalize()
	}
	if !test("doctor-readback-and-no-production-binding", func() error {
		r, err := invoke("doctor")
		if err != nil {
			return err
		}
		if r["desktopConnected"] != true || r["fixtureMode"] != true ||
			!strings.EqualFold(fmt.Sprint(r["powerShellPath"]), program) ||
			!strings.EqualFold(fmt.Sprint(r["powerShellHash"]), expectedHash) ||
			r["edgeHostRegistered"] == true || r["stopHotkeyRegistered"] != false {
			return errors.New("Live fixture doctor did not read back exact isolated setup, or claimed untested Edge/STOP features")
		}
		return nil
	}) {
		return finalize()
	}
	return finalize()
}
