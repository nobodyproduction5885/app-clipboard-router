//go:build windows

package ui

import (
	"fmt"
	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/win"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"
)

func (d *Desktop) newCapture() {
	if d.capturing {
		return
	}
	d.capturing = true
	v, err := newWindow("Manual command capture", 840, 630, d.w.hwnd)
	if err != nil {
		d.capturing = false
		d.action(err)
		return
	}
	close := func() { d.capturing = false; win.User.NewProc("DestroyWindow").Call(v.hwnd) }
	v.close = close
	v.click[2] = func(uint16) { close() }
	v.label(1, "Manual capture — Edge capture is recommended for automatic URL binding.")
	v.label(3, "Conversation URL (saved conversation; not the new-chat page)")
	v.edit(4, "", false, false)
	v.label(5, "Short project/conversation label")
	v.edit(6, "Manual capture", false, false)
	v.label(7, "PowerShell command — editable here; immutable once captured")
	text, _, readErr := win.ReadClipboard(d.w.hwnd, core.MaxCommandBytes)
	if readErr != nil {
		text = ""
	}
	v.edit(8, text, true, false)
	v.label(9, "Manual captures use a separate manual profile. They do not pretend to know which Edge tab supplied the clipboard.")
	v.button(10, "Capture (do not execute)", func() {
		command := v.get(8)
		context := core.Context{Profile: "manual", Session: "manual", Tab: 0, URL: strings.TrimSpace(v.get(4)), Title: v.get(6)}
		j, err := d.s.Engine.Capture(context, command, core.ID())
		if err != nil {
			alert(v.hwnd, "Capture refused", err.Error())
			return
		}
		d.selected = j.ID
		send(d.w.controls[idFilter], 0x014e, 0, 0)
		close()
		d.refresh(true)
	})
	v.button(11, "Cancel", close)
	v.layout = func(w, h int) {
		v.at(1, 20, 18, w-40, 25)
		v.at(3, 20, 54, w-40, 22)
		v.at(4, 20, 80, w-40, 30)
		v.at(5, 20, 124, w-40, 22)
		v.at(6, 20, 150, w-40, 30)
		v.at(7, 20, 194, w-40, 22)
		v.at(8, 20, 220, w-40, max(h-336, 80))
		v.at(9, 20, h-101, w-40, 38)
		v.at(10, w-320, h-52, 190, 32)
		v.at(11, w-120, h-52, 100, 32)
	}
	v.show()
}
func (d *Desktop) settings() {
	if d.settingsOpen {
		return
	}
	d.settingsOpen = true
	v, err := newWindow("Clipboard Router — Settings and Edge setup", 860, 770, d.w.hwnd)
	if err != nil {
		d.settingsOpen = false
		d.action(err)
		return
	}
	v.scrolling(845)
	v.extra = func(msg uint32, w, l uintptr) (uintptr, bool) {
		if msg == 0x0024 {
			type mm struct{ Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack point }
			(*mm)(unsafe.Pointer(l)).MinTrack = point{760, 450}
			return 0, true
		}
		return 0, false
	}
	cfg := d.s.Engine.Snapshot().Settings
	close := func() { d.settingsOpen = false; win.User.NewProc("DestroyWindow").Call(v.hwnd) }
	v.close = close
	v.click[2] = func(uint16) { close() }
	v.label(1, "Edge connection")
	send(v.controls[1], 0x30, v.bodyFont, 1)
	v.label(3, "In edge://extensions, enable Developer mode and Load unpacked the edge-extension folder. Paste its ID below.")
	v.button(4, "Open extension folder", func() {
		if err := openLocal(v.hwnd, filepath.Join(d.s.ExeDir, "edge-extension")); err != nil {
			alert(v.hwnd, "Open folder", err.Error())
		}
	})
	v.edit(5, cfg.ExtensionID, false, false)
	v.button(6, "Register Edge host", func() {
		id := strings.TrimSpace(v.get(5))
		if !confirm(v.hwnd, "Register this extension?", "Register ONLY this application's dedicated current-user Edge native host?\n\nExtension ID: "+id+"\n\nNo existing Capture/right-click host, browser profile, machine policy or startup setting is changed.") {
			return
		}
		if err := d.s.Register(id); err != nil {
			alert(v.hwnd, "Registration failed", err.Error())
		} else {
			alert(v.hwnd, "Registered", "Native host registered and read back. Open the extension popup from a saved conversation to check the connection.")
		}
	})
	v.button(7, "Unregister…", func() {
		if !confirm(v.hwnd, "Remove Edge connection?", "Remove only com.nobodyworld.clipboard_router from this user's Edge native-host registry? Existing jobs remain intact.") {
			return
		}
		if err := d.s.Unregister(); err != nil {
			alert(v.hwnd, "Unregister", err.Error())
		} else {
			v.set(5, "")
			alert(v.hwnd, "Disconnected", "Dedicated registration removed. The extension can also be removed from Edge manually.")
		}
	})
	v.label(8, "PowerShell 7 executable — leave empty to discover a readable installed pwsh.exe")
	v.edit(9, cfg.PowerShell, false, false)
	v.button(10, "Browse…", func() {
		if path := fileDialog(v.hwnd, "Select installed pwsh.exe", false); path != "" {
			v.set(9, path)
		}
	})
	v.label(11, "Exact allowed HTTPS origins — one per line; no paths or wildcards")
	v.edit(12, strings.Join(cfg.AllowedOrigins, "\r\n"), true, false)
	v.label(13, "Visible slots")
	v.combo(14, []string{"3", "4", "5"}, cfg.Slots-3)
	v.label(15, "Confirmed history")
	v.edit(16, strconv.Itoa(cfg.KeepDelivered), false, false)
	v.label(17, "Retention days")
	v.edit(18, strconv.Itoa(cfg.KeepDays), false, false)
	v.label(19, "Timeout seconds")
	v.edit(20, strconv.Itoa(cfg.TimeoutSeconds), false, false)
	v.label(21, "Parallel runs")
	v.edit(22, strconv.Itoa(cfg.MaxParallel), false, false)
	v.label(23, "Show window shortcut (changes take effect after restart)")
	v.edit(24, cfg.ShowHotkey, false, false)
	v.label(25, "Independent STOP shortcut (Ctrl+Alt required; avoid collisions)")
	v.edit(26, cfg.StopHotkey, false, false)
	v.check(27, "Include original command in copied result (otherwise output and run summary only)", cfg.IncludeCommand)
	v.check(28, "Allow auto-load on return, ONLY while the clipboard is still router-owned", cfg.AutoClipboard)
	v.label(29, "Auto-load also needs an explicit opt-in in the Edge popup. It never pastes or submits. Unrelated clipboard changes stop automatic replacement.")
	v.label(30, "History applies only to user-confirmed deliveries. Pending / uncertain / pinned jobs are retained. Capacity is bounded at 64 jobs; full queues refuse new captures instead of silently deleting them.")
	v.label(31, "Private store: "+d.s.Root)
	v.button(32, "Open private data folder", func() {
		if err := openLocal(v.hwnd, d.s.Root); err != nil {
			alert(v.hwnd, "Open folder", err.Error())
		}
	})
	v.button(33, "Forget folder bindings…", func() {
		if confirm(v.hwnd, "Forget saved folders?", "Clear saved working-folder choices? Commands, results and receipts are kept.") {
			fresh := d.s.Engine.Snapshot().Settings
			fresh.Directories = map[string]string{}
			if err := d.s.Engine.SaveSettings(fresh); err != nil {
				alert(v.hwnd, "Settings", err.Error())
			}
		}
	})
	v.button(34, "Save settings", func() {
		fresh := d.s.Engine.Snapshot().Settings
		fresh.PowerShell = strings.TrimSpace(v.get(9))
		fresh.AllowedOrigins = []string{}
		for _, line := range strings.Split(strings.ReplaceAll(v.get(12), "\r", ""), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				fresh.AllowedOrigins = append(fresh.AllowedOrigins, line)
			}
		}
		fields := []struct {
			id   int
			dst  *int
			name string
		}{{16, &fresh.KeepDelivered, "confirmed history"}, {18, &fresh.KeepDays, "retention days"}, {20, &fresh.TimeoutSeconds, "timeout seconds"}, {22, &fresh.MaxParallel, "parallel runs"}}
		for _, f := range fields {
			n, err := strconv.Atoi(strings.TrimSpace(v.get(f.id)))
			if err != nil {
				alert(v.hwnd, "Settings", fmt.Sprintf("Enter a whole number for %s.", f.name))
				return
			}
			*f.dst = n
		}
		fresh.Slots = int(send(v.controls[14], 0x0147, 0, 0)) + 3
		fresh.ShowHotkey = strings.TrimSpace(v.get(24))
		fresh.StopHotkey = strings.TrimSpace(v.get(26))
		fresh.IncludeCommand = v.checked(27)
		fresh.AutoClipboard = v.checked(28)
		if err := core.ValidateSettings(fresh); err != nil {
			alert(v.hwnd, "Settings refused", err.Error())
			return
		}
		if fresh.PowerShell != "" {
			if _, _, err := win.ResolvePowerShell(fresh.PowerShell); err != nil {
				alert(v.hwnd, "PowerShell path", err.Error())
				return
			}
		}
		if err := d.s.Engine.SaveSettings(fresh); err != nil {
			alert(v.hwnd, "Settings save failed", err.Error())
			return
		}
		close()
		d.refresh(true)
		d.w.resize()
	})
	v.button(35, "Close", close)
	v.layout = func(w, h int) {
		v.at(1, 20, 16, w-40, 25)
		v.at(3, 20, 50, w-40, 38)
		v.at(4, 20, 96, 190, 30)
		v.at(5, 222, 96, w-550, 30)
		v.at(6, w-316, 96, 172, 30)
		v.at(7, w-136, 96, 116, 30)
		v.at(8, 20, 145, w-40, 22)
		v.at(9, 20, 173, w-155, 29)
		v.at(10, w-125, 173, 105, 29)
		v.at(11, 20, 222, w-40, 22)
		v.at(12, 20, 249, w-40, 81)
		col := (w - 40 - 40) / 5
		for i, pair := range [][2]int{{13, 14}, {15, 16}, {17, 18}, {19, 20}, {21, 22}} {
			x := 20 + i*(col+10)
			v.at(pair[0], x, 348, col, 23)
			hh := 29
			if pair[1] == 14 {
				hh = 120
			}
			v.at(pair[1], x, 376, col, hh)
		}
		v.at(23, 20, 426, w/2-30, 23)
		v.at(24, 20, 454, w/2-30, 29)
		v.at(25, w/2+5, 426, w/2-25, 23)
		v.at(26, w/2+5, 454, w/2-25, 29)
		v.at(27, 20, 506, w-40, 28)
		v.at(28, 20, 542, w-40, 28)
		v.at(29, 20, 579, w-40, 42)
		v.at(30, 20, 633, w-40, 48)
		v.at(31, 20, 695, w-40, 32)
		v.at(32, 20, 739, 192, 30)
		v.at(33, 222, 739, 196, 30)
		v.at(34, w-261, max(h-58, 789), 135, 32)
		v.at(35, w-116, max(h-58, 789), 96, 32)
	}
	v.show()
}

// Approval displays an immutable command snapshot in its own scrollable control.
// Incoming captures or selection changes cannot change what this dialog approves.
func (d *Desktop) reviewRun(j core.Job, dir, program, digest string, seconds int) {
	if d.reviewing {
		return
	}
	v, err := newWindow("Approve one run — "+j.ID[:8], 950, 740, d.w.hwnd)
	if err != nil {
		d.action(err)
		return
	}
	d.reviewing = true
	win.User.NewProc("EnableWindow").Call(d.w.hwnd, 0)
	close := func() {
		d.reviewing = false
		win.User.NewProc("DestroyWindow").Call(v.hwnd)
		win.User.NewProc("EnableWindow").Call(d.w.hwnd, 1)
		showMain(d.w.hwnd)
	}
	v.close = close
	v.click[2] = func(uint16) { close() }
	v.label(1, "Review the exact command, executable and working directory. Nothing runs until you choose Run once.")
	details := fmt.Sprintf("Conversation: %s\r\nURL: %s\r\nWorking folder: %s\r\nPowerShell: %s\r\nExecutable SHA-256: %s\r\nCommand SHA-256: %s\r\nTimeout: %d seconds", j.Source.Title, j.Source.DisplayURL, dir, program, digest, j.CommandHash, seconds)
	v.edit(3, details, true, true)
	v.label(4, "EXACT COMMAND — immutable for this approval")
	v.edit(5, j.Command, true, true)
	v.monoFont = newFont(14, 400, "Consolas")
	send(v.controls[5], 0x30, v.monoFont, 1)
	v.label(6, "Not sandboxed: this command has your normal filesystem and network rights. No elevation or execution-policy bypass. Child processes are stopped when this run ends.")
	v.button(7, "Run once", func() {
		if err := d.s.RunExact(j.ID, j.CommandHash, dir, program, digest, seconds); err != nil {
			alert(v.hwnd, "Run refused", err.Error())
			return
		}
		close()
		d.refresh(true)
	})
	v.button(8, "Cancel", close)
	v.layout = func(w, h int) {
		v.at(1, 20, 16, w-40, 36)
		v.at(3, 20, 61, w-40, 160)
		v.at(4, 20, 236, w-40, 22)
		v.at(5, 20, 265, w-40, max(h-390, 75))
		v.at(6, 20, h-112, w-40, 48)
		v.at(7, w-263, h-48, 130, 32)
		v.at(8, w-122, h-48, 102, 32)
	}
	v.extra = func(msg uint32, w, l uintptr) (uintptr, bool) {
		if msg == 0x0024 {
			type mm struct{ Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack point }
			(*mm)(unsafe.Pointer(l)).MinTrack = point{760, 590}
			return 0, true
		}
		return 0, false
	}
	v.show()
}
