//go:build windows

package files

import "io/fs"

func checkPlatformHardLink(_ fs.FileInfo) error {
	return nil
}
