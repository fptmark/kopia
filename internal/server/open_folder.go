package server

import (
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/pkg/errors"
)

// startDetached runs a command that outlives the request (a file manager, a document viewer) and reaps it when it ends.
func startDetached(cmd *exec.Cmd, what string) error {
	if err := cmd.Start(); err != nil {
		return errors.Wrap(err, "unable to "+what)
	}

	go func() { _ = cmd.Wait() }()

	return nil
}

// openFolder shows a folder in the machine's own file manager (Finder, Explorer, ...). It is a variable so tests can
// stand in for it.
//
//nolint:gochecknoglobals
var openFolder = func(path string) error {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("explorer", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}

	return startDetached(cmd, "open the folder")
}

// openFile opens a file in the application the machine has for it, as a double-click would.
//
//nolint:gochecknoglobals
var openFile = func(path string) error {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}

	return startDetached(cmd, "open the file")
}

// revealFile shows a file selected in the file manager. Where there is no way to select it (most Linux desktops), the
// folder holding it is shown.
//
//nolint:gochecknoglobals
var revealFile = func(path string) error {
	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-R", path)
	case "windows":
		cmd = exec.Command("explorer", "/select,"+path)
	default:
		return openFolder(filepath.Dir(path))
	}

	return startDetached(cmd, "show the file")
}
