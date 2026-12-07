package chat

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/reliability"
)

type sourceRef struct {
	Title string
	URL   string
	Path  string
}

var (
	searchResultRef        = regexp.MustCompile(`(?m)^\d+\. \*\*(.+?)\*\*\s*\n\s*URL: (https?://\S+)`)
	docResultRef           = regexp.MustCompile(`(?m)^\d+\. \*\*([^*]+)\*\*`)
	urlLineRef             = regexp.MustCompile(`(?m)^\s*URL: (https?://\S+)`)
	userReferenceBlock     = regexp.MustCompile("(?s)```(?:reference|source|document)\\s*\\n(.*?)\\n```")
	attachmentContentBlock = regexp.MustCompile("(?s)  Content:\\n```\\n(.*?)\\n```")
)

// Explicitly fenced source material is already visible in the user's current
// prompt. Ordinary assertions and previous assistant text are never promoted.
func recordUserReferenceEvidence(ledger *reliability.EvidenceLedger, prompt string) {
	if ledger == nil {
		return
	}
	for _, match := range userReferenceBlock.FindAllStringSubmatch(prompt, 16) {
		content := match[1]
		if strings.TrimSpace(content) == "" {
			continue
		}
		_, _ = ledger.Add(reliability.EvidenceInput{
			Kind:                reliability.EvidenceKindUserReference,
			Origin:              reliability.OriginCallerReference,
			Title:               "User-provided reference",
			RetrievedContent:    content,
			ModelVisibleContent: content,
		})
	}
}

// Only successfully read attachment text is evidentiary. Attachment labels,
// denied reads, and image placeholders are not source content.
func recordAttachmentEvidence(ledger *reliability.EvidenceLedger, visibleContext string) {
	if ledger == nil {
		return
	}
	for _, match := range attachmentContentBlock.FindAllStringSubmatch(visibleContext, 16) {
		if strings.TrimSpace(match[1]) == "" {
			continue
		}
		_, _ = ledger.Add(reliability.EvidenceInput{Kind: reliability.EvidenceKindFile, Origin: reliability.OriginCallerReference, Title: "Authorized attachment excerpt", RetrievedContent: match[1], ModelVisibleContent: match[1]})
	}
}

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

// renderTurnSources preserves legacy appendSources in ModeOff and renders
// validated evidence-ID sources from ledger in managed reliability modes.
func renderTurnSources(mode reliability.Mode, content string, legacyRefs []sourceRef, citedIDs []string, ledger *reliability.EvidenceLedger) string {
	if mode == "" || mode == reliability.ModeOff {
		return appendSources(content, legacyRefs)
	}
	return reliability.RenderValidatedSources(content, citedIDs, ledger)
}

// recordToolEvidence captures an authorized, successful tool output into the
// turn's bounded EvidenceLedger, preserving retrieved vs model-visible content
// and distinguishing search snippets from fetched documents, files, memory,
// structured results, and execution receipts.
func recordToolEvidence(
	ledger *reliability.EvidenceLedger,
	callID, serverID, toolName, connectorID string,
	args map[string]any,
	rawOutput, modelVisibleOutput string,
) []reliability.EvidenceItem {
	if ledger == nil || strings.TrimSpace(modelVisibleOutput) == "" {
		return nil
	}
	now := time.Now().UTC()
	var added []reliability.EvidenceItem

	if serverID == BuiltinServerID && toolName == BuiltinToolWebSearch {
		matches := searchResultRef.FindAllStringSubmatch(rawOutput, 10)
		if len(matches) > 0 {
			for _, hit := range matches {
				// A result truncated away before generation cannot support the
				// assistant's claims or a later critic verdict.
				if !strings.Contains(modelVisibleOutput, hit[0]) {
					continue
				}
				item, err := ledger.Add(reliability.EvidenceInput{
					Kind:                reliability.EvidenceKindSearchSnippet,
					Origin:              reliability.OriginTool,
					Title:               strings.TrimSpace(hit[1]),
					SourceURI:           strings.TrimSpace(hit[2]),
					ConnectorID:         connectorID,
					ServerID:            serverID,
					ToolName:            toolName,
					ToolCallID:          callID,
					RetrievedAt:         now,
					RetrievedContent:    hit[0],
					ModelVisibleContent: hit[0],
				})
				if err == nil {
					added = append(added, item)
				}
			}
			return added
		}
		if item, err := ledger.Add(reliability.EvidenceInput{
			Kind:                reliability.EvidenceKindSearchSnippet,
			Origin:              reliability.OriginTool,
			ConnectorID:         connectorID,
			ServerID:            serverID,
			ToolName:            toolName,
			ToolCallID:          callID,
			RetrievedAt:         now,
			RetrievedContent:    rawOutput,
			ModelVisibleContent: modelVisibleOutput,
		}); err == nil {
			added = append(added, item)
		}
		return added
	}

	kind := classifyToolEvidenceKind(serverID, toolName)
	var sourceURI, sourcePath, title string

	switch {
	case serverID == BuiltinServerID && toolName == BuiltinToolDocsSearch:
		if p, _ := args["path"].(string); strings.TrimSpace(p) != "" {
			sourcePath = strings.TrimSpace(p)
		} else if hit := docResultRef.FindStringSubmatch(rawOutput); len(hit) > 1 {
			sourcePath = strings.TrimSpace(strings.SplitN(hit[1], " — ", 2)[0])
		}
	case serverID == "lma_files" && toolName == "read":
		if p, _ := args["file"].(string); strings.TrimSpace(p) != "" {
			sourcePath = strings.TrimSpace(p)
		}
	case serverID == OpenCodeServerID && toolName == "read_file":
		if p, _ := args["rel_path"].(string); strings.TrimSpace(p) != "" {
			sourcePath = strings.TrimSpace(p)
		}
	case serverID == BuiltinServerID && toolName == BuiltinToolWebFetch:
		if u, _ := args["url"].(string); strings.TrimSpace(u) != "" {
			sourceURI = strings.TrimSpace(u)
		}
		if hit := urlLineRef.FindStringSubmatch(rawOutput); len(hit) > 1 && sourceURI == "" {
			sourceURI = strings.TrimSpace(hit[1])
		}
		if t := extractTitleLine(rawOutput); t != "" {
			title = t
		}
	default:
		if hit := urlLineRef.FindStringSubmatch(rawOutput); len(hit) > 1 {
			sourceURI = strings.TrimSpace(hit[1])
		}
	}

	if item, err := ledger.Add(reliability.EvidenceInput{
		Kind:                kind,
		Origin:              reliability.OriginTool,
		Title:               title,
		SourceURI:           sourceURI,
		SourcePath:          sourcePath,
		ConnectorID:         connectorID,
		ServerID:            serverID,
		ToolName:            toolName,
		ToolCallID:          callID,
		RetrievedAt:         now,
		RetrievedContent:    rawOutput,
		ModelVisibleContent: modelVisibleOutput,
	}); err == nil {
		added = append(added, item)
	}
	return added
}

func classifyToolEvidenceKind(serverID, toolName string) reliability.EvidenceKind {
	switch {
	case serverID == BuiltinServerID && toolName == BuiltinToolWebSearch:
		return reliability.EvidenceKindSearchSnippet
	case serverID == BuiltinServerID && toolName == BuiltinToolWebFetch:
		return reliability.EvidenceKindFetchedDocument
	case serverID == BuiltinServerID && toolName == BuiltinToolDocsSearch:
		return reliability.EvidenceKindFile
	case serverID == "lma_files" && toolName == "read":
		return reliability.EvidenceKindFile
	case serverID == OpenCodeServerID && toolName == "read_file":
		return reliability.EvidenceKindFile
	case serverID == "lma_memory" || strings.Contains(strings.ToLower(toolName), "memory"):
		return reliability.EvidenceKindMemory
	case serverID == "lma_sandbox" || (serverID == OpenCodeServerID && (toolName == "run_command" || toolName == "exec")):
		return reliability.EvidenceKindExecutionReceipt
	default:
		return reliability.EvidenceKindStructuredResult
	}
}

func extractTitleLine(output string) string {
	for _, line := range strings.SplitN(output, "\n", 6) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Title:") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "Title:"))
		}
	}
	return ""
}

// buildReliabilityRecord constructs a datastore-safe ReliabilityRecord from an
// optional Report, EvidenceLedger, and Claims. By default (StoreContent=false),
// only minimal metadata is persisted; bounded content is retained only when
// explicitly enabled by persistPolicy.
func buildReliabilityRecord(
	report *reliability.Report,
	ledger *reliability.EvidenceLedger,
	claims []reliability.Claim,
	persistPolicy datastore.ReliabilityPersistencePolicy,
) *datastore.ReliabilityRecord {
	if report == nil && ledger == nil {
		return nil
	}
	rec := &datastore.ReliabilityRecord{
		PolicyVersion: reliability.PolicyVersion,
		Mode:          string(reliability.ModeOff),
		ClaimCount:    len(claims),
		RecordedAt:    time.Now().UTC(),
	}
	if report != nil {
		rec.PolicyVersion = report.PolicyVersion
		rec.Mode = string(report.Mode)
		rec.Profile = string(report.Profile)
		rec.Delivery = string(report.Delivery)
		rec.Outcome = string(report.Outcome)
		rec.FailureAction = string(report.FailureAction)
		rec.BudgetExceeded = report.BudgetExceeded
		rec.CheckedScope = append([]string(nil), report.CheckedScope...)
		rec.UncheckedScope = append([]string(nil), report.UncheckedScope...)
		rec.IssueCount = len(report.Issues)
		rec.DurationMS = report.DurationMS
		rec.ErrorCode = string(report.ErrorCode)
		rec.PlannedChecks = append([]string(nil), report.PlannedChecks...)
		rec.ExecutedChecks = append([]string(nil), report.ExecutedChecks...)
		rec.SkippedChecks = append([]string(nil), report.SkippedChecks...)
		rec.ExtractedClaims = report.ExtractedClaims
		rec.ActionClaims = report.ActionClaims
		rec.ToolReceipts = report.ToolReceipts
		if report.ExtractedClaims != nil {
			rec.ClaimCount = *report.ExtractedClaims
		}
		modelCalls, repairs := report.Usage.ModelCalls, report.Usage.Repairs
		rec.ModelCalls, rec.Repairs = &modelCalls, &repairs
		for _, check := range report.Checks {
			if check.Validator == reliability.ValidatorNameSemantic {
				rec.CheckedClaims = check.CheckedClaims
				rec.OmittedClaims = check.OmittedClaims
				rec.VisibleEvidence = check.VisibleEvidence
				rec.SupportedClaims = check.SupportedClaims
				rec.ContradictedClaims = check.ContradictedClaims
				rec.UnsupportedClaims = check.UnsupportedClaims
				rec.UnknownClaims = check.UnknownClaims
				if check.ModelUsed != nil {
					rec.VerifierModel = check.ModelUsed.Model
				}
				independent := check.Independent
				rec.SemanticIndependent = &independent
			}
		}
	}
	if ledger != nil {
		items := ledger.Items()
		if len(items) > 0 {
			rec.Evidence = make([]datastore.EvidenceMetadata, 0, len(items))
			for _, item := range items {
				meta := datastore.EvidenceMetadata{
					ID:                item.ID,
					Kind:              string(item.Kind),
					Origin:            string(item.Origin),
					SourceURI:         item.SourceURI,
					SourcePath:        item.SourcePath,
					Title:             item.Title,
					ToolCallID:        item.ToolCallID,
					ContentHash:       item.ContentHash,
					ContentBytes:      item.ContentBytes,
					ModelVisibleBytes: item.ModelVisibleBytes,
					Truncated:         item.Truncated,
					ModelTruncated:    item.ModelTruncated,
					RetrievedAt:       item.RetrievedAt,
				}
				if persistPolicy.StoreContent {
					meta.Content = item.Content
				}
				rec.Evidence = append(rec.Evidence, meta)
			}
		}
		rec.FailedToolCalls = len(ledger.FailedCalls())
	}
	return rec
}
