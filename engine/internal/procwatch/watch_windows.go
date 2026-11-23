//go:build windows

// Package procwatch exits the sidecar when the desktop shell dies, so a crashed
// UI never leaves an orphaned engine process behind.
package procwatch

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	modkernel32            = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess        = modkernel32.NewProc("OpenProcess")
	procGetExitCodeProcess = modkernel32.NewProc("GetExitCodeProcess")
	procCloseHandle        = modkernel32.NewProc("CloseHandle")
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
)

// Watch polls pid every 2 seconds and calls onExit once it is gone.
func Watch(pid int, onExit func()) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for range t.C {
		if !processAlive(pid) {
			onExit()
			return
		}
	}
}

func processAlive(pid int) bool {
	h, _, _ := procOpenProcess.Call(uintptr(processQueryLimitedInformation), 0, uintptr(pid))
	if h == 0 {
		// Access denied still means the process exists.
		return true
	}
	defer procCloseHandle.Call(h)
	var code uint32
	r, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	if r == 0 {
		return false
	}
	return code == stillActive
}
