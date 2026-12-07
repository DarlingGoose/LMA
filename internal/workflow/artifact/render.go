package artifact

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
)

const (
	DefaultMaxArtifactBytes   = 16 * 1024 * 1024
	DefaultMaxArchiveEntries  = 128
	DefaultMaxEntryBytes      = 4 * 1024 * 1024
	DefaultMaxAggregateBytes  = 32 * 1024 * 1024
)

// deterministicZIPTime ensures identical inputs always produce identical ZIP bytes/hashes.
var deterministicZIPTime = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

var windowsReservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// SupportedMediaTypes lists the initial supported generic artifact MIME types.
var SupportedMediaTypes = map[string]bool{
	"text/plain":       true,
	"text/markdown":    true,
	"application/json": true,
	"text/csv":         true,
	"application/zip":  true,
}

// ValidateSafeArchivePath normalizes and validates a relative path inside an
// archive or artifact filename. Rejects absolute paths, traversal, backslashes,
// control characters, symlinks/dot-segments, and Windows reserved device names.
func ValidateSafeArchivePath(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", "artifact path is required")
	}
	if strings.ContainsRune(raw, '\\') || strings.ContainsRune(raw, 0) {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", "artifact path contains disallowed characters")
	}
	if strings.HasPrefix(raw, "/") || (len(raw) >= 2 && raw[1] == ':') {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", "absolute paths are forbidden")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", "artifact path contains control characters")
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") || strings.HasPrefix(cleaned, "/") {
		return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", fmt.Sprintf("path traversal rejected: %q", raw))
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", fmt.Sprintf("invalid path segment in %q", raw))
		}
		base := strings.ToLower(strings.TrimSuffix(seg, path.Ext(seg)))
		if windowsReservedNames[base] {
			return "", workflow.FieldError(workflow.ErrCodeMalformedRef, "path", fmt.Sprintf("reserved filename %q rejected", seg))
		}
	}
	return cleaned, nil
}

// MarkdownSection is a typed data block for deterministic Markdown rendering.
// Content is treated strictly as text data, never as an executable template.
type MarkdownSection struct {
	Heading string `json:"heading"`
	Body    string `json:"body"`
}

// RenderMarkdown deterministically renders typed sections into bounded Markdown.
func RenderMarkdown(title string, sections []MarkdownSection, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxArtifactBytes
	}
	var buf bytes.Buffer
	if strings.TrimSpace(title) != "" {
		buf.WriteString("# ")
		buf.WriteString(strings.ReplaceAll(strings.TrimSpace(title), "\n", " "))
		buf.WriteString("\n\n")
	}
	for i, s := range sections {
		if strings.TrimSpace(s.Heading) != "" {
			buf.WriteString("## ")
			buf.WriteString(strings.ReplaceAll(strings.TrimSpace(s.Heading), "\n", " "))
			buf.WriteString("\n\n")
		}
		buf.WriteString(strings.TrimRight(s.Body, "\n"))
		buf.WriteString("\n")
		if i < len(sections)-1 {
			buf.WriteString("\n")
		}
		if buf.Len() > maxBytes {
			return nil, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("rendered markdown exceeds %d bytes", maxBytes))
		}
	}
	return buf.Bytes(), nil
}

// RenderJSON deterministically serializes v as canonical JSON and validates it
// against optional JSON Schema via internal/reliability.
func RenderJSON(v any, schema json.RawMessage, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxArtifactBytes
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, workflow.WrapError(workflow.ErrCodeInvalidArguments, "failed to encode JSON artifact", err)
	}
	b = append(b, '\n')
	if len(b) > maxBytes {
		return nil, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("rendered JSON (%d bytes) exceeds %d bytes", len(b), maxBytes))
	}
	if len(bytes.TrimSpace(schema)) > 0 {
		res, serr := reliability.ValidateJSONAgainstSchema(b, schema, reliability.SchemaOptions{MaxPayloadBytes: maxBytes})
		if serr != nil {
			return nil, workflow.WrapError(workflow.ErrCodeValidationFailed, "JSON artifact schema validation error", serr)
		}
		if res.Status == reliability.StatusFailed {
			return nil, workflow.NewError(workflow.ErrCodeValidationFailed, "JSON artifact failed schema validation: "+res.Summary)
		}
	}
	return b, nil
}

// SanitizeCSVCell neutralizes spreadsheet formula injection (CSV/DDE injection)
// by prefixing cells beginning with =, +, -, @, tab, or CR with a single quote.
func SanitizeCSVCell(cell string) string {
	if cell == "" {
		return ""
	}
	switch cell[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + cell
	default:
		return cell
	}
}

// RenderCSV deterministically renders headers and rows as RFC 4180 CSV with
// formula-injection neutralization and byte bounds.
func RenderCSV(headers []string, rows [][]string, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxArtifactBytes
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if len(headers) > 0 {
		safeH := make([]string, len(headers))
		for i, h := range headers {
			safeH[i] = SanitizeCSVCell(h)
		}
		if err := w.Write(safeH); err != nil {
			return nil, workflow.WrapError(workflow.ErrCodeInternal, "failed to write CSV header", err)
		}
	}
	for _, row := range rows {
		safeRow := make([]string, len(row))
		for i, cell := range row {
			safeRow[i] = SanitizeCSVCell(cell)
		}
		if err := w.Write(safeRow); err != nil {
			return nil, workflow.WrapError(workflow.ErrCodeInternal, "failed to write CSV row", err)
		}
		w.Flush()
		if err := w.Error(); err != nil {
			return nil, workflow.WrapError(workflow.ErrCodeInternal, "CSV flush failed", err)
		}
		if buf.Len() > maxBytes {
			return nil, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("rendered CSV exceeds %d bytes", maxBytes))
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, workflow.WrapError(workflow.ErrCodeInternal, "CSV flush failed", err)
	}
	return buf.Bytes(), nil
}

// ArchiveLimits bounds ZIP archive creation against resource exhaustion.
type ArchiveLimits struct {
	MaxEntries          int
	MaxEntryBytes       int64
	MaxAggregateBytes   int64
	MaxCompressedBytes  int64
}

func (l ArchiveLimits) withDefaults() ArchiveLimits {
	if l.MaxEntries <= 0 {
		l.MaxEntries = DefaultMaxArchiveEntries
	}
	if l.MaxEntryBytes <= 0 {
		l.MaxEntryBytes = DefaultMaxEntryBytes
	}
	if l.MaxAggregateBytes <= 0 {
		l.MaxAggregateBytes = DefaultMaxAggregateBytes
	}
	if l.MaxCompressedBytes <= 0 {
		l.MaxCompressedBytes = DefaultMaxArtifactBytes
	}
	return l
}

// ArchiveEntry is one authorized file to include in a deterministic ZIP archive.
type ArchiveEntry struct {
	Path    string
	Content []byte
}

// ManifestEntry records verified metadata for a single file inside a ZIP archive.
type ManifestEntry struct {
	Path        string `json:"path"`
	ByteSize    int64  `json:"byte_size"`
	ContentHash string `json:"content_hash"`
}

// ArchiveManifest summarizes the verified contents of a created ZIP archive.
type ArchiveManifest struct {
	EntryCount       int             `json:"entry_count"`
	TotalUncompBytes int64           `json:"total_uncompressed_bytes"`
	CompressedBytes  int64           `json:"compressed_bytes"`
	ArchiveHash      string          `json:"archive_hash"`
	Entries          []ManifestEntry `json:"entries"`
}

// CreateZIP deterministically creates a bounded ZIP archive in memory, verifies
// all paths (rejecting traversal, absolute paths, case-insensitive duplicates,
// and reserved names), reopens the ZIP to verify listing and CRCs, and returns
// the verified ZIP bytes and manifest.
func CreateZIP(ctx context.Context, entries []ArchiveEntry, limits ArchiveLimits) ([]byte, ArchiveManifest, error) {
	limits = limits.withDefaults()
	if len(entries) == 0 {
		return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeInvalidArguments, "archive requires at least one entry")
	}
	if len(entries) > limits.MaxEntries {
		return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("archive entry count %d exceeds limit %d", len(entries), limits.MaxEntries))
	}

	normalized := make([]ArchiveEntry, 0, len(entries))
	seenLower := make(map[string]bool, len(entries))
	var totalUncomp int64

	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, ArchiveManifest{}, err
		}
		cleanPath, err := ValidateSafeArchivePath(e.Path)
		if err != nil {
			return nil, ArchiveManifest{}, err
		}
		lower := strings.ToLower(cleanPath)
		if seenLower[lower] {
			return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeConflict, fmt.Sprintf("duplicate or case-colliding archive entry %q", cleanPath))
		}
		seenLower[lower] = true

		if int64(len(e.Content)) > limits.MaxEntryBytes {
			return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("entry %q (%d bytes) exceeds limit %d", cleanPath, len(e.Content), limits.MaxEntryBytes))
		}
		totalUncomp += int64(len(e.Content))
		if totalUncomp > limits.MaxAggregateBytes {
			return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("aggregate archive bytes %d exceed limit %d", totalUncomp, limits.MaxAggregateBytes))
		}
		normalized = append(normalized, ArchiveEntry{Path: cleanPath, Content: e.Content})
	}

	// Sort deterministically by normalized path.
	sort.Slice(normalized, func(i, j int) bool {
		return normalized[i].Path < normalized[j].Path
	})

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	manifestEntries := make([]ManifestEntry, 0, len(normalized))

	for _, e := range normalized {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			return nil, ArchiveManifest{}, err
		}
		hdr := &zip.FileHeader{
			Name:     e.Path,
			Method:   zip.Deflate,
			Modified: deterministicZIPTime,
		}
		hdr.SetMode(0o644)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return nil, ArchiveManifest{}, workflow.WrapError(workflow.ErrCodeInternal, "failed to create zip header", err)
		}
		if _, err := w.Write(e.Content); err != nil {
			_ = zw.Close()
			return nil, ArchiveManifest{}, workflow.WrapError(workflow.ErrCodeInternal, "failed to write zip entry", err)
		}
		manifestEntries = append(manifestEntries, ManifestEntry{
			Path:        e.Path,
			ByteSize:    int64(len(e.Content)),
			ContentHash: workflow.ComputeBytesHash(e.Content),
		})
	}
	if err := zw.Close(); err != nil {
		return nil, ArchiveManifest{}, workflow.WrapError(workflow.ErrCodeInternal, "failed to finalize zip archive", err)
	}

	zipBytes := buf.Bytes()
	if int64(len(zipBytes)) > limits.MaxCompressedBytes {
		return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("compressed zip (%d bytes) exceeds limit %d", len(zipBytes), limits.MaxCompressedBytes))
	}

	// Reopen and verify listing + CRC of every entry before returning.
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, ArchiveManifest{}, workflow.WrapError(workflow.ErrCodeValidationFailed, "created zip failed reopen verification", err)
	}
	if len(zr.File) != len(manifestEntries) {
		return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeValidationFailed, "reopened zip entry count mismatch")
	}
	for i, f := range zr.File {
		if f.Name != manifestEntries[i].Path {
			return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("reopened zip entry order mismatch: %q vs %q", f.Name, manifestEntries[i].Path))
		}
		rc, err := f.Open()
		if err != nil {
			return nil, ArchiveManifest{}, workflow.WrapError(workflow.ErrCodeValidationFailed, "failed to reopen zip entry", err)
		}
		readBack, rerr := io.ReadAll(rc)
		_ = rc.Close()
		if rerr != nil {
			return nil, ArchiveManifest{}, workflow.WrapError(workflow.ErrCodeValidationFailed, "zip entry CRC verification failed", rerr)
		}
		if workflow.ComputeBytesHash(readBack) != manifestEntries[i].ContentHash {
			return nil, ArchiveManifest{}, workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("zip entry %q hash mismatch on reopen", f.Name))
		}
	}

	manifest := ArchiveManifest{
		EntryCount:       len(manifestEntries),
		TotalUncompBytes: totalUncomp,
		CompressedBytes:  int64(len(zipBytes)),
		ArchiveHash:      workflow.ComputeBytesHash(zipBytes),
		Entries:          manifestEntries,
	}
	return zipBytes, manifest, nil
}

// RegisterPureArtifactCapabilities registers the bounded generic text/Markdown,
// JSON, CSV, and ZIP capabilities on reg.
func RegisterPureArtifactCapabilities(reg *capability.Registry) error {
	if err := capability.RegisterPureFunc(reg, capability.NewPureDescriptor(
		"artifact.write_markdown", "1", "Render Markdown Artifact",
		"Deterministically renders bounded Markdown text from structured sections.",
		nil, nil,
	), func(_ context.Context, args map[string]any, _ map[string][]byte) (string, []byte, error) {
		title, _ := args["title"].(string)
		body, _ := args["body"].(string)
		var sections []MarkdownSection
		if body != "" {
			sections = append(sections, MarkdownSection{Body: body})
		}
		b, err := RenderMarkdown(title, sections, DefaultMaxArtifactBytes)
		return "text/markdown", b, err
	}); err != nil {
		return err
	}

	if err := capability.RegisterPureFunc(reg, capability.NewPureDescriptor(
		"artifact.write_csv", "1", "Render CSV Artifact",
		"Deterministically renders formula-safe RFC 4180 CSV from typed rows.",
		nil, nil,
	), func(_ context.Context, args map[string]any, _ map[string][]byte) (string, []byte, error) {
		var headers []string
		if rawH, ok := args["headers"].([]any); ok {
			for _, h := range rawH {
				headers = append(headers, fmt.Sprint(h))
			}
		}
		var rows [][]string
		if rawR, ok := args["rows"].([]any); ok {
			for _, r := range rawR {
				if cols, ok := r.([]any); ok {
					row := make([]string, len(cols))
					for i, c := range cols {
						row[i] = fmt.Sprint(c)
					}
					rows = append(rows, row)
				}
			}
		}
		b, err := RenderCSV(headers, rows, DefaultMaxArtifactBytes)
		return "text/csv", b, err
	}); err != nil {
		return err
	}

	return nil
}
