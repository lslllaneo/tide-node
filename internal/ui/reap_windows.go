//go:build windows

package ui

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// terminateOtherTideNodeProcesses forcefully terminates any OTHER running process with the same
// executable basename as the current process (e.g. a zombie tide-node.exe stuck after WM_ENDSESSION
// holding MyGo's single-instance file lock). Never touches the current process PID.
func terminateOtherTideNodeProcesses() int {
	selfPID := uint32(os.Getpid())
	exePath, err := os.Executable()
	if err != nil {
		return 0
	}
	targetName := strings.ToLower(filepath.Base(exePath))
	if targetName == "" {
		return 0
	}

	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return 0
	}

	killed := 0
	for {
		pid := entry.ProcessID
		if pid != selfPID && pid != 0 {
			name := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
			if name == targetName {
				if h, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid); openErr == nil {
					if windows.TerminateProcess(h, 0) == nil {
						killed++
					}
					_ = windows.CloseHandle(h)
				}
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return killed
}
