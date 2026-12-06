//go:build windows

package selfupdate

import (
	"fmt"
	"os"
	"os/exec"
)

// RestartCurrentProcess launches the updated binary with the same arguments
// and inherited stdio, then returns nil so the old process exits cleanly.
func RestartCurrentProcess() error {
	exe, err := ResolveExecutablePath()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start updated %s: %w", exe, err)
	}
	return nil
}
