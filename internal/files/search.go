package files

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	maxSearchFileBytes  = 2 << 20 // 2 MiB per file cap for content search
	maxSearchLineChars  = 240
	defaultSearchLimits = 50
	maxSearchLimits     = 200
)

type SearchOptions struct {
	Dir           string `json:"dir,omitempty"`
	Query         string `json:"query"`
	Regex         bool   `json:"regex,omitempty"`
	CaseSensitive bool   `json:"case_sensitive,omitempty"`
	Ext           string `json:"ext,omitempty"`
	Recursive     *bool  `json:"recursive,omitempty"` // nil/true = recursive; false = only direct files in Dir
	MaxMatches    int    `json:"max_matches,omitempty"`
}

type SearchMatch struct {
	Path        string    `json:"path"`
	LineNumber  int       `json:"line_number"`
	Line        string    `json:"line"`
	SizeBytes   int64     `json:"size_bytes"`
	ContentType string    `json:"content_type,omitempty"`
	ModifiedAt  time.Time `json:"modified_at"`
}

type SearchResult struct {
	Matches       []SearchMatch `json:"matches"`
	FilesSearched int           `json:"files_searched"`
	FilesMatched  int           `json:"files_matched"`
	TotalMatches  int           `json:"total_matches"`
	Truncated     bool          `json:"truncated,omitempty"`
}

type FileStat struct {
	Entry      FileEntry `json:"entry"`
	LineCount  int       `json:"line_count,omitempty"`
	FileCount  int       `json:"file_count,omitempty"`
	DirCount   int       `json:"dir_count,omitempty"`
	TotalBytes int64     `json:"total_bytes,omitempty"`
}

func isTextLikeMIME(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if strings.HasPrefix(ct, "text/") {
		return true
	}
	return strings.Contains(ct, "json") ||
		strings.Contains(ct, "xml") ||
		strings.Contains(ct, "yaml") ||
		strings.Contains(ct, "javascript") ||
		strings.Contains(ct, "svg")
}

func parseExtFilter(raw string) map[string]bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	out := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		e := strings.ToLower(strings.TrimSpace(part))
		if e == "" {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		out[e] = true
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SearchContent performs a bounded, os.Root-confined grep/regex search across mounted text files.
func (s *Sandbox) SearchContent(actor ActorContext, opts SearchOptions) (SearchResult, error) {
	if !s.cfg.AllowRead {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "search", RelativePath: opts.Dir, Outcome: "deny", Error: ErrPermissionDenied.Error()})
		return SearchResult{}, ErrPermissionDenied
	}
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return SearchResult{}, fmt.Errorf("search query is required")
	}
	relDir, err := SanitizeRelPath(opts.Dir)
	if err != nil {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "search", RelativePath: opts.Dir, Outcome: "deny", Error: err.Error()})
		return SearchResult{}, err
	}

	var matcher func(line string) bool
	if opts.Regex {
		pat := query
		if !opts.CaseSensitive {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return SearchResult{}, fmt.Errorf("invalid regex %q: %w", query, err)
		}
		matcher = re.MatchString
	} else if opts.CaseSensitive {
		matcher = func(line string) bool { return strings.Contains(line, query) }
	} else {
		needle := strings.ToLower(query)
		matcher = func(line string) bool { return strings.Contains(strings.ToLower(line), needle) }
	}

	maxMatches := opts.MaxMatches
	if maxMatches <= 0 {
		maxMatches = defaultSearchLimits
	}
	if maxMatches > maxSearchLimits {
		maxMatches = maxSearchLimits
	}
	recursive := opts.Recursive == nil || *opts.Recursive
	extFilter := parseExtFilter(opts.Ext)

	res := SearchResult{Matches: []SearchMatch{}}

	searchFile := func(m *sandboxMount, innerRel string, info fs.FileInfo) error {
		if res.Truncated {
			return fs.SkipAll
		}
		if info.Size() > maxSearchFileBytes {
			return nil
		}
		if extFilter != nil {
			ext := strings.ToLower(filepath.Ext(info.Name()))
			if !extFilter[ext] {
				return nil
			}
		}
		ct, ok, derr := s.detectFileMIMEInRoot(m.root, innerRel)
		if derr != nil || !ok || !isTextLikeMIME(ct) {
			return nil
		}
		f, oerr := m.root.Open(innerRel)
		if oerr != nil {
			return nil
		}
		defer f.Close()

		data, rerr := io.ReadAll(io.LimitReader(f, maxSearchFileBytes))
		if rerr != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		res.FilesSearched++

		extPath := s.externalPath(m, innerRel)
		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
		lineNo := 0
		matchedThisFile := false
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			if !matcher(line) {
				continue
			}
			if !matchedThisFile {
				matchedThisFile = true
				res.FilesMatched++
			}
			res.TotalMatches++
			if len(res.Matches) >= maxMatches {
				res.Truncated = true
				return fs.SkipAll
			}
			trimmedLine := strings.TrimRight(line, "\r\n")
			if len(trimmedLine) > maxSearchLineChars {
				trimmedLine = trimmedLine[:maxSearchLineChars] + "…"
			}
			res.Matches = append(res.Matches, SearchMatch{
				Path:        extPath,
				LineNumber:  lineNo,
				Line:        trimmedLine,
				SizeBytes:   info.Size(),
				ContentType: ct,
				ModifiedAt:  info.ModTime().UTC(),
			})
		}
		return nil
	}

	walkMount := func(m *sandboxMount, startRel string) {
		if !recursive {
			entries, derr := fs.ReadDir(m.root.FS(), startRel)
			if derr != nil {
				return
			}
			for _, d := range entries {
				if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
					continue
				}
				info, ierr := d.Info()
				if ierr != nil {
					continue
				}
				child := d.Name()
				if startRel != "." {
					child = filepath.ToSlash(filepath.Join(startRel, d.Name()))
				}
				if err := searchFile(m, child, info); err == fs.SkipAll {
					return
				}
			}
			return
		}

		_ = fs.WalkDir(m.root.FS(), startRel, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			return searchFile(m, p, info)
		})
	}

	if s.multiMount && relDir == "." {
		for i := range s.mounts {
			if res.Truncated {
				break
			}
			walkMount(&s.mounts[i], ".")
		}
	} else {
		m, innerRel, rerr := s.resolveMountPath(relDir)
		if rerr != nil {
			return SearchResult{}, rerr
		}
		// Allow searching either a single file or a directory!
		info, serr := m.root.Stat(innerRel)
		if serr != nil {
			return SearchResult{}, serr
		}
		if !info.IsDir() {
			_ = searchFile(m, innerRel, info)
		} else {
			walkMount(m, innerRel)
		}
	}

	_ = s.audit.Record(AuditEntry{
		ActorUserID:    actor.UserID,
		ConnectorID:    actor.ConnectorID,
		ConversationID: actor.ConversationID,
		ToolName:       actor.ToolName,
		Operation:      "search",
		RelativePath:   relDir,
		Outcome:        "allow",
	})
	return res, nil
}

// Stat returns metadata and size details for a file or directory (including recursive file count & total bytes for dirs).
func (s *Sandbox) Stat(actor ActorContext, rawRel string) (FileStat, error) {
	if !s.cfg.AllowRead {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "stat", RelativePath: rawRel, Outcome: "deny", Error: ErrPermissionDenied.Error()})
		return FileStat{}, ErrPermissionDenied
	}
	rel, err := SanitizeRelPath(rawRel)
	if err != nil {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "stat", RelativePath: rawRel, Outcome: "deny", Error: err.Error()})
		return FileStat{}, err
	}

	summarizeDir := func(m *sandboxMount, startRel string) (fileCount, dirCount int, totalBytes int64) {
		_ = fs.WalkDir(m.root.FS(), startRel, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || p == startRel {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				dirCount++
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			if _, ok, derr := s.detectFileMIMEInRoot(m.root, p); derr != nil || !ok {
				return nil
			}
			fileCount++
			totalBytes += info.Size()
			return nil
		})
		return
	}

	if s.multiMount && rel == "." {
		var totalFiles, totalDirs int
		var totalBytes int64
		for i := range s.mounts {
			fc, dc, tb := summarizeDir(&s.mounts[i], ".")
			totalFiles += fc
			totalDirs += dc + 1
			totalBytes += tb
		}
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, ConversationID: actor.ConversationID, ToolName: actor.ToolName, Operation: "stat", RelativePath: ".", Outcome: "allow"})
		return FileStat{
			Entry: FileEntry{
				ID:    fileIDForRel("."),
				Name:  ".",
				Path:  ".",
				IsDir: true,
			},
			FileCount:  totalFiles,
			DirCount:   totalDirs,
			TotalBytes: totalBytes,
		}, nil
	}

	m, innerRel, err := s.resolveMountPath(rel)
	if err != nil {
		return FileStat{}, err
	}
	info, err := m.root.Stat(innerRel)
	if err != nil {
		return FileStat{}, err
	}
	extPath := s.externalPath(m, innerRel)
	if info.IsDir() {
		fc, dc, tb := summarizeDir(m, innerRel)
		name := info.Name()
		if innerRel == "." && m.label != "" {
			name = m.label
		}
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, ConversationID: actor.ConversationID, ToolName: actor.ToolName, Operation: "stat", RelativePath: extPath, Outcome: "allow"})
		return FileStat{
			Entry: FileEntry{
				ID:         fileIDForRel(extPath),
				Name:       name,
				Path:       extPath,
				IsDir:      true,
				ModifiedAt: info.ModTime().UTC(),
			},
			FileCount:  fc,
			DirCount:   dc,
			TotalBytes: tb,
		}, nil
	}

	if err := s.checkRegularNoHardLink(info); err != nil {
		return FileStat{}, err
	}
	ct, ok, err := s.detectFileMIMEInRoot(m.root, innerRel)
	if err != nil {
		return FileStat{}, err
	}
	if !ok {
		return FileStat{}, ErrDisallowedType
	}
	lineCount := 0
	if isTextLikeMIME(ct) && info.Size() <= maxSearchFileBytes {
		if f, oerr := m.root.Open(innerRel); oerr == nil {
			if data, rerr := io.ReadAll(io.LimitReader(f, maxSearchFileBytes)); rerr == nil && bytes.IndexByte(data, 0) < 0 {
				lineCount = bytes.Count(data, []byte("\n"))
				if len(data) > 0 && data[len(data)-1] != '\n' {
					lineCount++
				}
			}
			_ = f.Close()
		}
	}
	_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, ConversationID: actor.ConversationID, ToolName: actor.ToolName, Operation: "stat", RelativePath: extPath, Outcome: "allow"})
	return FileStat{
		Entry: FileEntry{
			ID:          fileIDForRel(extPath),
			Name:        info.Name(),
			Path:        extPath,
			IsDir:       false,
			SizeBytes:   info.Size(),
			ContentType: ct,
			ModifiedAt:  info.ModTime().UTC(),
		},
		LineCount: lineCount,
	}, nil
}
