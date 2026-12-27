//go:build windows

// Package win contains bounded Windows API adapters. No third-party DLL is loaded.
package win

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var Kernel = syscall.NewLazyDLL("kernel32.dll")

func SystemDLL(name string) *syscall.LazyDLL {
	var b [32768]uint16
	n, _, _ := Kernel.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	if n == 0 || n >= uintptr(len(b)) {
		panic("GetSystemDirectoryW failed")
	}
	return syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(b[:n]), name))
}

var User = SystemDLL("user32.dll")
var Advapi = SystemDLL("advapi32.dll")
var Crypt = SystemDLL("crypt32.dll")
var Shell = SystemDLL("shell32.dll")
var GDI = SystemDLL("gdi32.dll")

func W(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", "�"))
	}
	return p
}
func P(v *uint16) uintptr { return uintptr(unsafe.Pointer(v)) }
func WinError(op string, r uintptr, err error) error {
	if r != 0 {
		return nil
	}
	if err == nil || err == syscall.Errno(0) {
		return errors.New(op + " failed")
	}
	return fmt.Errorf("%s: %w", op, err)
}
func UserSID() (string, error) {
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		return "", err
	}
	var token syscall.Token
	if err = syscall.OpenProcessToken(h, syscall.TOKEN_QUERY, &token); err != nil {
		return "", err
	}
	defer token.Close()
	u, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String()
}
func SecurityAttributes(inherit bool) (*syscall.SecurityAttributes, func(), error) {
	sid, err := UserSID()
	if err != nil {
		return nil, nil, err
	}
	text := "D:P(A;OICI;GA;;;" + sid + ")(A;OICI;GA;;;SY)"
	var sd uintptr
	r, _, e := Advapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW").Call(P(W(text)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if err = WinError("Build current-user security descriptor", r, e); err != nil {
		return nil, nil, err
	}
	sa := &syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), SecurityDescriptor: sd}
	if inherit {
		sa.InheritHandle = 1
	}
	return sa, func() { Kernel.NewProc("LocalFree").Call(sd) }, nil
}
func NoReparse(path string) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	for p := absolute; ; p = filepath.Dir(p) {
		info, e := os.Lstat(p)
		if e == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return errors.New("Reparse/symlink paths are refused: " + p)
			}
			a, e := syscall.GetFileAttributes(W(p))
			if e != nil {
				return e
			}
			if a&0x400 != 0 {
				return errors.New("Reparse-point path refused: " + p)
			}
		} else if !os.IsNotExist(e) {
			return e
		}
		next := filepath.Dir(p)
		if next == p {
			break
		}
	}
	return nil
}
func PrivateDir(path string) error {
	if err := NoReparse(path); err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	if err := NoReparse(path); err != nil {
		return err
	}
	sa, free, err := SecurityAttributes(false)
	if err != nil {
		return err
	}
	defer free()
	r, _, e := Advapi.NewProc("SetFileSecurityW").Call(P(W(path)), 0x80000004, sa.SecurityDescriptor)
	return WinError("Set protected current-user directory ACL", r, e)
}
func DataRoot() (string, error) {
	fixture, active, err := FixtureOverride()
	if err != nil {
		return "", err
	}
	if active {
		return fixture, PrivateDir(fixture)
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(base, "Nobodyworld", "ClipboardRouter")
	return root, PrivateDir(root)
}
func CanonicalDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("Choose an absolute local working directory; it is never inferred from a URL.")
	}
	if strings.HasPrefix(path, `\\`) {
		return "", errors.New("Network and device paths are not supported as working directories.")
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", errors.New("Working directory does not exist.")
	}
	if err = NoReparse(path); err != nil {
		return "", err
	}
	h, err := syscall.CreateFile(W(path), 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, 0x02000000, 0)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)
	b := make([]uint16, 32768)
	n, _, e := Kernel.NewProc("GetFinalPathNameByHandleW").Call(uintptr(h), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0)
	if n == 0 || n >= uintptr(len(b)) {
		return "", fmt.Errorf("Resolve working-directory identity: %v", e)
	}
	resolved := syscall.UTF16ToString(b[:n])
	resolved = strings.TrimPrefix(resolved, `\\?\`)
	if strings.HasPrefix(resolved, `UNC\`) || !filepath.IsAbs(resolved) {
		return "", errors.New("Only normal local drive directories are supported.")
	}
	return filepath.Clean(resolved), nil
}
func ProcessPath(pid uint32) (string, error) {
	h, err := syscall.OpenProcess(0x1000, false, pid)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)
	b := make([]uint16, 32768)
	n := uint32(len(b))
	r, _, e := Kernel.NewProc("QueryFullProcessImageNameW").Call(uintptr(h), 0, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n)))
	if err = WinError("Read process identity", r, e); err != nil {
		return "", err
	}
	return syscall.UTF16ToString(b[:n]), nil
}
func ForegroundProcess() (uintptr, uint32, string) {
	h, _, _ := User.NewProc("GetForegroundWindow").Call()
	var pid uint32
	User.NewProc("GetWindowThreadProcessId").Call(h, uintptr(unsafe.Pointer(&pid)))
	path, _ := ProcessPath(pid)
	return h, pid, path
}
func EdgeForeground() bool {
	_, _, p := ForegroundProcess()
	return strings.EqualFold(filepath.Base(p), "msedge.exe")
}
func AcquireInstance(name string) (syscall.Handle, bool, error) {
	sa, free, err := SecurityAttributes(false)
	if err != nil {
		return 0, false, err
	}
	defer free()
	r, _, e := Kernel.NewProc("CreateMutexW").Call(uintptr(unsafe.Pointer(sa)), 0, P(W(`Global\`+name)))
	if r == 0 {
		return 0, false, WinError("Create application instance mutex", r, e)
	}
	runtime.KeepAlive(sa)
	return syscall.Handle(r), e == syscall.ERROR_ALREADY_EXISTS, nil
}
