package download

import (
	"os/exec"
	"runtime"
)

// revealFile opens the file manager with the file selected.
// Best effort: a failure here must never fail a completed download.
func revealFile(path string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("explorer.exe", "/select,"+path).Start()
	case "darwin":
		_ = exec.Command("open", "-R", path).Start()
	default:
		_ = exec.Command("xdg-open", path).Start()
	}
}
