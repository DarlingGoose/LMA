package compaction

import (
	"context"
	"encoding/json"
	"fmt"
)

// StructuredState is supplied by the runtime, not inferred from model text.
// Superseded decisions remain explicit so their previous status is not lost.
type StructuredState struct {
	Goals               []string      `json:"goals,omitempty"`
	Requirements        []string      `json:"requirements,omitempty"`
	ActiveConstraints   []string      `json:"active_constraints,omitempty"`
	Decisions           []Decision    `json:"decisions,omitempty"`
	CompletedTasks      []string      `json:"completed_tasks,omitempty"`
	PendingTasks        []string      `json:"pending_tasks,omitempty"`
	FailedAttempts      []string      `json:"failed_attempts,omitempty"`
	ToolReceipts        []ToolReceipt `json:"tool_receipts,omitempty"`
	ModifiedFiles       []string      `json:"modified_files,omitempty"`
	ArtifactRefs        []string      `json:"artifact_refs,omitempty"`
	UnresolvedQuestions []string      `json:"unresolved_questions,omitempty"`
}

type Decision struct {
	ID           string `json:"id,omitempty"`
	Text         string `json:"text"`
	SupersededBy string `json:"superseded_by,omitempty"`
}

type ToolReceipt struct {
	CallID      string `json:"call_id"`
	Tool        string `json:"tool"`
	Status      string `json:"status"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Error       string `json:"error,omitempty"`
	ArtifactRef string `json:"artifact_ref,omitempty"`
}

// StructuredStrategy persists the exact runtime state and removes eligible
// history groups. It fails when mandatory state cannot fit; it never drops
// active goals, constraints or pending work to make a budget look successful.
type StructuredStrategy struct{}

func (StructuredStrategy) Name() string { return "structured" }

func (StructuredStrategy) Compact(ctx context.Context, in Input) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if in.State == nil {
		return Result{}, fmt.Errorf("structured compaction requires runtime state")
	}
	if in.Counter == nil {
		in.Counter = ConservativeCounter{}
	}
	raw, err := json.Marshal(in.State)
	if err != nil {
		return Result{}, err
	}
	summary := "Runtime working state (recorded, not inferred):\n" + string(raw)
	cut := historicalPrefix(in.Items)
	if cut == 0 {
		return Result{}, ErrImpossibleBudget
	}
	for in.Counter.Count(summary)+4+itemsTokens(in.Counter, in.Items[cut:]) > in.TargetTokens {
		if cut == len(in.Items) || in.Items[cut].Class != Historical {
			return Result{}, ErrImpossibleBudget
		}
		cut = advanceGroup(in.Items, cut)
	}
	return Result{Summary: summary, CoveredIDs: itemIDs(in.Items[:cut]), Retained: append([]Item(nil), in.Items[cut:]...)}, nil
}
