package download

import (
	"log"
	"os/exec"
	"runtime"
	"time"
)

// PowerState is the pending "when everything is done" action, if any.
type PowerState struct {
	Action  string `json:"action"`
	Seconds int    `json:"seconds"`
}

// powerDelay leaves a window to change your mind after the last task finishes.
const powerDelay = 60 * time.Second

func systemShutdown() error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("shutdown", "/s", "/t", "0").Run()
	case "darwin":
		return exec.Command("osascript", "-e", `tell application "System Events" to shut down`).Run()
	default:
		return exec.Command("systemctl", "poweroff").Run()
	}
}

func systemSleep() error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32.exe", "powrprof.dll,SetSuspendState", "0,1,0").Run()
	case "darwin":
		return exec.Command("pmset", "sleepnow").Run()
	default:
		return exec.Command("systemctl", "suspend").Run()
	}
}

// systemCancelShutdown aborts a shutdown that the OS itself is counting down.
// Our own timer never reaches the OS before firing, so this is a safety net.
func systemCancelShutdown() error {
	if runtime.GOOS == "windows" {
		return exec.Command("shutdown", "/a").Run()
	}
	return nil
}

// checkAllDone arms the delayed power action once nothing is left running.
// Paused and failed jobs count as unfinished: the user still has work to do.
func (m *Manager) checkAllDone() {
	action := m.settings.Get().AfterAllDone
	if action != "shutdown" && action != "sleep" {
		return
	}

	m.mu.RLock()
	done, pending := 0, 0
	for _, j := range m.jobs {
		j.mu.RLock()
		st := j.status
		j.mu.RUnlock()
		switch st {
		case StatusCompleted:
			done++
		case StatusCanceled:
			// Cancelled work is not waiting for anything.
		default:
			pending++
		}
	}
	m.mu.RUnlock()

	if pending == 0 && done > 0 {
		m.armPower(action)
	}
}

func (m *Manager) armPower(action string) {
	m.powerMu.Lock()
	if m.powerTimer != nil {
		m.powerMu.Unlock()
		return
	}
	m.powerAction = action
	m.powerAt = time.Now().Add(powerDelay)
	m.powerTimer = time.AfterFunc(powerDelay, m.runPower)
	m.powerMu.Unlock()

	log.Printf("guiliu: every task finished, %s in %s", action, powerDelay)
	m.notify()
}

func (m *Manager) runPower() {
	m.powerMu.Lock()
	action := m.powerAction
	m.powerAction = ""
	m.powerAt = time.Time{}
	m.powerTimer = nil
	m.powerMu.Unlock()

	if action == "" {
		return
	}
	var err error
	switch action {
	case "shutdown":
		err = systemShutdown()
	case "sleep":
		err = systemSleep()
	}
	if err != nil {
		log.Printf("guiliu: %s failed: %v", action, err)
	} else {
		log.Printf("guiliu: %s issued", action)
	}
	m.notify()
}

// CancelPower stops a pending shutdown or sleep.
func (m *Manager) CancelPower() bool {
	m.powerMu.Lock()
	timer := m.powerTimer
	action := m.powerAction
	m.powerTimer = nil
	m.powerAction = ""
	m.powerAt = time.Time{}
	m.powerMu.Unlock()

	if timer == nil {
		return false
	}
	timer.Stop()
	if action == "shutdown" {
		_ = systemCancelShutdown()
	}
	m.notify()
	return true
}

// PowerState reports the pending action and how long is left on its timer.
func (m *Manager) PowerState() PowerState {
	m.powerMu.Lock()
	defer m.powerMu.Unlock()
	if m.powerAction == "" {
		return PowerState{}
	}
	left := int(time.Until(m.powerAt).Seconds())
	if left < 0 {
		left = 0
	}
	return PowerState{Action: m.powerAction, Seconds: left}
}
