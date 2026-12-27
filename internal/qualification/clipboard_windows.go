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
	"syscall"
	"time"

	"clipboard.local/router/internal/core"
	"clipboard.local/router/internal/win"
)

// Clipboard runs a real OS text-clipboard boundary test ONLY with an explicit
// user action. It refuses rich, nontext and oversized source formats rather than
// claiming to preserve content it cannot restore. A concurrent clipboard change
// stops restoration and never overwrites the third-party write.
func Clipboard(out string) (*Report, error) {
	if !filepath.IsAbs(out) || strings.HasPrefix(out, `\\`) {
		return nil, errors.New("clipboard-test needs a new absolute local evidence directory")
	}
	if err := win.NoReparse(out); err != nil {
		return nil, err
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return nil, fmt.Errorf("Clipboard output directory must not exist: %w", err)
	}
	if err := win.PrivateDir(out); err != nil {
		return nil, err
	}
	r := &Report{
		Schema: 1, Product: "app-clipboard-router", Version: core.Version,
		Compiler: runtime.Version(), At: core.Timestamp(time.Now()),
		Scope:  "EXPLICIT text-only Windows clipboard transfer+readback+conditional restore. No website paste/send; no app database, Edge or GUI.",
		Checks: []Check{}, Status: "PASS", Cleanup: "PASS",
		NativeEdge: "NOT_RUN", NativeClipboard: "NOT_RUN", NativeUI: "NOT_RUN",
	}
	finish := func() (*Report, error) {
		data, err := json.MarshalIndent(r, "", "  ")
		if err == nil {
			err = os.WriteFile(filepath.Join(out, "clipboard-smoke.json"), data, 0600)
		}
		if err != nil {
			return r, err
		}
		if r.Status != "PASS" {
			return r, errors.New("Windows clipboard boundary not qualified; inspect retained evidence")
		}
		return r, nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class := win.W("STATIC")
	title := win.W("Clipboard Router text-only fixture")
	hwnd, _, createErr := win.User.NewProc("CreateWindowExW").Call(0, win.P(class), win.P(title), 0, 0, 0, 0, 0, 0, 0, 0, 0)
	runtime.KeepAlive(class)
	runtime.KeepAlive(title)
	if hwnd == 0 {
		r.Status = "BLOCKED"
		r.Checks = append(r.Checks, Check{ID: "clipboard-hidden-owner-window", Status: "BLOCKED", Detail: fmt.Sprint(createErr)})
		return finish()
	}
	defer win.User.NewProc("DestroyWindow").Call(hwnd)

	if err := onlyRestorableText(hwnd); err != nil {
		r.Status = "BLOCKED"
		r.Checks = append(r.Checks, Check{ID: "clipboard-plain-text-precondition", Status: "BLOCKED", Detail: err.Error()})
		return finish()
	}
	original, before, err := win.ReadClipboard(hwnd, core.MaxCommandBytes)
	if err != nil || before == 0 {
		r.Status = "BLOCKED"
		r.Checks = append(r.Checks, Check{ID: "clipboard-readable-text-precondition", Status: "BLOCKED", Detail: "Current clipboard is not safely restorable bounded Unicode text; no modification attempted."})
		return finish()
	}
	testContent := "Nobodyworld Clipboard Router fixture Ω " + core.ID()
	marker := core.ID()
	t0 := time.Now()
	seq, err := win.WriteClipboard(hwnd, testContent, marker, before, false)
	if err != nil {
		r.Status = "FAIL"
		r.Checks = append(r.Checks, Check{ID: "clipboard-explicit-write", Status: "FAIL", Detail: err.Error()})
		return finish()
	}
	r.Checks = append(r.Checks, Check{ID: "clipboard-explicit-write", Status: "PASS", DurationMS: time.Since(t0).Milliseconds()})
	// Always attempt a conditional, owner-proven restoration after our write.
	// Reading the snapshot back does not itself authorize user delivery.
	readback, observed, readErr := win.ReadClipboard(hwnd, core.MaxCommandBytes)
	matched := readErr == nil && observed == seq && readback == testContent && win.OwnClipboard(hwnd, seq, marker)
	if !matched {
		r.Status = "FAIL"
		r.Checks = append(r.Checks, Check{ID: "clipboard-owner-and-readback", Status: "FAIL", Detail: "OS clipboard changed during fixture or did not match exact owned text; no unrelated clipboard write will be overwritten."})
	} else {
		r.Checks = append(r.Checks, Check{ID: "clipboard-owner-and-readback", Status: "PASS"})
	}
	if !win.OwnClipboard(hwnd, seq, marker) {
		r.Status = "FAIL"
		r.Checks = append(r.Checks, Check{ID: "clipboard-conditional-restore", Status: "FAIL", Detail: "Clipboard no longer belongs to fixture. Third-party content preserved; original text NOT restored."})
		return finish()
	}
	backMarker := core.ID()
	backSeq, err := win.WriteClipboard(hwnd, original, backMarker, seq, false)
	if err != nil {
		r.Status = "FAIL"
		r.Checks = append(r.Checks, Check{ID: "clipboard-conditional-restore", Status: "FAIL", Detail: err.Error()})
		return finish()
	}
	back, readSeq, err := win.ReadClipboard(hwnd, core.MaxCommandBytes)
	if err != nil || back != original || readSeq != backSeq || !win.OwnClipboard(hwnd, backSeq, backMarker) {
		r.Status = "FAIL"
		r.Checks = append(r.Checks, Check{ID: "clipboard-conditional-restore", Status: "FAIL", Detail: "Restored text/marker readback failed. Inspect current clipboard; no automatic retry."})
		return finish()
	}
	r.Checks = append(r.Checks, Check{ID: "clipboard-conditional-restore", Status: "PASS"})
	if r.Status == "PASS" {
		r.NativeClipboard = "PASS"
	}
	return finish()
}

// Allow only text and Windows-generated text representations. A clipboard that
// contains HTML, images, file objects or third-party formats is NEVER flattened.
func onlyRestorableText(owner uintptr) error {
	ok, _, _ := win.User.NewProc("OpenClipboard").Call(owner)
	if ok == 0 {
		return errors.New("Clipboard busy; no changes made")
	}
	defer win.User.NewProc("CloseClipboard").Call()
	var formats int
	var prev uintptr
	for i := 0; i < 64; i++ {
		f, _, callErr := win.User.NewProc("EnumClipboardFormats").Call(prev)
		if f == 0 {
			if callErr != syscall.Errno(0) {
				return errors.New("Could not enumerate clipboard formats; no changes made")
			}
			break
		}
		formats++
		if f != 1 && f != 7 && f != 13 && f != 16 {
			return errors.New("Clipboard contains nontext or extra formats; no changes made")
		}
		prev = f
	}
	if formats == 0 || formats >= 64 {
		return errors.New("Expected ordinary text clipboard formats, no changes made")
	}
	return nil
}
