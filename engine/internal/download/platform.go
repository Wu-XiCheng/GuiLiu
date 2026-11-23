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

// openFile hands the file to the system's default handler for its type.
func openFile(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// rundll32 resolves the shell's association; `start` would need a shell.
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}
