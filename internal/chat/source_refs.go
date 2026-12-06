package chat

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

type sourceRef struct {
	Title string
	URL   string
	Path  string
}

var (
	searchResultRef = regexp.MustCompile(`(?m)^\d+\. \*\*(.+?)\*\*\s*\n\s*URL: (https?://\S+)`)
	docResultRef    = regexp.MustCompile(`(?m)^\d+\. \*\*([^*]+)\*\*`)
	urlLineRef      = regexp.MustCompile(`(?m)^\s*URL: (https?://\S+)`)
)

func sourceRefsFromTool(serverID, toolName string, args map[string]any, output string) []sourceRef {
	var refs []sourceRef
	if serverID == BuiltinServerID && toolName == BuiltinToolDocsSearch {
		if path, _ := args["path"].(string); strings.TrimSpace(path) != "" {
			refs = append(refs, sourceRef{Path: strings.TrimSpace(path)})
		} else {
			for _, hit := range docResultRef.FindAllStringSubmatch(output, 10) {
				path := strings.TrimSpace(strings.SplitN(hit[1], " — ", 2)[0])
				if path != "" {
					refs = append(refs, sourceRef{Path: path})
				}
			}
		}
		return refs
	}
	if serverID == "lma_files" && toolName == "read" {
		if path, _ := args["file"].(string); strings.TrimSpace(path) != "" {
			return []sourceRef{{Path: strings.TrimSpace(path)}}
		}
	}
	if serverID == OpenCodeServerID && toolName == "read_file" {
		if path, _ := args["rel_path"].(string); strings.TrimSpace(path) != "" {
			return []sourceRef{{Path: strings.TrimSpace(path)}}
		}
	}
	if serverID == BuiltinServerID && toolName == BuiltinToolWebSearch {
		for _, hit := range searchResultRef.FindAllStringSubmatch(output, 10) {
			refs = append(refs, sourceRef{Title: strings.TrimSpace(hit[1]), URL: hit[2]})
		}
	}
	// URL lines are also used by web_fetch and by some external research tools.
	for _, hit := range urlLineRef.FindAllStringSubmatch(output, 10) {
		refs = append(refs, sourceRef{URL: hit[1]})
	}
	return refs
}

func appendSources(content string, refs []sourceRef) string {
	if strings.TrimSpace(content) == "" || len(refs) == 0 {
		return content
	}
	seen := make(map[string]bool)
	var lines []string
	for _, ref := range refs {
		if len(lines) >= 12 {
			break
		}
		if ref.URL != "" {
			u, err := url.Parse(ref.URL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				continue
			}
			key := u.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			title := strings.TrimSpace(ref.Title)
			if title == "" {
				title = u.Host
			}
			title = strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ").Replace(title)
			lines = append(lines, fmt.Sprintf("- [%s](%s)", title, key))
			continue
		}
		path := strings.TrimSpace(ref.Path)
		if path == "" || seen["path:"+path] {
			continue
		}
		seen["path:"+path] = true
		lines = append(lines, "- `"+strings.ReplaceAll(path, "`", "")+"`")
	}
	if len(lines) == 0 {
		return content
	}
	return content + "\n\n### Sources\n\n" + strings.Join(lines, "\n")
}
