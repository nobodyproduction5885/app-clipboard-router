//go:build windows

package win

import (
	"errors"
	"fmt"
	"clipboard.local/router/internal/core"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

func PipeName(root string) (string, error) {
	sid, err := UserSID()
	if err != nil {
		return "", err
	}
	return `\\.\pipe\Nobodyworld.ClipboardRouter.` + core.Hash(sid + strings.ToLower(root))[:24], nil
}

type pipeIO struct {
	h        syscall.Handle
	deadline time.Time
}

func (p *pipeIO) Read(b []byte) (int, error) {
	for {
		var n uint32
		err := syscall.ReadFile(p.h, b, &n, nil)
		if n > 0 {
			return int(n), nil
		}
		if err == nil && len(b) == 0 {
			return 0, nil
		}
		if err != nil && err != syscall.Errno(232) && err != syscall.Errno(536) {
			return 0, err
		}
		if time.Now().After(p.deadline) {
			return 0, errors.New("Local pipe read timed out.")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func (p *pipeIO) Write(b []byte) (int, error) {
	for {
		var n uint32
		err := syscall.WriteFile(p.h, b, &n, nil)
		if n > 0 {
			return int(n), nil
		}
		if err != nil && err != syscall.Errno(232) && err != syscall.Errno(536) {
			return 0, err
		}
		if time.Now().After(p.deadline) {
			return 0, errors.New("Local pipe write timed out.")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type PipeServer struct {
	h    syscall.Handle
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

func StartPipe(name string, handler func([]byte, uint32) any) (*PipeServer, error) {
	sa, free, err := SecurityAttributes(false)
	if err != nil {
		return nil, err
	}
	defer free()
	h, _, e := Kernel.NewProc("CreateNamedPipeW").Call(P(W(name)), 3|0x00080000, 1|8, 1, 65536, 65536, 1000, uintptr(unsafe.Pointer(sa)))
	if h == ^uintptr(0) {
		return nil, fmt.Errorf("Create private local pipe: %w", e)
	}
	s := &PipeServer{h: syscall.Handle(h), stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer syscall.CloseHandle(s.h)
		for {
			select {
			case <-s.stop:
				return
			default:
			}
			r, _, err := Kernel.NewProc("ConnectNamedPipe").Call(h, 0)
			if r == 0 && err != syscall.Errno(535) {
				if err == syscall.Errno(536) || err == syscall.Errno(232) {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				time.Sleep(25 * time.Millisecond)
				Kernel.NewProc("DisconnectNamedPipe").Call(h)
				continue
			}
			var pid uint32
			got, _, _ := Kernel.NewProc("GetNamedPipeClientProcessId").Call(h, uintptr(unsafe.Pointer(&pid)))
			conn := &pipeIO{h: s.h, deadline: time.Now().Add(4 * time.Second)}
			if got != 0 {
				if b, err := core.ReadFrame(conn, 65536); err == nil {
					response := handler(b, pid)
					if err = core.WriteFrame(conn, response, core.MaxFrameBytes); err == nil {
						var ack [1]byte
						conn.deadline = time.Now().Add(time.Second)
						_, _ = io.ReadFull(conn, ack[:])
					}
				}
			}
			Kernel.NewProc("DisconnectNamedPipe").Call(h)
		}
	}()
	return s, nil
}
func (s *PipeServer) Close() { s.once.Do(func() { close(s.stop) }); <-s.done }
func PipeCall(name, expectedServer string, request any, response any) error {
	deadline := time.Now().Add(2 * time.Second)
	var h syscall.Handle
	var err error
	for {
		h, err = syscall.CreateFile(W(name), syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, 0x00110000, 0)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("Clipboard Router is not responding. Start ClipboardRouter.exe and try again.")
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer syscall.CloseHandle(h)
	var pid uint32
	r, _, e := Kernel.NewProc("GetNamedPipeServerProcessId").Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	if err = WinError("Verify local pipe owner", r, e); err != nil {
		return err
	}
	server, err := ProcessPath(pid)
	if err != nil || !strings.EqualFold(filepath.Clean(server), filepath.Clean(expectedServer)) {
		return errors.New("Unexpected local pipe server executable; connection refused.")
	}
	mode := uint32(1)
	r, _, e = Kernel.NewProc("SetNamedPipeHandleState").Call(uintptr(h), uintptr(unsafe.Pointer(&mode)), 0, 0)
	if err = WinError("Set bounded pipe I/O", r, e); err != nil {
		return err
	}
	conn := &pipeIO{h: h, deadline: time.Now().Add(5 * time.Second)}
	if err = core.WriteFrame(conn, request, 65536); err != nil {
		return err
	}
	b, err := core.ReadFrame(conn, core.MaxFrameBytes)
	if err != nil {
		return err
	}
	_, _ = conn.Write([]byte{6})
	return core.DecodeStrict(b, response, core.MaxFrameBytes)
}
