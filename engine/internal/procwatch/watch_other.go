//go:build !windows

package procwatch

import (
	"syscall"
	"time"
)

// Watch polls pid every 2 seconds and calls onExit once it is gone.
func Watch(pid int, onExit func()) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for range t.C {
		if syscall.Kill(pid, 0) != nil {
			onExit()
			return
		}
	}
}
