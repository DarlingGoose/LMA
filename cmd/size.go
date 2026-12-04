package cmd

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ParseHumanBytes parses a human-readable byte size such as "512MB", "2GB",
// "1.5 GiB", "100M", "500KB", or a raw integer byte count.
func ParseHumanBytes(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("size cannot be empty")
	}
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, ",", "")

	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("invalid size %q (examples: 512MB, 2GB, 25MB)", raw)
	}
	numStr := s[:i]
	unit := strings.ToUpper(strings.TrimSpace(s[i:]))

	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, fmt.Errorf("size must be a positive number (got %q)", raw)
	}

	var mult float64
	switch unit {
	case "", "B":
		mult = 1
	case "K", "KB", "KIB":
		mult = 1024
	case "M", "MB", "MIB":
		mult = 1024 * 1024
	case "G", "GB", "GIB":
		mult = 1024 * 1024 * 1024
	case "T", "TB", "TIB":
		mult = 1024 * 1024 * 1024 * 1024
	default:
		return 0, fmt.Errorf("unknown size unit %q (use KB, MB, GB, or TB)", unit)
	}

	bytes := val * mult
	if bytes > math.MaxInt64 {
		return 0, fmt.Errorf("size %q overflows int64", raw)
	}
	return int64(math.Round(bytes)), nil
}

// FormatHumanBytes formats a byte count into a clean human-readable string.
func FormatHumanBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	val := float64(n)
	for _, u := range units {
		val /= 1024
		if val < 1024 || u == "TB" {
			if val == math.Trunc(val) {
				return fmt.Sprintf("%.0f %s", val, u)
			}
			return fmt.Sprintf("%.1f %s", val, u)
		}
	}
	return fmt.Sprintf("%d B", n)
}

// expandUserPath expands a leading "~" to the user's home directory and converts
// relative paths into clean absolute paths.
func expandUserPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}
	return filepath.Abs(p)
}
