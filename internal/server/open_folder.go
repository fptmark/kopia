package server

import (
	"os/exec"
	"runtime"

	"github.com/pkg/errors"
)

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

	if err := cmd.Start(); err != nil {
		return errors.Wrap(err, "unable to open the folder")
	}

	// the file manager outlives this request; reap it when it ends
	go func() { _ = cmd.Wait() }()

	return nil
}
