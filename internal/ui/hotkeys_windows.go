//go:build windows

package ui

import (
	"fmt"
	"clipboard.local/router/internal/app"
	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/win"
	"runtime"
	"sync"
	"time"
	"unsafe"
)

// The STOP shortcut has its own OS thread/message loop and does not wait for the
// GUI, clipboard broker, SQLite writer or stdout readers to process a message.
func hotkeys(s *app.Service, hwnd uintptr) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	cfg := s.Engine.Snapshot().Settings
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		registered := []uintptr{}
		for _, item := range []struct {
			id  uintptr
			key string
		}{{1, cfg.ShowHotkey}, {2, cfg.StopHotkey}} {
			m, k, err := core.ParseHotkey(item.key)
			if err != nil {
				s.Problem(err)
				continue
			}
			r, _, e := win.User.NewProc("RegisterHotKey").Call(0, item.id, uintptr(m|0x4000), uintptr(k))
			if r == 0 {
				s.Problem(fmt.Errorf("Shortcut %s could not be registered (collision or Windows refusal): %v. Change Settings and restart; runs require the STOP shortcut.", item.key, e))
				continue
			}
			registered = append(registered, item.id)
			if item.id == 2 {
				s.StopReady.Store(true)
				post(hwnd, wmApp+1, 0, 0)
			}
		}
		defer func() {
			s.StopReady.Store(false)
			for _, id := range registered {
				win.User.NewProc("UnregisterHotKey").Call(0, id)
			}
		}()
		var m message
		for {
			select {
			case <-stop:
				return
			default:
			}
			for {
				r, _, _ := win.User.NewProc("PeekMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1)
				if r == 0 {
					break
				}
				if m.Message == 0x0312 {
					if m.WParam == 2 {
						s.StopAll()
					} else if m.WParam == 1 {
						post(hwnd, wmApp+2, 0, 0)
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return func() { once.Do(func() { close(stop) }); <-done }
}
