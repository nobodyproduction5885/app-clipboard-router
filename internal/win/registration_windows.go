//go:build windows

package win

import (
	"encoding/json"
	"errors"
	"fmt"
	"clipboard.local/router/internal/core"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const HostName = "com.nobodyworld.clipboard_router"
const registryPath = `Software\Microsoft\Edge\NativeMessagingHosts\com.nobodyworld.clipboard_router`

type NativeManifest struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Path           string   `json:"path"`
	Type           string   `json:"type"`
	AllowedOrigins []string `json:"allowed_origins"`
}

func ReadManifest(root string) (NativeManifest, error) {
	var m NativeManifest
	b, err := os.ReadFile(filepath.Join(root, "native-host.json"))
	if err != nil {
		return m, err
	}
	err = core.DecodeStrict(b, &m, 8192)
	if err == nil && (m.Name != HostName || m.Type != "stdio" || len(m.AllowedOrigins) != 1) {
		err = errors.New("Unexpected native-host manifest.")
	}
	return m, err
}
func NativeOriginAllowed(root, origin, exe string) error {
	m, err := ReadManifest(root)
	if err != nil {
		return err
	}
	if len(m.AllowedOrigins) != 1 || m.AllowedOrigins[0] != origin || !strings.EqualFold(filepath.Clean(m.Path), filepath.Clean(exe)) {
		return errors.New("Caller extension origin or native host path is not registered for this installation.")
	}
	return nil
}
func RegistryValue() (string, error) {
	var key syscall.Handle
	err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, W(registryPath), 0, syscall.KEY_READ, &key)
	if err == syscall.ERROR_FILE_NOT_FOUND {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer syscall.RegCloseKey(key)
	var n, kind uint32
	r, _, _ := Advapi.NewProc("RegQueryValueExW").Call(uintptr(key), 0, 0, uintptr(unsafe.Pointer(&kind)), 0, uintptr(unsafe.Pointer(&n)))
	if r == 2 {
		return "", nil
	}
	if r != 0 || kind != 1 || n > 65536 {
		return "", errors.New("Unexpected Edge native-host registry value.")
	}
	b := make([]uint16, int(n/2)+1)
	r, _, _ = Advapi.NewProc("RegQueryValueExW").Call(uintptr(key), 0, 0, 0, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n)))
	if r != 0 {
		return "", fmt.Errorf("Read registry: code %d", r)
	}
	return syscall.UTF16ToString(b), nil
}
func RegisterHost(root, exeDir, extensionID string) error {
	if len(extensionID) != 32 || strings.Trim(extensionID, "abcdefghijklmnop") != "" {
		return errors.New("Paste the 32-letter Edge extension ID (letters a–p).")
	}
	cli := filepath.Join(exeDir, "nw-clipboard-router.exe")
	info, err := os.Stat(cli)
	if err != nil || info.IsDir() {
		return errors.New("Keep nw-clipboard-router.exe next to ClipboardRouter.exe before registering.")
	}
	dest := filepath.Join(root, "native-host.json")
	existing, err := RegistryValue()
	if err != nil {
		return err
	}
	if existing != "" && !strings.EqualFold(filepath.Clean(existing), filepath.Clean(dest)) {
		return errors.New("The dedicated native-host key points to another installation. It was not overwritten.")
	}
	if err = NoReparse(dest); err != nil {
		return err
	}
	manifest := NativeManifest{Name: HostName, Description: "Nobodyworld Clipboard Router — explicit capture and result routing only", Path: cli, Type: "stdio", AllowedOrigins: []string{"chrome-extension://" + extensionID + "/"}}
	b, _ := json.MarshalIndent(manifest, "", "  ")
	temp := dest + "." + core.ID() + ".tmp"
	if err = os.WriteFile(temp, b, 0600); err != nil {
		return err
	}
	defer os.Remove(temp)
	r, _, e := Kernel.NewProc("MoveFileExW").Call(P(W(temp)), P(W(dest)), 1|8)
	if err = WinError("Commit native-host manifest", r, e); err != nil {
		return err
	}
	var key syscall.Handle
	var disposition uint32
	r, _, _ = Advapi.NewProc("RegCreateKeyExW").Call(uintptr(syscall.HKEY_CURRENT_USER), P(W(registryPath)), 0, 0, 0, syscall.KEY_SET_VALUE, 0, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&disposition)))
	if r != 0 {
		return fmt.Errorf("Register current-user Edge host: code %d", r)
	}
	defer syscall.RegCloseKey(key)
	u, _ := syscall.UTF16FromString(dest)
	r, _, _ = Advapi.NewProc("RegSetValueExW").Call(uintptr(key), 0, 0, 1, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)*2))
	if r != 0 {
		return fmt.Errorf("Write dedicated native-host registry value: code %d", r)
	}
	value, err := RegistryValue()
	if err != nil || !strings.EqualFold(value, dest) {
		return errors.New("Native-host registry readback did not match.")
	}
	return nil
}
func UnregisterHost(root string) error {
	value, err := RegistryValue()
	if err != nil {
		return err
	}
	if value == "" {
		return nil
	}
	expected := filepath.Join(root, "native-host.json")
	if !strings.EqualFold(filepath.Clean(value), filepath.Clean(expected)) {
		return errors.New("Dedicated native-host registry value belongs to another installation; left untouched.")
	}
	r, _, _ := Advapi.NewProc("RegDeleteKeyW").Call(uintptr(syscall.HKEY_CURRENT_USER), P(W(registryPath)))
	if r != 0 {
		return fmt.Errorf("Remove dedicated registry key: code %d", r)
	}
	return os.Remove(expected)
}
