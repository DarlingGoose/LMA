package wcontext

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/DarlingGoose/lma/internal/workflow"
	"github.com/google/uuid"
)

// MemoryEntryKind classifies run-local working memory entries.
type MemoryEntryKind string

const (
	EntryObservedEvidenceRef MemoryEntryKind = "observed_evidence_ref"
	EntryHypothesis          MemoryEntryKind = "hypothesis"
	EntryDecision            MemoryEntryKind = "decision"
	EntryAssumption          MemoryEntryKind = "assumption"
	EntryAcceptedStageResult MemoryEntryKind = "accepted_stage_result"
	EntryOpenQuestion        MemoryEntryKind = "open_question"
)

func (k MemoryEntryKind) Valid() bool {
	switch k {
	case EntryObservedEvidenceRef,
		EntryHypothesis,
		EntryDecision,
		EntryAssumption,
		EntryAcceptedStageResult,
		EntryOpenQuestion:
		return true
	default:
		return false
	}
}

// ByteRange records the exact visible byte slice of an underlying evidence item.
type ByteRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// SourceLink binds a working memory entry or summary back to immutable evidence.
type SourceLink struct {
	EvidenceID    string     `json:"evidence_id"`
	SourceVersion string     `json:"source_version,omitempty"`
	ContentHash   string     `json:"content_hash"`
	VisibleRange  *ByteRange `json:"visible_range,omitempty"`
}

// MemoryEntry is a single run-local working memory record.
// Model-generated summaries are explicitly marked ModelGenerated=true and
// IndependentlyVerified=false so they are never mistaken for independent facts.
type MemoryEntry struct {
	ID                    string          `json:"id"`
	RunID                 string          `json:"run_id"`
	ProjectID             string          `json:"project_id"`
	TaskID                string          `json:"task_id,omitempty"`
	AttemptID             string          `json:"attempt_id,omitempty"`
	Kind                  MemoryEntryKind `json:"kind"`
	Content               string          `json:"content"`
	SourceLinks           []SourceLink    `json:"source_links,omitempty"`
	ModelGenerated        bool            `json:"model_generated"`
	IndependentlyVerified bool            `json:"independently_verified"`
	CreatedAt             time.Time       `json:"created_at"`
}

// WorkingMemory holds strictly run-local working state. It is completely
// separate from long-term user memory and project sharing, and never
// auto-promotes entries to durable user memory.
type WorkingMemory struct {
	mu         sync.RWMutex
	runID      string
	projectID  string
	maxEntries int
	clock      workflow.Clock
	entries    []MemoryEntry
}

// NewWorkingMemory creates a bounded run-local WorkingMemory.
func NewWorkingMemory(runID, projectID string, maxEntries int, clock workflow.Clock) *WorkingMemory {
	if maxEntries <= 0 {
		maxEntries = 256
	}
	if clock == nil {
		clock = workflow.RealClock{}
	}
	return &WorkingMemory{
		runID:      runID,
		projectID:  projectID,
		maxEntries: maxEntries,
		clock:      clock,
	}
}

// AutoPromoteAllowed is always false: run-local working memory is never
// automatically promoted into long-term user memory.
func (m *WorkingMemory) AutoPromoteAllowed() bool { return false }

// Add appends a validated typed entry scoped to this run and project.
func (m *WorkingMemory) Add(entry MemoryEntry) (MemoryEntry, error) {
	if !entry.Kind.Valid() {
		return MemoryEntry{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "memory.kind", fmt.Sprintf("unknown memory entry kind %q", entry.Kind))
	}
	if strings.TrimSpace(entry.Content) == "" {
		return MemoryEntry{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "memory.content", "content is required")
	}
	if entry.ProjectID != "" && entry.ProjectID != m.projectID {
		return MemoryEntry{}, workflow.NewError(workflow.ErrCodeCrossProjectRef, "working memory entry cannot cross project scope")
	}
	if entry.RunID != "" && entry.RunID != m.runID {
		return MemoryEntry{}, workflow.NewError(workflow.ErrCodeInvalidContract, "working memory entry belongs to a different run")
	}

	// Model-generated summaries and hypotheses are never independently verified facts.
	if entry.ModelGenerated || entry.Kind == EntryHypothesis || entry.Kind == EntryAssumption {
		entry.IndependentlyVerified = false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) >= m.maxEntries {
		return MemoryEntry{}, workflow.NewError(workflow.ErrCodePayloadTooLarge, fmt.Sprintf("working memory limit (%d entries) reached", m.maxEntries))
	}
	if entry.ID == "" {
		entry.ID = "wm-" + uuid.NewString()
	}
	entry.RunID = m.runID
	entry.ProjectID = m.projectID
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = m.clock.Now().UTC()
	}
	m.entries = append(m.entries, entry)
	return entry, nil
}

// AddModelSummary records a model-generated summary linked to original evidence
// hashes and visible byte ranges, explicitly marked as unverified.
func (m *WorkingMemory) AddModelSummary(taskID, attemptID, summary string, links []SourceLink) (MemoryEntry, error) {
	if len(links) == 0 {
		return MemoryEntry{}, workflow.FieldError(workflow.ErrCodeInvalidContract, "source_links", "model summary must link to at least one original evidence source")
	}
	for _, l := range links {
		if strings.TrimSpace(l.EvidenceID) == "" || strings.TrimSpace(l.ContentHash) == "" {
			return MemoryEntry{}, workflow.FieldError(workflow.ErrCodeMalformedRef, "source_links", "source link requires evidence_id and content_hash")
		}
	}
	return m.Add(MemoryEntry{
		TaskID:                taskID,
		AttemptID:             attemptID,
		Kind:                  EntryAcceptedStageResult,
		Content:               summary,
		SourceLinks:           links,
		ModelGenerated:        true,
		IndependentlyVerified: false,
	})
}

// ListForTask returns working memory entries visible to a task (entries from
// the task's ancestor set plus run-wide decisions/assumptions/open questions).
func (m *WorkingMemory) ListForTask(allowedTaskIDs map[string]bool) []MemoryEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]MemoryEntry, 0, len(m.entries))
	for _, e := range m.entries {
		if e.TaskID == "" || allowedTaskIDs[e.TaskID] {
			out = append(out, e)
		}
	}
	return out
}
