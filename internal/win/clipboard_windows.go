//go:build windows

package win

import (
	"errors"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var clipMu sync.Mutex

func ClipboardSequence() uint32 {
	r, _, _ := User.NewProc("GetClipboardSequenceNumber").Call()
	return uint32(r)
}
func openClipboard(owner uintptr) error {
	deadline := time.Now().Add(450 * time.Millisecond)
	for {
		r, _, e := User.NewProc("OpenClipboard").Call(owner)
		if r != 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return WinError("Clipboard is busy", r, e)
		}
		time.Sleep(15 * time.Millisecond)
	}
}
func readFormat(format uint32, limit int) (string, error) {
	h, _, e := User.NewProc("GetClipboardData").Call(uintptr(format))
	if h == 0 {
		return "", WinError("Read clipboard text", h, e)
	}
	size, _, _ := Kernel.NewProc("GlobalSize").Call(h)
	if size < 2 || size > uintptr(limit*2+16) {
		return "", errors.New("Clipboard text exceeds the bounded read size.")
	}
	p, _, e := Kernel.NewProc("GlobalLock").Call(h)
	if p == 0 {
		return "", WinError("Lock clipboard payload", p, e)
	}
	defer Kernel.NewProc("GlobalUnlock").Call(h)
	units := unsafe.Slice((*uint16)(unsafe.Pointer(p)), int(size/2))
	n := 0
	for n < len(units) && units[n] != 0 {
		n++
	}
	if n == len(units) {
		return "", errors.New("Clipboard text is not terminated.")
	}
	text := string(utf16.Decode(units[:n]))
	if len(text) > limit {
		return "", errors.New("Clipboard UTF-8 text exceeds the limit.")
	}
	return text, nil
}
func ReadClipboard(owner uintptr, limit int) (text string, sequence uint32, err error) {
	clipMu.Lock()
	defer clipMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err = openClipboard(owner); err != nil {
		return
	}
	defer User.NewProc("CloseClipboard").Call()
	text, err = readFormat(13, limit)
	sequence = ClipboardSequence()
	return
}
func allocBytes(b []byte) (uintptr, error) {
	h, _, e := Kernel.NewProc("GlobalAlloc").Call(0x2, uintptr(len(b)))
	if h == 0 {
		return 0, WinError("Allocate clipboard payload", h, e)
	}
	p, _, e := Kernel.NewProc("GlobalLock").Call(h)
	if p == 0 {
		Kernel.NewProc("GlobalFree").Call(h)
		return 0, WinError("Lock clipboard allocation", p, e)
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(p)), len(b)), b)
	Kernel.NewProc("GlobalUnlock").Call(h)
	return h, nil
}
func textAllocation(text string) (uintptr, error) {
	u, err := syscall.UTF16FromString(text)
	if err != nil {
		return 0, err
	}
	return allocBytes(unsafe.Slice((*byte)(unsafe.Pointer(&u[0])), len(u)*2))
}
func formatID(name string) (uint32, error) {
	r, _, e := User.NewProc("RegisterClipboardFormatW").Call(P(W(name)))
	return uint32(r), WinError("Register private clipboard format", r, e)
}

// WriteClipboard is an explicit transfer, not a proof of paste. expected protects
// an app-owned auto-load lease; a third-party copy invalidates that lease.
func WriteClipboard(owner uintptr, text, marker string, expected uint32, requireEdge bool) (uint32, error) {
	clipMu.Lock()
	defer clipMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if owner == 0 {
		return 0, errors.New("Clipboard owner window is not ready.")
	}
	names := []string{"CanIncludeInClipboardHistory", "CanUploadToCloudClipboard", "Nobodyworld.ClipboardRouter.CopyId"}
	formats := make([]uint32, 3)
	for i, n := range names {
		f, err := formatID(n)
		if err != nil {
			return 0, err
		}
		formats[i] = f
	}
	handles := make([]uintptr, 4)
	var err error
	handles[0], err = allocBytes([]byte{0, 0, 0, 0})
	if err != nil {
		return 0, err
	}
	defer func() {
		for _, h := range handles {
			if h != 0 {
				Kernel.NewProc("GlobalFree").Call(h)
			}
		}
	}()
	handles[1], err = allocBytes([]byte{0, 0, 0, 0})
	if err != nil {
		return 0, err
	}
	handles[2], err = textAllocation(marker)
	if err != nil {
		return 0, err
	}
	handles[3], err = textAllocation(text)
	if err != nil {
		return 0, err
	}
	if err = openClipboard(owner); err != nil {
		return 0, err
	}
	closed := false
	defer func() {
		if !closed {
			User.NewProc("CloseClipboard").Call()
		}
	}()
	if expected != 0 && ClipboardSequence() != expected {
		return 0, errors.New("Clipboard changed outside the router; auto-load refused.")
	}
	if requireEdge && !EdgeForeground() {
		return 0, errors.New("Edge is no longer foreground; clipboard unchanged.")
	}
	r, _, e := User.NewProc("EmptyClipboard").Call()
	if err = WinError("Empty clipboard for explicit transfer", r, e); err != nil {
		return 0, err
	}
	all := append(formats, uint32(13))
	for i, f := range all {
		r, _, e = User.NewProc("SetClipboardData").Call(uintptr(f), handles[i])
		if r == 0 {
			return 0, fmtClipboardError(e)
		}
		handles[i] = 0
	}
	User.NewProc("CloseClipboard").Call()
	closed = true
	return ClipboardSequence(), nil
}
func fmtClipboardError(e error) error {
	return errors.New("Clipboard transfer failed after opening it; content may have changed. No paste or delivery was claimed. " + e.Error())
}
func OwnClipboard(owner uintptr, sequence uint32, marker string) bool {
	if sequence == 0 || marker == "" {
		return false
	}
	clipMu.Lock()
	defer clipMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := openClipboard(owner); err != nil {
		return false
	}
	defer User.NewProc("CloseClipboard").Call()
	if ClipboardSequence() != sequence {
		return false
	}
	f, err := formatID("Nobodyworld.ClipboardRouter.CopyId")
	if err != nil {
		return false
	}
	text, err := readFormat(f, 256)
	return err == nil && text == marker
}
