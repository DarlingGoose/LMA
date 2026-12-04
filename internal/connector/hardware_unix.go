//go:build unix

package connector

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func probeDiskFreeBytes(path string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

func probeMemoryBytes() (total, avail int64, ok bool) {
	if runtime.GOOS != "linux" {
		return 0, 0, false
	}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	var totalKB, availKB int64
	var gotTotal, gotAvail bool
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				totalKB = v
				gotTotal = true
			}
		case "MemAvailable:":
			if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				availKB = v
				gotAvail = true
			}
		}
		if gotTotal && gotAvail {
			return totalKB * 1024, availKB * 1024, true
		}
	}
	return 0, 0, false
}
