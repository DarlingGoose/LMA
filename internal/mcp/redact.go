package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

const (
	MaxServerNameBytes = 128
	MaxToolNameBytes   = 128
	MaxToolDescBytes   = 2048
	MaxErrorBytes      = 1024
)

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)\b(api[_-]?key|secret|token|password|passwd|authorization)\s*[:=]\s*["']?([^\s"',;}{]{4,})["']?`),
	regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{16,}|AKIA[0-9A-Z]{16})\b`),
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
}

// SanitizeText removes control characters (except newline/tab) and truncates
// text to maxBytes while preserving valid UTF-8.
func SanitizeText(s string, maxBytes int) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' || (!unicode.IsControl(r) && r != 0x7f) {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if maxBytes > 0 && len(out) > maxBytes {
		out = truncateUTF8(out, maxBytes)
	}
	return out
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Back off from maxBytes to a valid rune boundary.
	n := maxBytes
	for n > 0 && (s[n]&0xc0) == 0x80 {
		n--
	}
	return s[:n]
}

// RedactSecrets replaces known secret patterns and any explicit secret values
// (such as configured environment variable values) with "[REDACTED]".
func RedactSecrets(s string, extraSecrets []string) string {
	if s == "" {
		return s
	}
	out := s
	for _, sec := range extraSecrets {
		if len(sec) >= 4 {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	// Bearer token pattern preserves the "Bearer " prefix.
	out = secretPatterns[0].ReplaceAllString(out, "${1}[REDACTED]")
	// Key=value patterns preserve the key name.
	out = secretPatterns[1].ReplaceAllString(out, "${1}=[REDACTED]")
	// Known token prefixes and PEM blocks are fully replaced.
	out = secretPatterns[2].ReplaceAllString(out, "[REDACTED]")
	out = secretPatterns[3].ReplaceAllString(out, "[REDACTED_PRIVATE_KEY]")
	return out
}

// RedactValue recursively redacts strings inside decoded JSON-compatible structures.
func RedactValue(v any, extraSecrets []string) any {
	switch x := v.(type) {
	case string:
		return RedactSecrets(x, extraSecrets)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = RedactValue(item, extraSecrets)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			lower := strings.ToLower(k)
			if strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "token") || strings.Contains(lower, "api_key") || strings.Contains(lower, "apikey") {
				if _, isStr := val.(string); isStr {
					out[k] = "[REDACTED]"
					continue
				}
			}
			out[k] = RedactValue(val, extraSecrets)
		}
		return out
	default:
		return v
	}
}

// ComputeSchemaHash produces a deterministic SHA-256 hex digest of a tool's
// canonicalized input and output JSON schemas so schema drift is reliably detected.
func ComputeSchemaHash(inputSchema, outputSchema json.RawMessage) string {
	canon := func(raw json.RawMessage) []byte {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed == "null" {
			return []byte("{}")
		}
		var v any
		if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
			return []byte(trimmed)
		}
		b, err := json.Marshal(v)
		if err != nil {
			return []byte(trimmed)
		}
		return b
	}
	h := sha256.New()
	h.Write(canon(inputSchema))
	h.Write([]byte{'\n'})
	h.Write(canon(outputSchema))
	return hex.EncodeToString(h.Sum(nil))
}
