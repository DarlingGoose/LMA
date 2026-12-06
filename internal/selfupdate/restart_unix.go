//go:build !windows

package selfupdate

import (
	"fmt"
	"os"
	"syscall"
)

// RestartCurrentProcess replaces the running process image in-place with the
// updated binary using the exact same argv and environment.
func RestartCurrentProcess() error {
	exe, err := ResolveExecutablePath()
	if err != nil {
		return err
	}
	if err := syscall.Exec(exe, os.Args, os.Environ()); err != nil {
		return fmt.Errorf("exec %s: %w", exe, err)
	}
	return nil
}
