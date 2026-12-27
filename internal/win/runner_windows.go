//go:build windows

package win

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"clipboard.local/router/internal/core"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

func FileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func ResolvePowerShell(configured string) (path, digest string, err error) {
	candidates := []string{}
	if configured != "" {
		candidates = append(candidates, configured)
	} else {
		if p, e := exec.LookPath("pwsh.exe"); e == nil {
			candidates = append(candidates, p)
		}
		if p := os.Getenv("ProgramFiles"); p != "" {
			candidates = append(candidates, filepath.Join(p, "PowerShell", "7", "pwsh.exe"))
		}
	}
	for _, candidate := range candidates {
		candidate, e := filepath.Abs(candidate)
		if e != nil {
			continue
		}
		info, e := os.Stat(candidate)
		if e != nil || info.IsDir() {
			continue
		}
		if !strings.EqualFold(filepath.Base(candidate), "pwsh.exe") {
			continue
		}
		// Zero-length Store execution aliases do not establish executable identity.
		if info.Size() == 0 {
			continue
		}
		h, e := FileHash(candidate)
		if e != nil {
			continue
		}
		return candidate, h, nil
	}
	return "", "", errors.New("PowerShell 7 pwsh.exe was not resolved to a readable executable. In Settings, select its full installed path (not a zero-byte WindowsApps alias).")
}

type startInfoEx struct {
	Startup    syscall.StartupInfo
	Attributes uintptr
}
type basicJobLimit struct {
	PerProcess int64
	PerJob     int64
	Flags      uint32
	MinWorking uintptr
	MaxWorking uintptr
	Active     uint32
	Affinity   uintptr
	Priority   uint32
	Scheduling uint32
}
type ioCounters struct {
	ReadOps    uint64
	WriteOps   uint64
	OtherOps   uint64
	ReadBytes  uint64
	WriteBytes uint64
	OtherBytes uint64
}
type extendedJobLimit struct {
	Basic         basicJobLimit
	IO            ioCounters
	ProcessMemory uintptr
	JobMemory     uintptr
	PeakProcess   uintptr
	PeakJob       uintptr
}
type Child struct {
	mu             sync.Mutex
	job            syscall.Handle
	process        syscall.Handle
	PID            uint32
	stdout, stderr *os.File
	out, errs      *core.CaptureWriter
	readers        sync.WaitGroup
	cancelReason   core.Execution
	readErrors     []string
	closed         bool
	work           string
}
type Completion struct {
	Status core.Execution
	Code   *uint32
	Output core.Output
	Detail string
}

func (ps *Child) Snapshot() core.Output {
	return core.Output{Stdout: ps.out.Snapshot(), Stderr: ps.errs.Snapshot()}
}
func (ps *Child) Cancel(reason core.Execution) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.closed {
		return nil
	}
	if ps.cancelReason == "" {
		ps.cancelReason = reason
	}
	r, _, e := Kernel.NewProc("TerminateJobObject").Call(uintptr(ps.job), 125)
	return WinError("Stop owned PowerShell process tree", r, e)
}
func (ps *Child) Wait(timeout time.Duration, progress func(core.Output)) Completion {
	deadline := time.Now().Add(timeout)
	lastProgress := time.Now()
	var code uint32
	status := core.Completed
	detail := ""
	observedExit := false
	for {
		r, _, e := Kernel.NewProc("WaitForSingleObject").Call(uintptr(ps.process), 100)
		if r == 0 {
			observedExit = true
			break
		}
		if r == 0xffffffff {
			status = core.Interrupted
			detail = "Waiting for the owned process failed: " + e.Error()
			break
		}
		if time.Now().After(deadline) {
			if err := ps.Cancel(core.TimedOut); err != nil {
				status = core.Interrupted
				detail = err.Error()
			}
			deadline = time.Now().Add(5 * time.Second)
			r, _, _ = Kernel.NewProc("WaitForSingleObject").Call(uintptr(ps.process), 5000)
			observedExit = r == 0
			if !observedExit {
				status = core.Interrupted
				detail = "The process did not reach a confirmed exit after timeout."
			}
			break
		}
		if progress != nil && time.Since(lastProgress) >= 2*time.Second {
			progress(ps.Snapshot())
			lastProgress = time.Now()
		}
		ps.mu.Lock()
		cancelled := ps.cancelReason != ""
		ps.mu.Unlock()
		if cancelled {
			r, _, _ = Kernel.NewProc("WaitForSingleObject").Call(uintptr(ps.process), 5000)
			observedExit = r == 0
			if !observedExit {
				status = core.Interrupted
				detail = "Cancellation requested; process exit could not be confirmed."
			}
			break
		}
	}
	var exit *uint32
	if observedExit {
		r, _, e := Kernel.NewProc("GetExitCodeProcess").Call(uintptr(ps.process), uintptr(unsafe.Pointer(&code)))
		if r != 0 {
			exit = &code
		} else {
			status = core.Interrupted
			detail = "Exit code unavailable: " + e.Error()
		}
	}
	ps.mu.Lock()
	reason := ps.cancelReason
	// Closing the only noninherited Job Object handle also stops descendants that
	// outlive the root. Background services are intentionally not a supported run.
	ps.closed = true
	syscall.CloseHandle(ps.job)
	ps.mu.Unlock()
	done := make(chan struct{})
	go func() { ps.readers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = ps.stdout.Close()
		_ = ps.stderr.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
		if status != core.Interrupted {
			status = core.Interrupted
			detail = "Output pipes did not close normally after stopping the owned process tree."
		}
	}
	_ = ps.stdout.Close()
	_ = ps.stderr.Close()
	syscall.CloseHandle(ps.process)
	if status != core.Interrupted {
		if reason != "" {
			status = reason
		} else if exit == nil {
			status = core.Interrupted
		} else if *exit != 0 {
			status = core.Failed
		}
	}
	ps.mu.Lock()
	readErrors := append([]string{}, ps.readErrors...)
	ps.mu.Unlock()
	if len(readErrors) > 0 {
		status = core.Interrupted
		detail = "Output read failed; the captured prefixes may be incomplete: " + strings.Join(readErrors, "; ")
	}
	output := ps.Snapshot()
	output.Available = true
	if err := os.RemoveAll(ps.work); err != nil {
		if detail != "" {
			detail += " "
		}
		detail += "Protected run-script cleanup failed; inspect the application runs directory."
	}
	return Completion{status, exit, output, detail}
}
func StartPowerShell(root string, job core.Job, authorize func(uint32, func() error) error) (child *Child, err error) {
	directory, err := CanonicalDirectory(job.Run.Directory)
	if err != nil {
		return nil, err
	}
	actualHash, err := FileHash(job.Run.Program)
	if err != nil || actualHash != job.Run.ProgramHash {
		return nil, errors.New("PowerShell executable changed after review; run refused.")
	}
	if core.Hash(job.Command) != job.CommandHash {
		return nil, errors.New("Approved command hash changed.")
	}
	work := filepath.Join(root, "runs", job.Run.ID)
	if _, e := os.Lstat(work); !os.IsNotExist(e) {
		return nil, errors.New("Run directory already exists or cannot be inspected; refusing reuse.")
	}
	if err = PrivateDir(work); err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(work)
		}
	}()
	script := filepath.Join(work, "command.ps1")
	if err = os.WriteFile(script, []byte(job.Command), 0600); err != nil {
		return nil, err
	}
	// The exact copied command is kept in a separate file. The wrapper only sets
	// baseline capture behavior and propagates native/PowerShell failure exits.
	quote := strings.ReplaceAll(script, "'", "''")
	wrapper := "$ErrorActionPreference = 'Stop'\r\n$PSNativeCommandUseErrorActionPreference = $true\r\n$ProgressPreference = 'SilentlyContinue'\r\n[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)\r\n$OutputEncoding = [Console]::OutputEncoding\r\ntry {\r\n    if ($PSVersionTable.PSVersion.Major -lt 7) { throw 'PowerShell 7 or later is required.' }\r\n    & '" + quote + "'\r\n    if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { exit $LASTEXITCODE }\r\n    exit 0\r\n} catch {\r\n    [Console]::Error.WriteLine(($_ | Out-String))\r\n    exit 1\r\n}\r\n"
	entry := filepath.Join(work, "run.ps1")
	if err = os.WriteFile(entry, []byte(wrapper), 0600); err != nil {
		return nil, err
	}
	receipt, _ := json.Marshal(map[string]any{"jobId": job.ID, "runId": job.Run.ID, "commandHash": job.CommandHash, "wrapperHash": core.Hash(wrapper), "approvalHash": job.Run.ApprovalHash})
	if err = os.WriteFile(filepath.Join(work, "identity.json"), receipt, 0600); err != nil {
		return nil, err
	}
	sa, free, err := SecurityAttributes(true)
	if err != nil {
		return nil, err
	}
	defer free()
	var outR, outW, errR, errW syscall.Handle
	if err = syscall.CreatePipe(&outR, &outW, sa, 0); err != nil {
		return nil, err
	}
	handles := []syscall.Handle{outR, outW}
	defer func() {
		for _, h := range handles {
			if h != 0 {
				syscall.CloseHandle(h)
			}
		}
	}()
	if err = syscall.CreatePipe(&errR, &errW, sa, 0); err != nil {
		return nil, err
	}
	handles = append(handles, errR, errW)
	if err = syscall.SetHandleInformation(outR, 1, 0); err != nil {
		return nil, err
	}
	if err = syscall.SetHandleInformation(errR, 1, 0); err != nil {
		return nil, err
	}
	null, err := syscall.CreateFile(W("NUL"), syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, sa, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, err
	}
	handles = append(handles, null)
	handleList := []syscall.Handle{null, outW, errW}
	var attrSize uintptr
	initialize := Kernel.NewProc("InitializeProcThreadAttributeList")
	initialize.Call(0, 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	if attrSize == 0 || attrSize > 65536 {
		return nil, errors.New("Invalid process attribute list size.")
	}
	attrMemory := make([]byte, int(attrSize))
	attrs := uintptr(unsafe.Pointer(&attrMemory[0]))
	r, _, e := initialize.Call(attrs, 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	if err = WinError("Initialize child handle allowlist", r, e); err != nil {
		return nil, err
	}
	defer Kernel.NewProc("DeleteProcThreadAttributeList").Call(attrs)
	r, _, e = Kernel.NewProc("UpdateProcThreadAttribute").Call(attrs, 0, 0x00020002, uintptr(unsafe.Pointer(&handleList[0])), uintptr(len(handleList))*unsafe.Sizeof(handleList[0]), 0, 0)
	if err = WinError("Restrict child inherited handles", r, e); err != nil {
		return nil, err
	}
	hJob, _, e := Kernel.NewProc("CreateJobObjectW").Call(0, 0)
	if hJob == 0 {
		return nil, WinError("Create owned process Job Object", hJob, e)
	}
	jobKept := false
	defer func() {
		if !jobKept {
			syscall.CloseHandle(syscall.Handle(hJob))
		}
	}()
	limits := extendedJobLimit{}
	limits.Basic.Flags = 0x00002000
	r, _, e = Kernel.NewProc("SetInformationJobObject").Call(hJob, 9, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
	if err = WinError("Enable kill-on-close process tree", r, e); err != nil {
		return nil, err
	}
	si := startInfoEx{Startup: syscall.StartupInfo{Cb: uint32(unsafe.Sizeof(startInfoEx{})), Flags: 0x00000100 | 1, ShowWindow: 0, StdInput: null, StdOutput: outW, StdErr: errW}, Attributes: attrs}
	args := []string{job.Run.Program, "-NoLogo", "-NoProfile", "-NonInteractive", "-File", entry}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = syscall.EscapeArg(a)
	}
	commandline, err := syscall.UTF16FromString(strings.Join(quoted, " "))
	if err != nil {
		return nil, err
	}
	var info syscall.ProcessInformation
	err = syscall.CreateProcess(W(job.Run.Program), &commandline[0], nil, nil, true, 0x00000004|0x00080000|0x08000000, nil, W(directory), &si.Startup, &info)
	runtime.KeepAlive(handleList)
	runtime.KeepAlive(attrMemory)
	runtime.KeepAlive(commandline)
	if err != nil {
		return nil, fmt.Errorf("Create suspended PowerShell child: %w", err)
	}
	processKept := false
	defer func() {
		syscall.CloseHandle(info.Thread)
		if !processKept {
			Kernel.NewProc("TerminateProcess").Call(uintptr(info.Process), 125)
			Kernel.NewProc("WaitForSingleObject").Call(uintptr(info.Process), 3000)
			syscall.CloseHandle(info.Process)
		}
	}()
	r, _, e = Kernel.NewProc("AssignProcessToJobObject").Call(hJob, uintptr(info.Process))
	if err = WinError("Assign suspended child to owned Job Object", r, e); err != nil {
		return nil, err
	}
	resume := func() error {
		value, _, failure := Kernel.NewProc("ResumeThread").Call(uintptr(info.Thread))
		if value == 0xffffffff {
			return fmt.Errorf("Resume approved PowerShell: %w", failure)
		}
		return nil
	}
	if authorize != nil {
		err = authorize(info.ProcessId, resume)
	} else {
		err = resume()
	}
	if err != nil {
		return nil, err
	}

	// Close parent copies of writers before waiting for EOF. Only the reader ends
	// are transferred into Child; the restricted child inherits no Job handle.
	syscall.CloseHandle(outW)
	handles[1] = 0
	syscall.CloseHandle(errW)
	handles[3] = 0
	syscall.CloseHandle(null)
	handles[4] = 0
	child = &Child{job: syscall.Handle(hJob), process: info.Process, PID: info.ProcessId, stdout: os.NewFile(uintptr(outR), "stdout"), stderr: os.NewFile(uintptr(errR), "stderr"), out: core.NewCaptureWriter(core.MaxStreamBytes), errs: core.NewCaptureWriter(core.MaxStreamBytes), work: work}
	handles[0] = 0
	handles[2] = 0
	child.readers.Add(2)
	go func() {
		defer child.readers.Done()
		if _, err := io.Copy(child.out, child.stdout); err != nil {
			child.mu.Lock()
			child.readErrors = append(child.readErrors, "stdout: "+err.Error())
			child.mu.Unlock()
		}
	}()
	go func() {
		defer child.readers.Done()
		if _, err := io.Copy(child.errs, child.stderr); err != nil {
			child.mu.Lock()
			child.readErrors = append(child.readErrors, "stderr: "+err.Error())
			child.mu.Unlock()
		}
	}()
	keep = true
	jobKept = true
	processKept = true
	return child, nil
}
