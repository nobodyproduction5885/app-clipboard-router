//go:build windows

package win

import (
	"errors"
	"clipboard.local/router/internal/core"
	"runtime"
	"unsafe"
)

type blob struct {
	Size uint32
	Data *byte
}

func asBlob(b []byte) blob {
	if len(b) == 0 {
		return blob{}
	}
	return blob{uint32(len(b)), &b[0]}
}
func protect(data []byte, decrypt bool) ([]byte, error) {
	if len(data) > core.MaxStateBytes+65536 {
		return nil, errors.New("Protected payload exceeds limit.")
	}
	if len(data) == 0 {
		return nil, errors.New("Empty protected payload.")
	}
	in := asBlob(data)
	entropyBytes := []byte("Nobodyworld.ClipboardRouter/state/v1")
	entropy := asBlob(entropyBytes)
	var out blob
	var r uintptr
	var e error
	if decrypt {
		r, _, e = Crypt.NewProc("CryptUnprotectData").Call(uintptr(unsafe.Pointer(&in)), 0, uintptr(unsafe.Pointer(&entropy)), 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	} else {
		r, _, e = Crypt.NewProc("CryptProtectData").Call(uintptr(unsafe.Pointer(&in)), 0, uintptr(unsafe.Pointer(&entropy)), 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	}
	runtime.KeepAlive(data)
	runtime.KeepAlive(entropyBytes)
	if err := WinError("Current-user DPAPI", r, e); err != nil {
		return nil, err
	}
	defer Kernel.NewProc("LocalFree").Call(uintptr(unsafe.Pointer(out.Data)))
	if out.Size > core.MaxStateBytes+65536 {
		return nil, errors.New("DPAPI output exceeds limit.")
	}
	return append([]byte{}, unsafe.Slice(out.Data, int(out.Size))...), nil
}
func Protect(data []byte) ([]byte, error)   { return protect(data, false) }
func Unprotect(data []byte) ([]byte, error) { return protect(data, true) }
