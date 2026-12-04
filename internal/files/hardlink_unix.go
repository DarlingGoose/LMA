//go:build !windows

package files

import (
	"io/fs"
	"syscall"
)

func checkPlatformHardLink(info fs.FileInfo) error {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return ErrHardLinkRejected
	}
	return nil
}
