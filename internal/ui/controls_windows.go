//go:build windows

// Package ui implements the real Windows desktop. It is not an HTML mock or a
// second data owner; every control operates on the same durable core engine.
package ui

import (
	"fmt"
	"clipboard.local/router/internal/win"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	wmDestroy    = 0x0002
	wmSize       = 0x0005
	wmClose      = 0x0010
	wmNextDlgCtl = 0x0028
	wmCommand    = 0x0111
	wmTimer      = 0x0113
	wmApp        = 0x8000
	wsChild      = 0x40000000
	wsVisible    = 0x10000000
	wsTabStop    = 0x00010000
	wsBorder     = 0x00800000
)

type point struct{ X, Y int32 }
type rect struct{ Left, Top, Right, Bottom int32 }
type message struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          point
	Private        uint32
}
type windowClass struct {
	Size        uint32
	Style       uint32
	Proc        uintptr
	ClassExtra  int32
	WindowExtra int32
	Instance    uintptr
	Icon        uintptr
	Cursor      uintptr
	Background  uintptr
	MenuName    *uint16
	ClassName   *uint16
	SmallIcon   uintptr
}
type window struct {
	hwnd         uintptr
	controls     map[int]uintptr
	click        map[int]func(uint16)
	layout       func(int, int)
	close        func()
	extra        func(uint32, uintptr, uintptr) (uintptr, bool)
	font         uintptr
	titleFont    uintptr
	bodyFont     uintptr
	monoFont     uintptr
	scrollHeight int
	scrollOffset int
}

var windows = map[uintptr]*window{}
var className = win.W("Nobodyworld.ClipboardRouter.NativeUI.v1")
var proc = syscall.NewCallback(windowProc)

func windowProc(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	if v := windows[hwnd]; v != nil {
		if v.extra != nil {
			if r, ok := v.extra(msg, w, l); ok {
				return r
			}
		}
		switch msg {
		case wmNextDlgCtl:
			// Multiline EDIT handles Tab itself and asks its parent to
			// move focus. Our ordinary window has no DefDlgProc to handle
			// that request; IsDialogMessage alone leaves these edits stuck.
			v.nextControl(w, l)
			return 0
		case wmCommand:
			if fn := v.click[int(w&0xffff)]; fn != nil {
				fn(uint16(w >> 16))
				return 0
			}
		case wmSize:
			if v.layout != nil {
				v.updateScroll(int((l >> 16) & 0xffff))
				v.layout(int(l&0xffff), max(int((l>>16)&0xffff), v.scrollHeight))
			}
			return 0
		case 0x0115: // WM_VSCROLL
			if v.scrollHeight > 0 {
				v.scroll(uint32(w&0xffff), 0)
				return 0
			}
		case 0x020a: // WM_MOUSEWHEEL
			if v.scrollHeight > 0 {
				v.scroll(99, -int(int16(w>>16))/120*84)
				return 0
			}
		case wmClose:
			if v.close != nil {
				v.close()
			} else {
				win.User.NewProc("DestroyWindow").Call(hwnd)
			}
			return 0
		case wmDestroy:
			delete(windows, hwnd)
			for _, f := range []uintptr{v.font, v.titleFont, v.bodyFont, v.monoFont} {
				if f != 0 {
					win.GDI.NewProc("DeleteObject").Call(f)
				}
			}
			return 0
		}
	}
	r, _, _ := win.User.NewProc("DefWindowProcW").Call(hwnd, uintptr(msg), w, l)
	return r
}
func (v *window) nextControl(w, l uintptr) {
	target := w
	if l&0xffff == 0 {
		current, _, _ := win.User.NewProc("GetFocus").Call()
		target, _, _ = win.User.NewProc("GetNextDlgTabItem").Call(v.hwnd, current, w)
	}
	// Never let a focus request address another window's controls.
	for _, control := range v.controls {
		if target != 0 && control == target {
			win.User.NewProc("SetFocus").Call(target)
			if send(target, 0x0087, 0, 0)&0x0008 != 0 { // WM_GETDLGCODE / DLGC_HASSETSEL
				send(target, 0x00b1, 0, ^uintptr(0)) // EM_SETSEL, as dialog traversal does.
			}
			return
		}
	}
}
func initialize() error {
	instance, _, _ := win.Kernel.NewProc("GetModuleHandleW").Call(0)
	cursor, _, _ := win.User.NewProc("LoadCursorW").Call(0, 32512)
	icon, _, _ := win.User.NewProc("LoadIconW").Call(0, 32512)
	c := windowClass{Size: uint32(unsafe.Sizeof(windowClass{})), Style: 3, Proc: proc, Instance: instance, Icon: icon, SmallIcon: icon, Cursor: cursor, Background: 6, ClassName: className}
	r, _, e := win.User.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&c)))
	return win.WinError("Register native window class", r, e)
}
func newFont(height, weight int, face string) uintptr {
	r, _, _ := win.GDI.NewProc("CreateFontW").Call(uintptr(int32(-height)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, win.P(win.W(face)))
	return r
}
func newWindow(title string, width, height int, parent uintptr) (*window, error) {
	instance, _, _ := win.Kernel.NewProc("GetModuleHandleW").Call(0)
	hwnd, _, e := win.User.NewProc("CreateWindowExW").Call(0x00010000, win.P(className), win.P(win.W(title)), 0x00cf0000, 0x80000000, 0x80000000, uintptr(width), uintptr(height), parent, 0, instance, 0)
	if hwnd == 0 {
		return nil, win.WinError("Create desktop window", hwnd, e)
	}
	v := &window{hwnd: hwnd, controls: map[int]uintptr{}, click: map[int]func(uint16){}, font: newFont(15, 400, "Segoe UI"), titleFont: newFont(25, 600, "Segoe UI"), bodyFont: newFont(17, 600, "Segoe UI")}
	windows[hwnd] = v
	return v, nil
}
func (v *window) add(id int, class, text string, style uintptr) uintptr {
	h, _, _ := win.User.NewProc("CreateWindowExW").Call(0, win.P(win.W(class)), win.P(win.W(text)), wsChild|wsVisible|style, 0, 0, 10, 10, v.hwnd, uintptr(id), 0, 0)
	v.controls[id] = h
	send(h, 0x30, v.font, 1)
	return h
}
func (v *window) label(id int, text string) { v.add(id, "STATIC", text, 0) }
func (v *window) button(id int, text string, fn func()) {
	v.add(id, "BUTTON", text, wsTabStop|0x2000)
	v.click[id] = func(code uint16) {
		if code == 0 {
			fn()
		}
	}
}
func (v *window) edit(id int, text string, multiline, readonly bool) {
	style := uintptr(wsBorder | wsTabStop)
	if !multiline {
		style |= 0x80
	}
	if multiline {
		style |= 0x0004 | 0x0040 | 0x1000 | 0x00200000
	}
	if readonly {
		style |= 0x0800
	}
	h := v.add(id, "EDIT", text, style)
	send(h, 0x00c5, 512*1024, 0)
}
func (v *window) combo(id int, items []string, selected int) {
	h := v.add(id, "COMBOBOX", "", wsTabStop|0x0003|0x00200000)
	for _, item := range items {
		send(h, 0x0143, 0, win.P(win.W(item)))
	}
	send(h, 0x014e, uintptr(selected), 0)
}
func (v *window) check(id int, text string, on bool) {
	h := v.add(id, "BUTTON", text, wsTabStop|0x0003)
	if on {
		send(h, 0x00f1, 1, 0)
	}
}
func (v *window) checked(id int) bool { return send(v.controls[id], 0x00f0, 0, 0) == 1 }
func (v *window) at(id, x, y, width, height int) {
	if v.scrollHeight > 0 {
		y -= v.scrollOffset
	}
	win.User.NewProc("MoveWindow").Call(v.controls[id], uintptr(x), uintptr(y), uintptr(max(width, 1)), uintptr(max(height, 1)), 1)
}
func (v *window) enable(id int, on bool) {
	b := uintptr(0)
	if on {
		b = 1
	}
	win.User.NewProc("EnableWindow").Call(v.controls[id], b)
}
func (v *window) show() {
	win.User.NewProc("ShowWindow").Call(v.hwnd, 5)
	win.User.NewProc("UpdateWindow").Call(v.hwnd)
	v.resize()
}
func (v *window) resize() {
	var r rect
	win.User.NewProc("GetClientRect").Call(v.hwnd, uintptr(unsafe.Pointer(&r)))
	if v.layout != nil {
		v.updateScroll(int(r.Bottom))
		v.layout(int(r.Right), max(int(r.Bottom), v.scrollHeight))
	}
}
func (v *window) set(id int, text string) {
	h := v.controls[id]
	if getText(h) != text {
		win.User.NewProc("SetWindowTextW").Call(h, win.P(win.W(text)))
	}
}
func (v *window) get(id int) string { return getText(v.controls[id]) }
func send(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	r, _, _ := win.User.NewProc("SendMessageW").Call(hwnd, uintptr(msg), w, l)
	return r
}
func post(hwnd uintptr, msg uint32, w, l uintptr) {
	win.User.NewProc("PostMessageW").Call(hwnd, uintptr(msg), w, l)
}
func getText(h uintptr) string {
	n, _, _ := win.User.NewProc("GetWindowTextLengthW").Call(h)
	if n > 1024*1024 {
		return ""
	}
	b := make([]uint16, int(n)+1)
	win.User.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return syscall.UTF16ToString(b)
}
func alert(parent uintptr, title, text string) {
	win.User.NewProc("MessageBoxW").Call(parent, win.P(win.W(text)), win.P(win.W(title)), 0x30)
}
func confirm(parent uintptr, title, text string) bool {
	r, _, _ := win.User.NewProc("MessageBoxW").Call(parent, win.P(win.W(text)), win.P(win.W(title)), 0x00000004|0x00000020|0x00000100)
	return r == 6
}
func showMain(hwnd uintptr) {
	win.User.NewProc("ShowWindow").Call(hwnd, 9)
	win.User.NewProc("SetForegroundWindow").Call(hwnd)
}
func openLocal(parent uintptr, path string) error {
	r, _, _ := win.Shell.NewProc("ShellExecuteW").Call(parent, win.P(win.W("open")), win.P(win.W(path)), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("Windows could not open the local path (code %d).", r)
	}
	return nil
}

type browseInfo struct {
	Owner       uintptr
	Root        uintptr
	DisplayName *uint16
	Title       *uint16
	Flags       uint32
	Callback    uintptr
	Param       uintptr
	Image       int32
}

func folderDialog(parent uintptr) string {
	var display [260]uint16
	bi := browseInfo{Owner: parent, DisplayName: &display[0], Title: win.W("Choose the local working folder for this conversation"), Flags: 0x0001 | 0x0040 | 0x0010}
	pidl, _, _ := win.Shell.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return ""
	}
	defer win.SystemDLL("ole32.dll").NewProc("CoTaskMemFree").Call(pidl)
	var result [32768]uint16
	r, _, _ := win.Shell.NewProc("SHGetPathFromIDListW").Call(pidl, uintptr(unsafe.Pointer(&result[0])))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(result[:])
}

type openFileName struct {
	Size          uint32
	Owner         uintptr
	Instance      uintptr
	Filter        *uint16
	CustomFilter  *uint16
	MaxCustom     uint32
	FilterIndex   uint32
	File          *uint16
	MaxFile       uint32
	FileTitle     *uint16
	MaxFileTitle  uint32
	InitialDir    *uint16
	Title         *uint16
	Flags         uint32
	FileOffset    uint16
	FileExtension uint16
	DefaultExt    *uint16
	CustomData    uintptr
	Hook          uintptr
	Template      *uint16
	Reserved      uintptr
	ReservedWord  uint32
	FlagsEx       uint32
}

func fileDialog(parent uintptr, title string, save bool) string {
	buffer := make([]uint16, 32768)
	filter := utf16.Encode([]rune("All files\x00*.*\x00\x00"))
	ofn := openFileName{Size: uint32(unsafe.Sizeof(openFileName{})), Owner: parent, Filter: &filter[0], File: &buffer[0], MaxFile: uint32(len(buffer)), Title: win.W(title), Flags: 0x00080000 | 0x00000800 | 0x00000008 | 0x02000000}
	name := "GetOpenFileNameW"
	if save {
		name = "GetSaveFileNameW"
	} else {
		ofn.Flags |= 0x00001000
	}
	r, _, _ := win.SystemDLL("comdlg32.dll").NewProc(name).Call(uintptr(unsafe.Pointer(&ofn)))
	runtime.KeepAlive(filter)
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buffer)
}
func truncate(s string, n int) string {
	r := []rune(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return string(r)
}

// A native scrollbar keeps all settings reachable on shorter displays.
type scrollInfo struct {
	Size, Mask uint32
	Min, Max   int32
	Page       uint32
	Pos, Track int32
}

func (v *window) scrolling(contentHeight int) {
	v.scrollHeight = contentHeight
	style, _, _ := win.User.NewProc("GetWindowLongPtrW").Call(v.hwnd, ^uintptr(15)) // GWL_STYLE = -16
	win.User.NewProc("SetWindowLongPtrW").Call(v.hwnd, ^uintptr(15), style|0x00200000)
}
func (v *window) updateScroll(height int) {
	if v.scrollHeight == 0 {
		return
	}
	v.scrollOffset = max(0, min(v.scrollOffset, v.scrollHeight-height))
	info := scrollInfo{Mask: 1 | 2 | 4, Min: 0, Max: int32(v.scrollHeight - 1), Page: uint32(max(height, 1)), Pos: int32(v.scrollOffset)}
	info.Size = uint32(unsafe.Sizeof(info))
	win.User.NewProc("SetScrollInfo").Call(v.hwnd, 1, uintptr(unsafe.Pointer(&info)), 1)
}
func (v *window) scroll(command uint32, delta int) {
	var r rect
	win.User.NewProc("GetClientRect").Call(v.hwnd, uintptr(unsafe.Pointer(&r)))
	switch command {
	case 0:
		delta = -28
	case 1:
		delta = 28
	case 2:
		delta = -int(r.Bottom) + 40
	case 3:
		delta = int(r.Bottom) - 40
	case 4, 5:
		info := scrollInfo{Mask: 0x10}
		info.Size = uint32(unsafe.Sizeof(info))
		win.User.NewProc("GetScrollInfo").Call(v.hwnd, 1, uintptr(unsafe.Pointer(&info)))
		delta = int(info.Track) - v.scrollOffset
	case 6:
		delta = -v.scrollHeight
	case 7:
		delta = v.scrollHeight
	case 99:
	default:
		return
	}
	v.scrollOffset = max(0, min(v.scrollOffset+delta, max(0, v.scrollHeight-int(r.Bottom))))
	v.resize()
	win.User.NewProc("InvalidateRect").Call(v.hwnd, 0, 1)
}
