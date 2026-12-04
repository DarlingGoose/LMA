//go:build !unix && !windows

package connector

func probeDiskFreeBytes(string) (int64, bool) { return 0, false }

func probeMemoryBytes() (int64, int64, bool) { return 0, 0, false }
