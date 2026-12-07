package repo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
)

const (
	DefaultMaxInventoryFiles = 500
	DefaultMaxFileReadBytes  = 128 * 1024
	DefaultMaxSearchMatches  = 100
)

// SnapshotMeta distinguishes pinned commits from mutable branches or dirty local trees.
type SnapshotMeta struct {
	Ref        string `json:"ref,omitempty"`
	CommitSHA  string `json:"commit_sha,omitempty"`
	Dirty      bool   `json:"dirty"`
	Pinned     bool   `json:"pinned"`
	RootLabel  string `json:"root_label"`
}

// InventoryEntry is one permitted, non-secret, non-binary repository file.
type InventoryEntry struct {
	Path        string `json:"path"`
	ByteSize    int64  `json:"byte_size"`
	ContentHash string `json:"content_hash"`
}

// InventoryResult records observed files, excluded paths, and truncation state.
// Never asserts full repository inspection when Truncated is true.
type InventoryResult struct {
	Snapshot      SnapshotMeta     `json:"snapshot"`
	Files         []InventoryEntry `json:"files"`
	ExcludedPaths []string         `json:"excluded_paths,omitempty"`
	Truncated     bool             `json:"truncated"`
}

// SearchMatch records a literal/symbol match with exact path, line number, and snippet.
type SearchMatch struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

// SearchResult captures bounded lexical search results.
type SearchResult struct {
	Query     string        `json:"query"`
	Matches   []SearchMatch `json:"matches"`
	Truncated bool          `json:"truncated"`
}

// RangeReadResult captures an exact bounded line-range read with file hash.
type RangeReadResult struct {
	Path        string `json:"path"`
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line"`
	TotalLines  int    `json:"total_lines"`
	ContentHash string `json:"content_hash"`
	Content     string `json:"content"`
	Truncated   bool   `json:"truncated"`
}

// SourceRef is a cited repository reference validated against observed reads.
type SourceRef struct {
	Path            string `json:"path"`
	StartLine       int    `json:"start_line,omitempty"`
	EndLine         int    `json:"end_line,omitempty"`
	ProposedNewPath bool   `json:"proposed_new_path,omitempty"`
}

// IsExcludedPath enforces the documented secret/binary/vendor exclusion policy.
func IsExcludedPath(relPath string) (bool, string) {
	clean := path.Clean(relPath)
	lower := strings.ToLower(clean)
	base := path.Base(lower)

	for _, seg := range strings.Split(lower, "/") {
		switch seg {
		case ".git", "node_modules", "vendor", ".venv", "__pycache__":
			return true, "excluded_directory"
		}
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true, "secret_env_file"
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".sqlite", ".png", ".jpg", ".jpeg", ".gif", ".pdf", ".zip", ".tar", ".gz", ".exe", ".so", ".dll"} {
		if strings.HasSuffix(base, ext) {
			return true, "secret_or_binary_extension"
		}
	}
	if strings.Contains(base, "secret") || strings.Contains(base, "credential") || strings.Contains(base, "id_rsa") {
		return true, "secret_filename"
	}
	return false, ""
}

// SandboxedRepo provides bounded read-only repository intelligence over an
// explicitly granted fs.FS (never implicit host cwd).
type SandboxedRepo struct {
	FS            fs.FS
	Snapshot      SnapshotMeta
	MaxFiles      int
	MaxReadBytes  int
	MaxMatches    int
}

func (r *SandboxedRepo) validateRelPath(p string) (string, error) {
	if strings.TrimSpace(p) == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", "relative repository path required")
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", "path traversal forbidden")
	}
	if excluded, reason := IsExcludedPath(clean); excluded {
		return "", workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("access to %q denied by exclusion policy (%s)", clean, reason))
	}
	return clean, nil
}

// Inventory lists permitted files within the sandboxed repository, recording
// excluded paths and truncation explicitly.
func (r *SandboxedRepo) Inventory(ctx context.Context) (InventoryResult, error) {
	maxFiles := r.MaxFiles
	if maxFiles <= 0 {
		maxFiles = DefaultMaxInventoryFiles
	}
	res := InventoryResult{Snapshot: r.Snapshot}

	err := fs.WalkDir(r.FS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if excluded, _ := IsExcludedPath(p); excluded {
			res.ExcludedPaths = append(res.ExcludedPaths, p)
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if len(res.Files) >= maxFiles {
			res.Truncated = true
			return fs.SkipAll
		}
		data, rerr := fs.ReadFile(r.FS, p)
		if rerr != nil {
			return nil
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			res.ExcludedPaths = append(res.ExcludedPaths, p)
			return nil
		}
		res.Files = append(res.Files, InventoryEntry{
			Path:        p,
			ByteSize:    int64(len(data)),
			ContentHash: workflow.ComputeBytesHash(data),
		})
		return nil
	})
	if err != nil && err != fs.SkipAll {
		return InventoryResult{}, workflow.WrapError(workflow.ErrCodeInternal, "repository inventory failed", err)
	}
	sort.Slice(res.Files, func(i, j int) bool { return res.Files[i].Path < res.Files[j].Path })
	sort.Strings(res.ExcludedPaths)
	return res, nil
}

// Search performs bounded lexical search over permitted non-secret files.
func (r *SandboxedRepo) Search(ctx context.Context, query string) (SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchResult{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "query", "search query is required")
	}
	maxMatches := r.MaxMatches
	if maxMatches <= 0 {
		maxMatches = DefaultMaxSearchMatches
	}
	inv, err := r.Inventory(ctx)
	if err != nil {
		return SearchResult{}, err
	}
	res := SearchResult{Query: query}
	lowerQ := strings.ToLower(query)

	for _, f := range inv.Files {
		if err := ctx.Err(); err != nil {
			return SearchResult{}, err
		}
		data, err := fs.ReadFile(r.FS, f.Path)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := sc.Text()
			if strings.Contains(strings.ToLower(line), lowerQ) {
				if len(res.Matches) >= maxMatches {
					res.Truncated = true
					return res, nil
				}
				snippet := line
				if len(snippet) > 200 {
					snippet = snippet[:200]
				}
				res.Matches = append(res.Matches, SearchMatch{
					Path:    f.Path,
					Line:    lineNo,
					Snippet: snippet,
				})
			}
		}
	}
	return res, nil
}

// ReadRange reads bounded lines [startLine..endLine] (1-based inclusive) of a permitted file.
func (r *SandboxedRepo) ReadRange(ctx context.Context, relPath string, startLine, endLine int) (RangeReadResult, error) {
	if err := ctx.Err(); err != nil {
		return RangeReadResult{}, err
	}
	clean, err := r.validateRelPath(relPath)
	if err != nil {
		return RangeReadResult{}, err
	}
	data, err := fs.ReadFile(r.FS, clean)
	if err != nil {
		return RangeReadResult{}, workflow.WrapError(workflow.ErrCodeNotFound, fmt.Sprintf("file %q not found", clean), err)
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return RangeReadResult{}, workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("binary file %q cannot be read as text", clean))
	}

	lines := strings.Split(string(data), "\n")
	if startLine <= 0 {
		startLine = 1
	}
	if endLine <= 0 || endLine > len(lines) {
		endLine = len(lines)
	}
	if startLine > endLine {
		return RangeReadResult{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "start_line", "start_line exceeds end_line")
	}

	maxBytes := r.MaxReadBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileReadBytes
	}
	selected := strings.Join(lines[startLine-1:endLine], "\n")
	truncated := false
	if len(selected) > maxBytes {
		selected = selected[:maxBytes]
		truncated = true
	}
	return RangeReadResult{
		Path:        clean,
		StartLine:   startLine,
		EndLine:     endLine,
		TotalLines:  len(lines),
		ContentHash: workflow.ComputeBytesHash(data),
		Content:     selected,
		Truncated:   truncated,
	}, nil
}

// ValidateSourceRefs verifies cited source references against actually observed
// inventory/range reads. Proposed new paths must be explicitly labeled
// ProposedNewPath=true rather than falsely verified as existing files.
func ValidateSourceRefs(refs []SourceRef, observedFiles map[string]InventoryEntry) []string {
	var issues []string
	for _, ref := range refs {
		if ref.ProposedNewPath {
			continue
		}
		if _, ok := observedFiles[ref.Path]; !ok {
			issues = append(issues, fmt.Sprintf("cited source ref %q was not observed in repository inventory", ref.Path))
		}
	}
	return issues
}

// RegisterCapabilities registers bounded read-only repo.inventory, repo.search,
// and repo.read_range capabilities on reg.
func RegisterCapabilities(reg *capability.Registry, connectorID, projectID string, repo *SandboxedRepo) error {
	bindings := capability.ResourceBindings{ConnectorID: connectorID, ProjectID: projectID}

	if err := capability.RegisterPureFunc(reg, capability.NewReadOnlyDescriptor(
		"repo.inventory", "1", "Repository Inventory",
		"Lists permitted non-secret, non-binary files in the authorized repository snapshot.",
		capability.LocalityConnector, bindings, true, nil, nil,
	), func(ctx context.Context, _ map[string]any, _ map[string][]byte) (string, []byte, error) {
		res, err := repo.Inventory(ctx)
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(res)
		return "application/json", b, nil
	}); err != nil {
		return err
	}

	if err := capability.RegisterPureFunc(reg, capability.NewReadOnlyDescriptor(
		"repo.search", "1", "Repository Lexical Search",
		"Searches permitted repository files for literal/symbol matches.",
		capability.LocalityConnector, bindings, true, nil, nil,
	), func(ctx context.Context, args map[string]any, _ map[string][]byte) (string, []byte, error) {
		q, _ := args["query"].(string)
		res, err := repo.Search(ctx, q)
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(res)
		return "application/json", b, nil
	}); err != nil {
		return err
	}

	if err := capability.RegisterPureFunc(reg, capability.NewReadOnlyDescriptor(
		"repo.read_range", "1", "Repository Range Read",
		"Reads a bounded line range from an authorized non-secret repository file.",
		capability.LocalityConnector, bindings, true, nil, nil,
	), func(ctx context.Context, args map[string]any, _ map[string][]byte) (string, []byte, error) {
		p, _ := args["path"].(string)
		start, _ := args["start_line"].(float64)
		end, _ := args["end_line"].(float64)
		res, err := repo.ReadRange(ctx, p, int(start), int(end))
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(res)
		return "application/json", b, nil
	}); err != nil {
		return err
	}

	return nil
}
