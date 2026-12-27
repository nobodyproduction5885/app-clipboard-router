//go:build windows

// This executable is the narrow Edge native-messaging bridge and local CLI.
// It cannot approve or launch arbitrary copied commands.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/qualification"
	"clipboard.local/router/internal/win"
)

func main() {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "chrome-extension://") {
		response := bridge(os.Args[1])
		if err := core.WriteFrame(os.Stdout, response, core.MaxFrameBytes); err != nil {
			os.Exit(1)
		}
		return
	}
	if err := cli(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func call(request core.Request) (core.Response, error) {
	var response core.Response
	root, err := win.DataRoot()
	if err != nil {
		return response, err
	}
	exe, err := os.Executable()
	if err != nil {
		return response, err
	}
	if err = win.NoReparse(exe); err != nil {
		return response, err
	}
	pipe, err := win.PipeName(root)
	if err != nil {
		return response, err
	}
	err = win.PipeCall(pipe, filepath.Join(filepath.Dir(exe), "ClipboardRouter.exe"), request, &response)
	return response, err
}
func bridge(origin string) core.Response {
	exe, err := os.Executable()
	if err != nil {
		return core.Failure(err)
	}
	root, err := win.DataRoot()
	if err != nil {
		return core.Failure(err)
	}
	if err = win.NativeOriginAllowed(root, origin, exe); err != nil {
		return core.Failure(err)
	}
	b, err := core.ReadFrame(os.Stdin, 65536)
	if err != nil {
		return core.Failure(err)
	}
	var request core.Request
	if err = core.DecodeStrict(b, &request, 65536); err != nil {
		return core.Failure(err)
	}
	// The argv origin supplied by Edge, checked against the installation manifest,
	// replaces (never trusts) any JSON origin. This is not a same-user malware sandbox.
	request.Origin = origin
	if request.Version != 1 || !core.AllowedAction(request.Action, true) {
		return core.Failure(errors.New("Unsupported native action; command execution is not available through this bridge."))
	}
	response, err := call(request)
	if err != nil {
		return core.Failure(err)
	}
	return response
}
func cli(args []string) error {
	if len(args) == 0 {
		return errors.New("Usage: nw-clipboard-router version | doctor | status | open | stop-all | setup pwsh --path FULL_PATH --yes | setup edge --extension-id ID --yes | setup remove-edge --yes | self-test --out NEW_DIRECTORY [--pwsh FULL_PATH] | test-instance --out NEW_DIRECTORY --pwsh FULL_PATH | workflow-test --out NEW_DIRECTORY [--pwsh FULL_PATH] | clipboard-test --out NEW_DIRECTORY --yes | acceptance --out NEW_DIRECTORY [--pwsh FULL_PATH] [--clipboard --yes]")
	}
	if args[0] == "version" && len(args) == 1 {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"product": "app-clipboard-router", "version": core.Version, "compiler": runtime.Version(), "target": runtime.GOOS + "/" + runtime.GOARCH, "nativeAcceptance": "NOT_ESTABLISHED_BY_VERSION"})
	}
	if args[0] == "setup" {
		request, err := core.ParseSetup(args[1:])
		if err != nil {
			return err
		}
		response, err := call(request)
		if err != nil {
			return err
		}
		if err = json.NewEncoder(os.Stdout).Encode(response); err != nil {
			return err
		}
		if !response.OK {
			return errors.New(response.Message)
		}
		return nil
	}
	if args[0] == "doctor" && len(args) == 1 {
		response, err := call(core.Request{Version: 1, Action: "status", Nonce: core.ID(), SentAt: time.Now().UnixMilli()})
		if err != nil {
			return fmt.Errorf("Desktop application must be running to inspect its settings: %w", err)
		}
		_, fixtureMode, fixtureErr := win.FixtureOverride()
		if fixtureErr != nil {
			return fixtureErr
		}
		// The report deliberately distinguishes runtime readiness from installed
		// Edge or clipboard acceptance. A reachable tray is not a release PASS.
		status := "SETUP_REQUIRED"
		if response.StopReady && response.PowerShellHash != "" {
			status = "DESKTOP_CONFIGURED"
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"status": status, "desktopConnected": response.OK,
			"stopHotkeyRegistered":    response.StopReady,
			"powerShellPath":          response.PowerShellPath,
			"powerShellHash":          response.PowerShellHash,
			"extensionId":             response.ExtensionID,
			"edgeHostRegistered":      response.HostRegistered,
			"installedEdgeAcceptance": "NOT_ESTABLISHED",
			"realClipboardAcceptance": "NOT_ESTABLISHED",
			"guiWorkflowAcceptance":   "NOT_ESTABLISHED",
			"fixtureMode":             fixtureMode,
		})
	}
	if args[0] == "test-instance" {
		fs := flag.NewFlagSet("test-instance", flag.ContinueOnError)
		out := fs.String("out", "", "new owned directory for isolated matching CLI/host setup")
		pwsh := fs.String("pwsh", "", "full verified PowerShell 7 executable path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" || *pwsh == "" || fs.NArg() != 0 {
			return errors.New("test-instance requires --out NEW_DIRECTORY --pwsh FULL_PATH")
		}
		report, err := qualification.LiveSetup(*out, *pwsh)
		if report != nil {
			_ = json.NewEncoder(os.Stdout).Encode(report)
		}
		return err
	}
	if args[0] == "workflow-test" {
		fs := flag.NewFlagSet("workflow-test", flag.ContinueOnError)
		out := fs.String("out", "", "new private absolute directory for synthetic A/B job fixture")
		pwsh := fs.String("pwsh", "", "full path of a hashable installed pwsh.exe")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" || fs.NArg() != 0 {
			return errors.New("workflow-test requires --out NEW_DIRECTORY; it never uses normal app data or the OS clipboard")
		}
		report, err := qualification.Workflow(*out, *pwsh)
		if report != nil {
			_ = json.NewEncoder(os.Stdout).Encode(report)
		}
		return err
	}
	if args[0] == "acceptance" {
		fs := flag.NewFlagSet("acceptance", flag.ContinueOnError)
		out := fs.String("out", "", "new owned directory for aggregated native and workflow receipts")
		pwsh := fs.String("pwsh", "", "exact full installed pwsh.exe path")
		clipboard := fs.Bool("clipboard", false, "include a real text-only system clipboard acceptance test")
		liveSetup := fs.Bool("live-setup", false, "also test isolated same-installation CLI/host setup and doctor readback")
		yes := fs.Bool("yes", false, "explicit consent for temporary text-only system clipboard modification")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" || fs.NArg() != 0 || (*clipboard && !*yes) || (!*clipboard && *yes) {
			return errors.New("acceptance requires --out NEW_DIRECTORY [--pwsh FULL_PATH] [--clipboard --yes]; clipboard is untouched without explicit --clipboard --yes")
		}
		report, err := qualification.Acceptance(*out, *pwsh, *clipboard, *liveSetup)
		if report != nil {
			_ = json.NewEncoder(os.Stdout).Encode(report)
		}
		return err
	}
	if args[0] == "clipboard-test" {
		fs := flag.NewFlagSet("clipboard-test", flag.ContinueOnError)
		out := fs.String("out", "", "new private directory for real clipboard test evidence")
		yes := fs.Bool("yes", false, "explicit consent to replace and conditionally restore text-only system clipboard")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" || !*yes || fs.NArg() != 0 {
			return errors.New("clipboard-test requires --out NEW_DIRECTORY --yes. It temporarily replaces your TEXT-ONLY clipboard and restores it only if still owned.")
		}
		report, err := qualification.Clipboard(*out)
		if report != nil {
			_ = json.NewEncoder(os.Stdout).Encode(report)
		}
		return err
	}
	if args[0] == "self-test" {
		fs := flag.NewFlagSet("self-test", flag.ContinueOnError)
		out := fs.String("out", "", "new absolute directory for isolated native fixtures and report")
		pwsh := fs.String("pwsh", "", "full path of the installed pwsh.exe")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *out == "" || fs.NArg() != 0 {
			return errors.New("self-test requires --out with a NEW absolute directory; it never uses your normal application data.")
		}
		report, err := qualification.Run(*out, *pwsh)
		if report != nil {
			_ = json.NewEncoder(os.Stdout).Encode(report)
		}
		return err
	}
	if len(args) != 1 || !core.AllowedAction(args[0], false) {
		return errors.New("Unknown operation. There is deliberately no run, eval, shell, or raw command API.")
	}
	r, err := call(core.Request{Version: 1, Action: args[0], Nonce: core.ID(), SentAt: time.Now().UnixMilli()})
	if err != nil {
		return err
	}
	if err = json.NewEncoder(os.Stdout).Encode(r); err != nil {
		return err
	}
	if !r.OK {
		return errors.New(r.Message)
	}
	return nil
}
