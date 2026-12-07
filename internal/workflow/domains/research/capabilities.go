package research

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DarlingGoose/lma/internal/reliability"
	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/DarlingGoose/lma/internal/workflow/artifact"
	"github.com/DarlingGoose/lma/internal/workflow/capability"
)

const (
	MaxDocumentBytes = 512 * 1024
	MaxCSVRows       = 10000
)

// FetchedSource represents a verified, bounded fetched document or snippet.
type FetchedSource struct {
	URL         string                   `json:"url"`
	Title       string                   `json:"title"`
	Kind        reliability.EvidenceKind `json:"kind"` // search_snippet | fetched_document
	RetrievedAt time.Time                `json:"retrieved_at"`
	ContentHash string                   `json:"content_hash"`
	ByteSize    int64                    `json:"byte_size"`
	Truncated   bool                     `json:"truncated"`
	Content     string                   `json:"content"`
}

// SourceFetcher is an authorized network/MCP source fetcher injected by the host.
type SourceFetcher interface {
	Fetch(ctx context.Context, rawURL string) (title string, kind reliability.EvidenceKind, body []byte, err error)
}

// SafeFetcher wraps SourceFetcher with SSRF protection and optional domain allowlist.
type SafeFetcher struct {
	Inner          SourceFetcher
	AllowedDomains []string
	MaxBytes       int
	Clock          workflow.Clock
}

// Fetch validates URL safety (rejecting loopback, link-local metadata, non-HTTP(S),
// and disallowed domains) and returns bounded provenance-tracked content.
func (f *SafeFetcher) Fetch(ctx context.Context, rawURL string) (FetchedSource, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return FetchedSource{}, workflow.FieldError(workflow.ErrCodeMalformedRef, "url", "valid http/https URL required")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "169.254.169.254" || strings.HasSuffix(host, ".internal") {
		return FetchedSource{}, workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("SSRF policy blocked host %q", host))
	}
	if len(f.AllowedDomains) > 0 {
		allowed := false
		for _, dom := range f.AllowedDomains {
			d := strings.ToLower(strings.TrimSpace(dom))
			if host == d || strings.HasSuffix(host, "."+d) {
				allowed = true
				break
			}
		}
		if !allowed {
			return FetchedSource{}, workflow.NewError(workflow.ErrCodeForbidden, fmt.Sprintf("domain %q not in allowlist", host))
		}
	}
	if f.Inner == nil {
		return FetchedSource{}, workflow.NewError(workflow.ErrCodeCapabilityNotFound, "no source fetcher configured")
	}
	title, kind, body, err := f.Inner.Fetch(ctx, rawURL)
	if err != nil {
		return FetchedSource{}, workflow.WrapError(workflow.ErrCodeInternal, "source fetch failed", err)
	}
	maxB := f.MaxBytes
	if maxB <= 0 {
		maxB = MaxDocumentBytes
	}
	trunc := false
	text := string(body)
	if len(text) > maxB {
		text, trunc = reliability.TruncateUTF8(text, maxB)
	}
	now := time.Now().UTC()
	if f.Clock != nil {
		now = f.Clock.Now().UTC()
	}
	return FetchedSource{
		URL:         rawURL,
		Title:       title,
		Kind:        kind,
		RetrievedAt: now,
		ContentHash: workflow.ComputeBytesHash(body),
		ByteSize:    int64(len(body)),
		Truncated:   trunc,
		Content:     text,
	}, nil
}

// ExtractedDocument holds safely parsed text/records from Markdown, text, CSV, or JSON.
type ExtractedDocument struct {
	MediaType   string `json:"media_type"`
	ContentHash string `json:"content_hash"`
	RowCount    int    `json:"row_count,omitempty"`
	Text        string `json:"text,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// ExtractDocument safely parses bounded text/Markdown/CSV/JSON without executing
// macros/scripts or fetching embedded URLs. Binary/garbled inputs fail closed.
func ExtractDocument(mediaType string, raw []byte) (ExtractedDocument, error) {
	if len(raw) == 0 {
		return ExtractedDocument{}, workflow.NewError(workflow.ErrCodeInvalidArguments, "empty document")
	}
	if len(raw) > MaxDocumentBytes {
		return ExtractedDocument{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, "document exceeds maximum byte limit")
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return ExtractedDocument{}, workflow.NewError(workflow.ErrCodeValidationFailed, "binary or garbled non-UTF-8 content is not supported")
	}
	lower := strings.ToLower(string(raw))
	if strings.Contains(lower, "<script") || strings.Contains(lower, "javascript:") {
		return ExtractedDocument{}, workflow.NewError(workflow.ErrCodeForbidden, "active script content rejected in document extraction")
	}
	hash := workflow.ComputeBytesHash(raw)
	switch mediaType {
	case "text/plain", "text/markdown":
		return ExtractedDocument{MediaType: mediaType, ContentHash: hash, Text: string(raw)}, nil
	case "application/json":
		if !json.Valid(raw) {
			return ExtractedDocument{}, workflow.NewError(workflow.ErrCodeValidationFailed, "invalid JSON document")
		}
		return ExtractedDocument{MediaType: mediaType, ContentHash: hash, Text: string(raw)}, nil
	case "text/csv":
		r := csv.NewReader(bytes.NewReader(raw))
		rows, err := r.ReadAll()
		if err != nil {
			return ExtractedDocument{}, workflow.WrapError(workflow.ErrCodeValidationFailed, "invalid CSV document", err)
		}
		if len(rows) > MaxCSVRows {
			return ExtractedDocument{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, "CSV exceeds maximum row limit")
		}
		return ExtractedDocument{MediaType: mediaType, ContentHash: hash, RowCount: len(rows), Text: string(raw)}, nil
	default:
		return ExtractedDocument{}, workflow.NewError(workflow.ErrCodeInvalidContract, fmt.Sprintf("unsupported document media_type %q", mediaType))
	}
}

// GroupStats holds exact deterministic numeric aggregations for one group.
type GroupStats struct {
	Group        string  `json:"group"`
	Count        int     `json:"count"`
	MissingCount int     `json:"missing_count"`
	Sum          float64 `json:"sum"`
	Min          float64 `json:"min"`
	Max          float64 `json:"max"`
	Mean         float64 `json:"mean"`
}

// AnalysisRequest configures deterministic CSV tabular analysis (zero SQL/eval/shell).
type AnalysisRequest struct {
	ValueColumn string `json:"value_column"`
	GroupColumn string `json:"group_column,omitempty"`
	FilterCol   string `json:"filter_column,omitempty"`
	FilterEq    string `json:"filter_equals,omitempty"`
	Unit        string `json:"unit,omitempty"`
}

// AnalysisResult records exact tool-computed statistics, input digest, and safe CSV.
type AnalysisResult struct {
	InputDigest string       `json:"input_digest"`
	Unit        string       `json:"unit,omitempty"`
	Groups      []GroupStats `json:"groups"`
	SummaryCSV  string       `json:"summary_csv"`
}

// AnalyzeCSV computes exact deterministic count/sum/min/max/mean over finite
// numeric values in rawCSV, tracking missing/non-finite cells explicitly.
func AnalyzeCSV(rawCSV []byte, req AnalysisRequest) (AnalysisResult, error) {
	if len(rawCSV) == 0 || len(rawCSV) > MaxDocumentBytes {
		return AnalysisResult{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, "CSV dataset empty or exceeds size limit")
	}
	r := csv.NewReader(bytes.NewReader(rawCSV))
	rows, err := r.ReadAll()
	if err != nil || len(rows) < 2 {
		return AnalysisResult{}, workflow.NewError(workflow.ErrCodeValidationFailed, "CSV dataset requires header row and at least one data row")
	}
	if len(rows) > MaxCSVRows {
		return AnalysisResult{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, "CSV row count exceeds limit")
	}

	colIdx := make(map[string]int, len(rows[0]))
	for i, h := range rows[0] {
		colIdx[strings.TrimSpace(h)] = i
	}
	valIdx, ok := colIdx[req.ValueColumn]
	if !ok {
		return AnalysisResult{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "value_column", fmt.Sprintf("column %q not found", req.ValueColumn))
	}
	groupIdx := -1
	if req.GroupColumn != "" {
		g, ok := colIdx[req.GroupColumn]
		if !ok {
			return AnalysisResult{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "group_column", fmt.Sprintf("column %q not found", req.GroupColumn))
		}
		groupIdx = g
	}
	filterIdx := -1
	if req.FilterCol != "" {
		f, ok := colIdx[req.FilterCol]
		if !ok {
			return AnalysisResult{}, workflow.FieldError(workflow.ErrCodeInvalidArguments, "filter_column", fmt.Sprintf("column %q not found", req.FilterCol))
		}
		filterIdx = f
	}

	type acc struct {
		count   int
		missing int
		sum     float64
		min     float64
		max     float64
	}
	accs := make(map[string]*acc)

	for _, row := range rows[1:] {
		if filterIdx >= 0 && (filterIdx >= len(row) || strings.TrimSpace(row[filterIdx]) != req.FilterEq) {
			continue
		}
		grp := "all"
		if groupIdx >= 0 && groupIdx < len(row) {
			grp = strings.TrimSpace(row[groupIdx])
		}
		a, exists := accs[grp]
		if !exists {
			a = &acc{min: math.Inf(1), max: math.Inf(-1)}
			accs[grp] = a
		}
		if valIdx >= len(row) || strings.TrimSpace(row[valIdx]) == "" {
			a.missing++
			continue
		}
		v, perr := strconv.ParseFloat(strings.TrimSpace(row[valIdx]), 64)
		if perr != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			a.missing++
			continue
		}
		a.count++
		a.sum += v
		if v < a.min {
			a.min = v
		}
		if v > a.max {
			a.max = v
		}
	}

	keys := make([]string, 0, len(accs))
	for k := range accs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	groups := make([]GroupStats, 0, len(keys))
	csvRows := make([][]string, 0, len(keys))
	for _, k := range keys {
		a := accs[k]
		gs := GroupStats{
			Group:        k,
			Count:        a.count,
			MissingCount: a.missing,
			Sum:          a.sum,
		}
		if a.count > 0 {
			gs.Min = a.min
			gs.Max = a.max
			gs.Mean = a.sum / float64(a.count)
		}
		groups = append(groups, gs)
		csvRows = append(csvRows, []string{
			gs.Group,
			strconv.Itoa(gs.Count),
			strconv.Itoa(gs.MissingCount),
			fmt.Sprintf("%.4f", gs.Sum),
			fmt.Sprintf("%.4f", gs.Min),
			fmt.Sprintf("%.4f", gs.Max),
			fmt.Sprintf("%.4f", gs.Mean),
		})
	}

	csvOut, err := artifact.RenderCSV([]string{"group", "count", "missing_count", "sum", "min", "max", "mean"}, csvRows, MaxDocumentBytes)
	if err != nil {
		return AnalysisResult{}, err
	}
	return AnalysisResult{
		InputDigest: workflow.ComputeBytesHash(rawCSV),
		Unit:        req.Unit,
		Groups:      groups,
		SummaryCSV:  string(csvOut),
	}, nil
}

// ValidateNumericClaims checks model-claimed group sums/means against actual
// tool-computed AnalysisResult so numeric hallucinations fail closed.
func ValidateNumericClaims(claimed map[string]float64, actual AnalysisResult, tolerance float64) error {
	if tolerance <= 0 {
		tolerance = 1e-3
	}
	byGroup := make(map[string]GroupStats, len(actual.Groups))
	for _, g := range actual.Groups {
		byGroup[g.Group] = g
	}
	for grp, claimedSum := range claimed {
		g, ok := byGroup[grp]
		if !ok {
			return workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("claimed group %q not found in deterministic analysis result", grp))
		}
		if math.Abs(claimedSum-g.Sum) > tolerance {
			return workflow.NewError(workflow.ErrCodeValidationFailed, fmt.Sprintf("numeric hallucination for group %q: claimed sum %.4f != actual %.4f", grp, claimedSum, g.Sum))
		}
	}
	return nil
}

// RegisterCapabilities registers research.fetch, doc.extract, and data.analyze on reg.
func RegisterCapabilities(reg *capability.Registry, fetcher *SafeFetcher) error {
	if fetcher != nil {
		if err := capability.RegisterPureFunc(reg, capability.NewReadOnlyDescriptor(
			"research.fetch", "1", "Authorized Source Fetch",
			"Fetches bounded content from an authorized non-SSRF HTTP(S) URL.",
			capability.LocalityServer, capability.ResourceBindings{}, false, nil, nil,
		), func(ctx context.Context, args map[string]any, _ map[string][]byte) (string, []byte, error) {
			rawURL, _ := args["url"].(string)
			res, err := fetcher.Fetch(ctx, rawURL)
			if err != nil {
				return "", nil, err
			}
			b, _ := json.Marshal(res)
			return "application/json", b, nil
		}); err != nil {
			return err
		}
	}

	if err := capability.RegisterPureFunc(reg, capability.NewPureDescriptor(
		"doc.extract", "1", "Safe Document Extractor",
		"Safely parses bounded text, Markdown, CSV, or JSON without executing scripts.",
		nil, nil,
	), func(_ context.Context, args map[string]any, inputs map[string][]byte) (string, []byte, error) {
		mt, _ := args["media_type"].(string)
		if mt == "" {
			mt = "text/plain"
		}
		raw := inputs["document"]
		if len(raw) == 0 {
			if s, ok := args["content"].(string); ok {
				raw = []byte(s)
			}
		}
		res, err := ExtractDocument(mt, raw)
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(res)
		return "application/json", b, nil
	}); err != nil {
		return err
	}

	if err := capability.RegisterPureFunc(reg, capability.NewPureDescriptor(
		"data.analyze", "1", "Deterministic Tabular Analyzer",
		"Computes exact count/sum/min/max/mean over finite CSV values without SQL or eval.",
		nil, nil,
	), func(_ context.Context, args map[string]any, inputs map[string][]byte) (string, []byte, error) {
		raw := inputs["dataset"]
		if len(raw) == 0 {
			if s, ok := args["csv"].(string); ok {
				raw = []byte(s)
			}
		}
		req := AnalysisRequest{
			ValueColumn: fmt.Sprint(args["value_column"]),
		}
		if g, ok := args["group_column"].(string); ok {
			req.GroupColumn = g
		}
		if u, ok := args["unit"].(string); ok {
			req.Unit = u
		}
		res, err := AnalyzeCSV(raw, req)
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
