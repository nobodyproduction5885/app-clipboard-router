//go:build windows

package ui

import (
	"errors"
	"fmt"
	"clipboard.local/router/internal/app"
	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/win"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"unsafe"
)

type Desktop struct {
	reviewing     bool
	w             *window
	s             *app.Service
	selected      string
	lastSelected  string
	list          []core.Job
	revision      int64
	search        string
	filter        int
	settingsOpen  bool
	capturing     bool
	quitting      bool
	tray          notifyIcon
	nextSelection atomic.Value
}

const (
	idTitle        = 10
	idSubtitle     = 11
	idNew          = 12
	idSettings     = 13
	idSearch       = 14
	idFilter       = 15
	idList         = 16
	idCount        = 17
	idSource       = 18
	idURL          = 19
	idFolderLabel  = 20
	idFolder       = 21
	idBrowse       = 22
	idCommandLabel = 23
	idCommand      = 24
	idRun          = 25
	idStop         = 26
	idCopy         = 27
	idSent         = 28
	idOutputLabel  = 29
	idOutput       = 30
	idAttach       = 31
	idDuplicate    = 32
	idDelete       = 33
	idPin          = 34
	idExport       = 35
	idPause        = 36
	idFooter       = 37
	idJobLabel     = 38
	idQuick        = 100
)

func Run(s *app.Service) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Windows scales this system-DPI-aware interface across monitors. Per-monitor
	// raster sharpness is a native acceptance item, not an asserted test result.
	win.User.NewProc("SetProcessDPIAware").Call()
	ole := win.SystemDLL("ole32.dll")
	ole.NewProc("CoInitializeEx").Call(0, 2)
	defer ole.NewProc("CoUninitialize").Call()
	if err := initialize(); err != nil {
		return err
	}
	w, err := newWindow("Nobodyworld Clipboard Router", 1180, 830, 0)
	if err != nil {
		return err
	}
	d := &Desktop{w: w, s: s, revision: -1, filter: -1}
	s.Owner.Store(w.hwnd)
	s.Notify = func() { post(w.hwnd, wmApp+1, 0, 0) }
	s.Open = func(id string) { d.nextSelection.Store(id); post(w.hwnd, wmApp+2, 0, 0) }
	d.construct()
	w.layout = d.layout
	w.close = func() { win.User.NewProc("ShowWindow").Call(w.hwnd, 0) }
	w.extra = d.message
	w.show()
	d.refresh(true)
	d.addTray()
	defer d.removeTray()
	stopHotkeys := hotkeys(s, w.hwnd)
	defer stopHotkeys()
	if err = s.Start(); err != nil {
		win.User.NewProc("DestroyWindow").Call(w.hwnd)
		return err
	}
	win.User.NewProc("SetTimer").Call(w.hwnd, 1, 700, 0)
	var msg message
	for {
		r, _, e := win.User.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) == -1 {
			return fmt.Errorf("Window message loop: %v", e)
		}
		if r == 0 {
			break
		}
		active, _, _ := win.User.NewProc("GetActiveWindow").Call()
		handled, _, _ := win.User.NewProc("IsDialogMessageW").Call(active, uintptr(unsafe.Pointer(&msg)))
		if handled == 0 {
			win.User.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
			win.User.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
	s.Owner.Store(0)
	return nil
}
func (d *Desktop) construct() {
	w := d.w
	w.label(idTitle, "Clipboard Router")
	send(w.controls[idTitle], 0x30, w.titleFont, 1)
	w.label(idSubtitle, "A command, its conversation, and the right result. Local to this PC.")
	w.button(idNew, "New from clipboard", d.newCapture)
	w.button(idSettings, "Settings / Edge setup", d.settings)
	for i := 0; i < 5; i++ {
		n := i
		w.button(idQuick+i, fmt.Sprintf("Buffer %d\nEmpty", i+1), func() {
			slots := core.Slots(d.s.Engine.Snapshot())
			if n < len(slots) {
				d.selected = slots[n].ID
				send(w.controls[idFilter], 0x014e, 2, 0)
				d.refresh(true)
			}
		})
	}
	w.label(idJobLabel, "JOBS")
	w.edit(idSearch, "", false, false)
	send(w.controls[idSearch], 0x1501, 1, win.P(win.W("Search commands or conversations")))
	w.combo(idFilter, []string{"Active jobs", "Confirmed history", "All jobs"}, 0)
	w.add(idList, "LISTBOX", "", wsBorder|wsTabStop|0x0001|0x0100|0x00200000)
	w.click[idList] = func(code uint16) {
		if code == 1 {
			index := int32(send(w.controls[idList], 0x0188, 0, 0))
			if index >= 0 && int(index) < len(d.list) {
				d.selected = d.list[index].ID
				d.refresh(true)
			}
		}
	}
	w.click[idFilter] = func(code uint16) {
		if code == 1 {
			d.refresh(true)
		}
	}
	w.label(idCount, "")
	w.label(idSource, "Choose a command or capture from Edge")
	send(w.controls[idSource], 0x30, w.bodyFont, 1)
	w.label(idURL, "Source binding appears here. The app never guesses a folder from a URL.")
	w.label(idFolderLabel, "Working folder — saved for this conversation")
	w.edit(idFolder, "", false, false)
	w.button(idBrowse, "Browse…", func() {
		if path := folderDialog(w.hwnd); path != "" {
			w.set(idFolder, path)
		}
	})
	w.label(idCommandLabel, "EXACT CAPTURED COMMAND · review before running")
	w.edit(idCommand, "", true, true)
	mono := newFont(14, 400, "Consolas")
	w.monoFont = mono
	send(w.controls[idCommand], 0x30, mono, 1)
	w.button(idRun, "Review & run…", d.run)
	w.button(idStop, "STOP run", func() { d.action(d.s.Stop(d.selected)) })
	w.button(idCopy, "Copy output", func() { d.action(d.s.CopyManual(d.selected)) })
	w.button(idSent, "Mark sent…", d.markSent)
	w.label(idOutputLabel, "OUTPUT · not ready")
	w.edit(idOutput, "No result yet. Capture a command with the Edge extension to bind its source automatically.", true, true)
	send(w.controls[idOutput], 0x30, mono, 1)
	w.button(idAttach, "Attach output…", d.attach)
	w.button(idDuplicate, "New run", func() {
		j, err := d.s.Engine.Duplicate(d.selected)
		if err == nil {
			d.selected = j.ID
		}
		d.action(err)
	})
	w.button(idDelete, "Delete…", d.delete)
	w.button(idPin, "Pin", func() {
		j, err := d.s.Engine.Job(d.selected)
		if err == nil {
			err = d.s.Engine.Pin(j.ID, !j.Pinned)
		}
		d.action(err)
	})
	w.button(idExport, "Export…", d.export)
	w.button(idPause, "Pause capture", func() { cfg := d.s.Engine.Snapshot().Settings; d.action(d.s.Engine.SetPaused(!cfg.Paused)) })
	w.label(idFooter, "Private local state · no cloud service · no automatic command execution")
}
func (d *Desktop) layout(width, height int) {
	w := d.w
	margin := 20
	right := 344
	body := 166
	rw := width - right - margin
	bottom := height - 56
	w.at(idTitle, margin, 16, 500, 34)
	w.at(idSubtitle, margin, 54, max(width-390, 200), 23)
	w.at(idNew, width-355, 23, 155, 34)
	w.at(idSettings, width-190, 23, 170, 34)
	slots := d.s.Engine.Snapshot().Settings.Slots
	qw := (width - margin*2 - (slots-1)*10) / slots
	for i := 0; i < 5; i++ {
		if i < slots {
			win.User.NewProc("ShowWindow").Call(w.controls[idQuick+i], 5)
			w.at(idQuick+i, margin+i*(qw+10), 91, qw, 58)
		} else {
			win.User.NewProc("ShowWindow").Call(w.controls[idQuick+i], 0)
		}
	}
	w.at(idJobLabel, margin, body, 290, 21)
	w.at(idSearch, margin, body+29, 300, 29)
	w.at(idFilter, margin, body+69, 300, 140)
	w.at(idList, margin, body+111, 300, max(bottom-body-170, 130))
	w.at(idCount, margin, bottom-45, 300, 23)
	w.at(idPause, margin, bottom-16, 150, 29)
	w.at(idSource, right, body, rw, 27)
	w.at(idURL, right, body+31, rw, 26)
	w.at(idFolderLabel, right, body+65, rw, 22)
	w.at(idFolder, right, body+91, rw-108, 29)
	w.at(idBrowse, width-margin-100, body+91, 100, 29)
	w.at(idCommandLabel, right, body+132, rw, 22)
	commandH := max(94, min(142, (height-540)/2))
	w.at(idCommand, right, body+159, rw, commandH)
	rowY := body + 169 + commandH
	bw := (rw - 24) / 4
	for i, id := range []int{idRun, idStop, idCopy, idSent} {
		w.at(id, right+i*(bw+8), rowY, bw, 34)
	}
	w.at(idOutputLabel, right, rowY+46, rw, 22)
	outputY := rowY + 74
	w.at(idOutput, right, outputY, rw, max(92, bottom-outputY-58))
	small := (rw - 32) / 5
	for i, id := range []int{idAttach, idDuplicate, idPin, idExport, idDelete} {
		w.at(id, right+i*(small+8), bottom-44, small, 30)
	}
	w.at(idFooter, right, bottom-4, rw, 42)
}
func (d *Desktop) message(msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case wmApp + 1:
		d.refresh(true)
		return 0, true
	case wmApp + 2:
		if v := d.nextSelection.Load(); v != nil && v.(string) != "" {
			d.selected = v.(string)
			d.nextSelection.Store("")
			send(d.w.controls[idFilter], 0x014e, 2, 0)
			d.refresh(true)
		}
		showMain(d.w.hwnd)
		d.refresh(true)
		return 0, true
	case wmTimer:
		d.refresh(false)
		return 0, true
	case wmApp + 10:
		if uint32(l) == 0x0202 {
			showMain(d.w.hwnd)
		} else if uint32(l) == 0x0205 {
			d.trayMenu()
		}
		return 0, true
	case 0x0024: // WM_GETMINMAXINFO: keep the working surface readable.
		type minmax struct {
			Reserved    point
			MaxSize     point
			MaxPosition point
			MinTrack    point
			MaxTrack    point
		}
		p := (*minmax)(unsafe.Pointer(l))
		p.MinTrack = point{1020, 740}
		return 0, true
	case 0x0011:
		return 1, true
	case 0x0016:
		if w != 0 {
			d.s.StopAll()
			win.User.NewProc("PostQuitMessage").Call(0)
		}
		return 0, true
	case wmDestroy:
		win.User.NewProc("PostQuitMessage").Call(0)
		return 0, false
	}
	return 0, false
}
func (d *Desktop) refresh(force bool) {
	w := d.w
	s := d.s.Engine.Snapshot()
	q := strings.ToLower(strings.TrimSpace(w.get(idSearch)))
	filter := int(send(w.controls[idFilter], 0x0147, 0, 0))
	if !force && s.Revision == d.revision && q == d.search && filter == d.filter {
		return
	}
	d.revision = s.Revision
	d.search = q
	d.filter = filter
	jobs := append([]core.Job{}, s.Jobs...)
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Order > jobs[j].Order })
	d.list = []core.Job{}
	top := send(w.controls[idList], 0x018e, 0, 0)
	send(w.controls[idList], 0x000b, 0, 0)
	send(w.controls[idList], 0x0184, 0, 0)
	selection := -1
	for _, j := range jobs {
		if filter == 0 && j.Delivery == core.Confirmed {
			continue
		}
		if filter == 1 && j.Delivery != core.Confirmed {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(j.Source.Title+" "+j.Source.DisplayURL+" "+j.Command+" "+string(j.Execution)), q) {
			continue
		}
		label := j.Source.Title + "  ·  " + string(j.Execution)
		if j.Delivery == core.Confirmed {
			label = j.Source.Title + "  ·  SENT"
		}
		if j.Pinned {
			label = "★ " + label
		}
		if j.ID == d.selected {
			selection = len(d.list)
		}
		d.list = append(d.list, j)
		send(w.controls[idList], 0x0180, 0, win.P(win.W(truncate(label, 50))))
	}
	if selection < 0 && len(d.list) > 0 {
		selection = 0
		d.selected = d.list[0].ID
	}
	if len(d.list) == 0 {
		d.selected = ""
	}
	if selection >= 0 {
		send(w.controls[idList], 0x0186, uintptr(selection), 0)
	}
	send(w.controls[idList], 0x0197, top, 0)
	send(w.controls[idList], 0x000b, 1, 0)
	win.User.NewProc("InvalidateRect").Call(w.controls[idList], 0, 1)
	for i := 0; i < 5; i++ {
		w.set(idQuick+i, fmt.Sprintf("Buffer %d\nEmpty", i+1))
	}
	for i, j := range core.Slots(s) {
		w.set(idQuick+i, fmt.Sprintf("%d  %s\n%s", i+1, truncate(j.Source.Title, 34), core.Status(j)))
	}
	w.set(idCount, fmt.Sprintf("%d shown · %d retained · %d quick slots", len(d.list), len(s.Jobs), s.Settings.Slots))
	pause := "Pause capture"
	if s.Settings.Paused {
		pause = "Resume capture"
	}
	w.set(idPause, pause)
	for _, id := range []int{idRun, idStop, idCopy, idSent, idAttach, idDuplicate, idDelete, idPin, idExport} {
		w.enable(id, d.selected != "")
	}
	if d.selected != "" {
		j, err := d.s.Engine.Job(d.selected)
		if err == nil {
			w.set(idSource, j.Source.Title+"  ·  "+j.ID[:8])
			w.set(idURL, j.Source.DisplayURL)
			w.set(idCommand, j.Command)
			if d.lastSelected != j.ID {
				dir := j.Run.Directory
				if dir == "" {
					dir = s.Settings.Directories[j.Source.Key]
				}
				w.set(idFolder, dir)
				d.lastSelected = j.ID
			}
			w.set(idOutputLabel, "OUTPUT · "+core.Status(j))
			if j.Execution == core.Captured {
				w.set(idOutput, "Review the exact command and choose its working folder. Copying a command never executes it.")
			} else {
				w.set(idOutput, core.ResultText(j, false))
			}
			w.enable(idRun, j.Execution == core.Captured && !s.Settings.Paused && d.s.StopReady.Load())
			w.enable(idStop, j.Execution == core.Running)
			w.enable(idCopy, j.Output.Available && j.Execution != core.Running)
			w.enable(idAttach, j.Execution == core.Captured)
			w.enable(idDuplicate, j.Execution != core.Running)
			w.enable(idDelete, j.Execution != core.Running && j.Delivery != core.CopyPending)
			w.enable(idExport, j.Output.Available)
			w.enable(idSent, j.Delivery == core.Copied || j.Delivery == core.Confirmed)
			pin := "Pin"
			if j.Pinned {
				pin = "Unpin"
			}
			w.set(idPin, pin)
		}
	} else {
		w.set(idSource, "No matching jobs")
		w.set(idURL, "Use the Edge extension to capture a saved conversation, or choose New from clipboard.")
		w.set(idCommand, "")
		w.set(idOutput, "Pending and unconfirmed results are never silently discarded.")
		w.set(idOutputLabel, "OUTPUT · not ready")
		d.lastSelected = ""
	}
	footer := "STOP: " + s.Settings.StopHotkey + " · close window to keep working in the tray"
	if !d.s.StopReady.Load() {
		footer = "STOP shortcut unavailable: runs disabled. Check Settings for conflicts and restart."
	}
	if e := d.s.LastError(); e != "" {
		footer = truncate(e, 155)
	}
	w.set(idFooter, footer)
}
func (d *Desktop) action(err error) {
	if err != nil {
		alert(d.w.hwnd, "Clipboard Router", err.Error())
	}
	d.refresh(true)
	d.w.resize()
}
func (d *Desktop) run() {
	j, err := d.s.Engine.Job(d.selected)
	if err != nil {
		d.action(err)
		return
	}
	if !d.s.StopReady.Load() {
		d.action(errors.New("The independent STOP shortcut is unavailable. Resolve its conflict and restart before running commands."))
		return
	}
	dir, err := win.CanonicalDirectory(strings.TrimSpace(d.w.get(idFolder)))
	if err != nil {
		d.action(err)
		return
	}
	cfg := d.s.Engine.Snapshot().Settings
	program, digest, err := win.ResolvePowerShell(cfg.PowerShell)
	if err != nil {
		d.action(err)
		return
	}
	d.reviewRun(j, dir, program, digest, cfg.TimeoutSeconds)
}
func (d *Desktop) markSent() {
	j, err := d.s.Engine.Job(d.selected)
	if err != nil {
		d.action(err)
		return
	}
	if len(j.Copies) == 0 {
		d.action(errors.New("Copy the output first."))
		return
	}
	c := j.Copies[len(j.Copies)-1]
	if confirm(d.w.hwnd, "Confirm your delivery", "Have you pasted AND sent this job's output to the intended conversation?\n\n"+j.Source.Title+"\n"+j.Source.DisplayURL+"\n\nThis records your confirmation only. The app cannot infer a server receipt from a clipboard change or paste.") {
		d.action(d.s.Engine.Confirm(j.ID, c.ID, c.Target))
	}
}
func (d *Desktop) attach() {
	if !confirm(d.w.hwnd, "Attach manually captured output", "Associate the CURRENT clipboard text with this selected command?\n\nThe app did not run it and will label execution EXTERNAL_UNVERIFIED. Do not attach output from another project.") {
		return
	}
	text, _, err := win.ReadClipboard(d.w.hwnd, core.MaxStreamBytes)
	if err == nil {
		err = d.s.Engine.AttachOutput(d.selected, text)
	}
	d.action(err)
}
func (d *Desktop) delete() {
	if confirm(d.w.hwnd, "Delete this job?", "Permanently remove this selected command, output and receipts from the active database?\n\nUnconfirmed output may be lost. This is logical deletion, not a guarantee of forensic erasure from Windows backups or storage.") {
		d.action(d.s.Engine.Delete(d.selected))
	}
}
func (d *Desktop) export() {
	if !confirm(d.w.hwnd, "Export private result", "This writes the selected command and output as PLAINTEXT outside the encrypted store. Review it for secrets before sharing. Continue?") {
		return
	}
	path := fileDialog(d.w.hwnd, "Export command and output to a NEW file", true)
	if path != "" {
		d.action(d.s.Export(d.selected, path))
	}
}
func (d *Desktop) quit() {
	s := d.s.Engine.Snapshot()
	active := 0
	for _, j := range s.Jobs {
		if j.Execution == core.Running {
			active++
		}
	}
	if active > 0 && !confirm(d.w.hwnd, "Stop runs and quit?", fmt.Sprintf("%d commands are running. Quitting stops only this app's owned process trees; changes already made by commands are not rolled back.\n\nStop them and quit?", active)) {
		return
	}
	d.quitting = true
	d.s.StopAll()
	win.User.NewProc("DestroyWindow").Call(d.w.hwnd)
}

type notifyIcon struct {
	Size        uint32
	Window      uintptr
	ID          uint32
	Flags       uint32
	Callback    uint32
	Icon        uintptr
	Tip         [128]uint16
	State       uint32
	StateMask   uint32
	Info        [256]uint16
	Timeout     uint32
	InfoTitle   [64]uint16
	InfoFlags   uint32
	GUID        [16]byte
	BalloonIcon uintptr
}

func (d *Desktop) addTray() {
	icon, _, _ := win.User.NewProc("LoadIconW").Call(0, 32512)
	d.tray = notifyIcon{Size: uint32(unsafe.Sizeof(notifyIcon{})), Window: d.w.hwnd, ID: 1, Flags: 7, Callback: wmApp + 10, Icon: icon}
	tip := []rune("Nobodyworld Clipboard Router — double-click to open")
	for i, r := range tip {
		d.tray.Tip[i] = uint16(r)
	}
	r, _, e := win.Shell.NewProc("Shell_NotifyIconW").Call(0, uintptr(unsafe.Pointer(&d.tray)))
	if r == 0 {
		d.s.Problem(win.WinError("Add tray icon", r, e))
	}
}
func (d *Desktop) removeTray() {
	win.Shell.NewProc("Shell_NotifyIconW").Call(2, uintptr(unsafe.Pointer(&d.tray)))
}
func (d *Desktop) trayMenu() {
	menu, _, _ := win.User.NewProc("CreatePopupMenu").Call()
	defer win.User.NewProc("DestroyMenu").Call(menu)
	for i, text := range []string{"Open Clipboard Router", "STOP all owned runs", "Pause / resume capture", "Quit"} {
		win.User.NewProc("AppendMenuW").Call(menu, 0, uintptr(i+1), win.P(win.W(text)))
	}
	var p point
	win.User.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	win.User.NewProc("SetForegroundWindow").Call(d.w.hwnd)
	choice, _, _ := win.User.NewProc("TrackPopupMenu").Call(menu, 0x0100|0x0002, uintptr(p.X), uintptr(p.Y), 0, d.w.hwnd, 0)
	switch choice {
	case 1:
		showMain(d.w.hwnd)
	case 2:
		d.s.StopAll()
	case 3:
		d.action(d.s.Engine.SetPaused(!d.s.Engine.Snapshot().Settings.Paused))
	case 4:
		d.quit()
	}
	post(d.w.hwnd, 0, 0, 0)
}
func (d *Desktop) openExtensionFolder() {
	d.action(openLocal(d.w.hwnd, filepath.Join(d.s.ExeDir, "edge-extension")))
}
