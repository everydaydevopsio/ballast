//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Start suspended so the installer cannot spawn descendants before it enters
// the job. Closing the job terminates descendants left after normal exit.
func runMCPProcess(command *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create installer job: %w", err)
	}
	var mu sync.Mutex
	defer func() {
		mu.Lock()
		_ = windows.CloseHandle(job)
		mu.Unlock()
	}()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return fmt.Errorf("configure installer job: %w", err)
	}
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	// Preserve providerCommand's CmdLine for .cmd/.bat launchers.
	command.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	command.Cancel = func() error {
		mu.Lock()
		defer mu.Unlock()
		if command.Process == nil {
			return nil
		}
		if err := windows.TerminateJobObject(job, 1); err != nil {
			return fmt.Errorf("terminate installer job: %w", err)
		}
		return nil
	}
	mu.Lock()
	if err := command.Start(); err != nil {
		mu.Unlock()
		return err
	}
	if err := assignSuspendedMCPProcess(job, uint32(command.Process.Pid)); err != nil {
		_ = command.Process.Kill()
		mu.Unlock()
		_ = command.Wait()
		return fmt.Errorf("contain installer before launch: %w", err)
	}
	mu.Unlock()
	return command.Wait()
}

func assignSuspendedMCPProcess(job windows.Handle, pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return err
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		_, resumeErr := windows.ResumeThread(thread)
		_ = windows.CloseHandle(thread)
		return resumeErr
	}
	return fmt.Errorf("installer primary thread not found: %w", err)
}
