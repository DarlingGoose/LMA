package reliability

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// SanitizeSourceURL validates and normalizes an external source URL.
// Only http and https URLs with a non-empty host, no embedded credentials,
// and no control characters are accepted.
func SanitizeSourceURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	if u.Host == "" || u.User != nil {
		return "", false
	}
	u.Scheme = scheme
	return u.String(), true
}

// SanitizeSourcePath removes control characters and markdown-breaking backticks
// from a local or repository path for safe rendering.
func SanitizeSourcePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		if unicode.IsControl(r) || r == '`' {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func sanitizeTitle(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		switch r {
		case '[', ']', '(', ')':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	out, _ = TruncateUTF8(out, 200)
	return out
}

// RenderValidatedSources appends a sanitized Markdown Sources section derived
// strictly from validated evidence IDs present in ledger.
//
// Invalid/fabricated IDs are ignored, malicious links are dropped, duplicates
// are collapsed, and search snippets remain explicitly labeled as snippets
// rather than full verified documents.
func RenderValidatedSources(content string, citedIDs []string, ledger *EvidenceLedger) string {
	if strings.TrimSpace(content) == "" || ledger == nil || len(citedIDs) == 0 {
		return content
	}
	validIDs, _ := ledger.ValidateReferenceIDs(citedIDs)
	if len(validIDs) == 0 {
		return content
	}

	seen := make(map[string]bool)
	var lines []string
	for _, id := range validIDs {
		if len(lines) >= 12 {
			break
		}
		item, ok := ledger.Get(id)
		if !ok {
			continue
		}
		kindSuffix := ""
		if item.Kind == EvidenceKindSearchSnippet {
			kindSuffix = " _(search snippet)_"
		} else if item.Kind == EvidenceKindUserAssertion {
			kindSuffix = " _(caller reference)_"
		}

		if item.SourceURI != "" {
			safeURL, ok := SanitizeSourceURL(item.SourceURI)
			if !ok {
				continue
			}
			key := "url:" + safeURL
			if seen[key] {
				continue
			}
			seen[key] = true
			title := item.Title
			if title == "" {
				if u, err := url.Parse(safeURL); err == nil && u.Host != "" {
					title = u.Host
				} else {
					title = safeURL
				}
			}
			lines = append(lines, fmt.Sprintf("- [%s] [%s](%s)%s", item.ID, title, safeURL, kindSuffix))
			continue
		}

		if item.SourcePath != "" {
			safePath := SanitizeSourcePath(item.SourcePath)
			if safePath == "" {
				continue
			}
			key := "path:" + safePath
			if seen[key] {
				continue
			}
			seen[key] = true
			lines = append(lines, fmt.Sprintf("- [%s] `%s`%s", item.ID, safePath, kindSuffix))
			continue
		}

		if item.Title != "" {
			key := "id:" + item.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			lines = append(lines, fmt.Sprintf("- [%s] %s%s", item.ID, item.Title, kindSuffix))
		}
	}

	if len(lines) == 0 {
		return content
	}
	return content + "\n\n### Sources\n\n" + strings.Join(lines, "\n")
}
