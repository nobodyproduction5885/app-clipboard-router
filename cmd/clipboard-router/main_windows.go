//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"clipboard.local/router/internal/app"
	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/ui"
	"clipboard.local/router/internal/win"
)

func main() {
	if err := run(); err != nil {
		if len(os.Args) == 2 && os.Args[1] == "--fixture-host" {
			fmt.Fprintln(os.Stderr, "isolated fixture host startup refused:", err)
			os.Exit(1)
		}
		win.User.NewProc("MessageBoxW").Call(0, win.P(win.W(err.Error())), win.P(win.W("Clipboard Router — could not start")), 0x10)
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) != 1 {
		if len(os.Args) == 2 && os.Args[1] == "--fixture-host" {
			return runFixtureHost()
		}
		return errors.New("Unexpected desktop arguments; only a verified isolated --fixture-host is supported.")
	}
	if _, active, err := win.FixtureOverride(); err != nil {
		return err
	} else if active {
		return errors.New("An isolated fixture context may not launch the ordinary interactive desktop.")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err = win.NoReparse(exe); err != nil {
		return err
	}
	root, err := win.DataRoot()
	if err != nil {
		return err
	}
	sid, err := win.UserSID()
	if err != nil {
		return err
	}
	mutex, existing, err := win.AcquireInstance("Nobodyworld.ClipboardRouter." + core.Hash(sid + root)[:24])
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(mutex)
	if existing {
		// Only the installation's console bridge may connect to the private pipe.
		cli := filepath.Join(filepath.Dir(exe), "nw-clipboard-router.exe")
		cmd := exec.Command(cli, "open")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("An instance is already running, but could not be opened: %s (%w)", b, err)
		}
		return nil
	}
	service, err := app.New(root, filepath.Dir(exe))
	if err != nil {
		return err
	}
	defer service.Close()
	return ui.Run(service)
}

// runFixtureHost is a separate noninteractive test-only service process.
// Its data root and pipe are disjoint from the ordinary user installation.
// No UI, hotkeys, Edge registration or command execution is performed.
func runFixtureHost() error {
	_, active, err := win.FixtureOverride()
	if err != nil {
		return err
	}
	if !active {
		return errors.New("--fixture-host requires an exact protected fixture identity.")
	}
	root, err := win.DataRoot()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err = win.NoReparse(exe); err != nil {
		return err
	}
	service, err := app.New(root, filepath.Dir(exe))
	if err != nil {
		return err
	}
	if err = service.Start(); err != nil {
		return err
	}
	// A known parent owns this child and intentionally terminates only it.
	// This does not qualify normal GUI/tray shutdown.
	for {
		time.Sleep(time.Second)
	}
}
