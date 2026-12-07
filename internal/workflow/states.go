package workflow

import "fmt"

// RunStatus represents the durable execution lifecycle state of a workflow run.
// Execution status is explicitly separate from ValidationStatus and SourceCoverageStatus.
type RunStatus string

const (
	RunStatusCreated               RunStatus = "created"
	RunStatusPlanning              RunStatus = "planning"
	RunStatusQueued                RunStatus = "queued"
	RunStatusRunning               RunStatus = "running"
	RunStatusWaitingApproval       RunStatus = "waiting_approval"
	RunStatusWaitingResource       RunStatus = "waiting_resource"
	RunStatusPaused                RunStatus = "paused"
	RunStatusCanceling             RunStatus = "canceling"
	RunStatusCompleted             RunStatus = "completed"
	RunStatusCompletedWithWarnings RunStatus = "completed_with_warnings"
	RunStatusPartial               RunStatus = "partial"
	RunStatusFailed                RunStatus = "failed"
	RunStatusCanceled              RunStatus = "canceled"
)

// Valid reports whether s is a recognized RunStatus.
func (s RunStatus) Valid() bool {
	switch s {
	case RunStatusCreated,
		RunStatusPlanning,
		RunStatusQueued,
		RunStatusRunning,
		RunStatusWaitingApproval,
		RunStatusWaitingResource,
		RunStatusPaused,
		RunStatusCanceling,
		RunStatusCompleted,
		RunStatusCompletedWithWarnings,
		RunStatusPartial,
		RunStatusFailed,
		RunStatusCanceled:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether s is a terminal run state.
func (s RunStatus) IsTerminal() bool {
	switch s {
	case RunStatusCompleted,
		RunStatusCompletedWithWarnings,
		RunStatusPartial,
		RunStatusFailed,
		RunStatusCanceled:
		return true
	default:
		return false
	}
}

var runTransitions = map[RunStatus]map[RunStatus]bool{
	RunStatusCreated: {
		RunStatusPlanning:  true,
		RunStatusQueued:    true,
		RunStatusPaused:    true,
		RunStatusCanceling: true,
		RunStatusFailed:    true,
		RunStatusCanceled:  true,
	},
	RunStatusPlanning: {
		RunStatusQueued:          true,
		RunStatusWaitingApproval: true,
		RunStatusWaitingResource: true,
		RunStatusPaused:          true,
		RunStatusCanceling:       true,
		RunStatusFailed:          true,
		RunStatusCanceled:        true,
	},
	RunStatusQueued: {
		RunStatusRunning:         true,
		RunStatusWaitingApproval: true,
		RunStatusWaitingResource: true,
		RunStatusPaused:          true,
		RunStatusCanceling:       true,
		RunStatusFailed:          true,
		RunStatusCanceled:        true,
	},
	RunStatusRunning: {
		RunStatusPlanning:              true,
		RunStatusQueued:                true,
		RunStatusWaitingApproval:       true,
		RunStatusWaitingResource:       true,
		RunStatusPaused:                true,
		RunStatusCanceling:             true,
		RunStatusCompleted:             true,
		RunStatusCompletedWithWarnings: true,
		RunStatusPartial:               true,
		RunStatusFailed:                true,
		RunStatusCanceled:              true,
	},
	RunStatusWaitingApproval: {
		RunStatusQueued:    true,
		RunStatusRunning:   true,
		RunStatusPaused:    true,
		RunStatusCanceling: true,
		RunStatusPartial:   true,
		RunStatusFailed:    true,
		RunStatusCanceled:  true,
	},
	RunStatusWaitingResource: {
		RunStatusQueued:    true,
		RunStatusRunning:   true,
		RunStatusPaused:    true,
		RunStatusCanceling: true,
		RunStatusPartial:   true,
		RunStatusFailed:    true,
		RunStatusCanceled:  true,
	},
	RunStatusPaused: {
		RunStatusPlanning:  true,
		RunStatusQueued:    true,
		RunStatusRunning:   true,
		RunStatusCanceling: true,
		RunStatusPartial:   true,
		RunStatusFailed:    true,
		RunStatusCanceled:  true,
	},
	RunStatusCanceling: {
		RunStatusCanceled: true,
		RunStatusPartial:  true,
		RunStatusFailed:   true,
	},
}

// CanTransitionRun reports whether transitioning a run from -> to is permitted.
func CanTransitionRun(from, to RunStatus) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	if from.IsTerminal() {
		return false
	}
	return runTransitions[from][to]
}

// TransitionRun validates and returns the next RunStatus or an invalid transition error.
func TransitionRun(from, to RunStatus) (RunStatus, error) {
	if !CanTransitionRun(from, to) {
		return from, NewError(ErrCodeInvalidTransition, fmt.Sprintf("cannot transition run from %q to %q", from, to))
	}
	return to, nil
}

// TaskStatus represents the lifecycle state of a task node within a run.
type TaskStatus string

const (
	TaskStatusPending       TaskStatus = "pending"
	TaskStatusReady         TaskStatus = "ready"
	TaskStatusLeased        TaskStatus = "leased"
	TaskStatusRunning       TaskStatus = "running"
	TaskStatusWaiting       TaskStatus = "waiting"
	TaskStatusValidating    TaskStatus = "validating"
	TaskStatusAccepted      TaskStatus = "accepted"
	TaskStatusFailed        TaskStatus = "failed"
	TaskStatusSkipped       TaskStatus = "skipped"
	TaskStatusCanceled      TaskStatus = "canceled"
	TaskStatusUnknownEffect TaskStatus = "unknown_effect"
)

// Valid reports whether s is a recognized TaskStatus.
func (s TaskStatus) Valid() bool {
	switch s {
	case TaskStatusPending,
		TaskStatusReady,
		TaskStatusLeased,
		TaskStatusRunning,
		TaskStatusWaiting,
		TaskStatusValidating,
		TaskStatusAccepted,
		TaskStatusFailed,
		TaskStatusSkipped,
		TaskStatusCanceled,
		TaskStatusUnknownEffect:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether s is a terminal task state.
// Note: unknown_effect is terminal for automatic execution; only explicit
// reconciliation or human resolution may supersede it in a new revision.
func (s TaskStatus) IsTerminal() bool {
	switch s {
	case TaskStatusAccepted,
		TaskStatusFailed,
		TaskStatusSkipped,
		TaskStatusCanceled,
		TaskStatusUnknownEffect:
		return true
	default:
		return false
	}
}

var taskTransitions = map[TaskStatus]map[TaskStatus]bool{
	TaskStatusPending: {
		TaskStatusReady:    true,
		TaskStatusWaiting:  true,
		TaskStatusSkipped:  true,
		TaskStatusCanceled: true,
		TaskStatusFailed:   true,
	},
	TaskStatusReady: {
		TaskStatusLeased:   true,
		TaskStatusWaiting:  true,
		TaskStatusSkipped:  true,
		TaskStatusCanceled: true,
		TaskStatusFailed:   true,
	},
	TaskStatusLeased: {
		TaskStatusRunning:       true,
		TaskStatusReady:         true, // lease release/requeue before dispatch
		TaskStatusWaiting:       true,
		TaskStatusCanceled:      true,
		TaskStatusFailed:        true,
		TaskStatusUnknownEffect: true,
	},
	TaskStatusRunning: {
		TaskStatusValidating:    true,
		TaskStatusWaiting:       true,
		TaskStatusReady:         true, // retryable transient failure
		TaskStatusFailed:        true,
		TaskStatusCanceled:      true,
		TaskStatusUnknownEffect: true,
	},
	TaskStatusWaiting: {
		TaskStatusReady:    true,
		TaskStatusSkipped:  true,
		TaskStatusCanceled: true,
		TaskStatusFailed:   true,
	},
	TaskStatusValidating: {
		TaskStatusAccepted:      true,
		TaskStatusReady:         true, // bounded repair / retry
		TaskStatusFailed:        true,
		TaskStatusCanceled:      true,
		TaskStatusUnknownEffect: true,
	},
}

// CanTransitionTask reports whether transitioning a task from -> to is permitted.
func CanTransitionTask(from, to TaskStatus) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	if from.IsTerminal() {
		return false
	}
	return taskTransitions[from][to]
}

// TransitionTask validates and returns the next TaskStatus or an invalid transition error.
func TransitionTask(from, to TaskStatus) (TaskStatus, error) {
	if !CanTransitionTask(from, to) {
		return from, NewError(ErrCodeInvalidTransition, fmt.Sprintf("cannot transition task from %q to %q", from, to))
	}
	return to, nil
}

// AttemptStatus represents the lifecycle state of a single task execution attempt.
type AttemptStatus string

const (
	AttemptStatusLeased        AttemptStatus = "leased"
	AttemptStatusRunning       AttemptStatus = "running"
	AttemptStatusValidating    AttemptStatus = "validating"
	AttemptStatusAccepted      AttemptStatus = "accepted"
	AttemptStatusFailed        AttemptStatus = "failed"
	AttemptStatusCanceled      AttemptStatus = "canceled"
	AttemptStatusUnknownEffect AttemptStatus = "unknown_effect"
)

// Valid reports whether s is a recognized AttemptStatus.
func (s AttemptStatus) Valid() bool {
	switch s {
	case AttemptStatusLeased,
		AttemptStatusRunning,
		AttemptStatusValidating,
		AttemptStatusAccepted,
		AttemptStatusFailed,
		AttemptStatusCanceled,
		AttemptStatusUnknownEffect:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether s is a terminal attempt state.
func (s AttemptStatus) IsTerminal() bool {
	switch s {
	case AttemptStatusAccepted,
		AttemptStatusFailed,
		AttemptStatusCanceled,
		AttemptStatusUnknownEffect:
		return true
	default:
		return false
	}
}

var attemptTransitions = map[AttemptStatus]map[AttemptStatus]bool{
	AttemptStatusLeased: {
		AttemptStatusRunning:       true,
		AttemptStatusFailed:        true,
		AttemptStatusCanceled:      true,
		AttemptStatusUnknownEffect: true,
	},
	AttemptStatusRunning: {
		AttemptStatusValidating:    true,
		AttemptStatusFailed:        true,
		AttemptStatusCanceled:      true,
		AttemptStatusUnknownEffect: true,
	},
	AttemptStatusValidating: {
		AttemptStatusAccepted:      true,
		AttemptStatusFailed:        true,
		AttemptStatusCanceled:      true,
		AttemptStatusUnknownEffect: true,
	},
}

// CanTransitionAttempt reports whether transitioning an attempt from -> to is permitted.
func CanTransitionAttempt(from, to AttemptStatus) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	if from.IsTerminal() {
		return false
	}
	return attemptTransitions[from][to]
}

// TransitionAttempt validates and returns the next AttemptStatus or an invalid transition error.
func TransitionAttempt(from, to AttemptStatus) (AttemptStatus, error) {
	if !CanTransitionAttempt(from, to) {
		return from, NewError(ErrCodeInvalidTransition, fmt.Sprintf("cannot transition attempt from %q to %q", from, to))
	}
	return to, nil
}

// ValidationStatus separates configured check status from execution status and factual truth.
type ValidationStatus string

const (
	ValidationStatusNotRun            ValidationStatus = "not_run"
	ValidationStatusPassed            ValidationStatus = "passed"
	ValidationStatusPassedWithWarning ValidationStatus = "passed_with_warnings"
	ValidationStatusFailed            ValidationStatus = "failed"
	ValidationStatusUnverifiable      ValidationStatus = "unverifiable"
	ValidationStatusBypassed          ValidationStatus = "bypassed"
	ValidationStatusError             ValidationStatus = "error"
)

// Valid reports whether s is a recognized ValidationStatus.
func (s ValidationStatus) Valid() bool {
	switch s {
	case ValidationStatusNotRun,
		ValidationStatusPassed,
		ValidationStatusPassedWithWarning,
		ValidationStatusFailed,
		ValidationStatusUnverifiable,
		ValidationStatusBypassed,
		ValidationStatusError:
		return true
	default:
		return false
	}
}

// SourceCoverageStatus records what source evidence could be established,
// separate from execution success and configured validation checks.
type SourceCoverageStatus string

const (
	SourceCoverageNone     SourceCoverageStatus = "none"
	SourceCoveragePartial  SourceCoverageStatus = "partial"
	SourceCoverageComplete SourceCoverageStatus = "complete"
	SourceCoverageUnknown  SourceCoverageStatus = "unknown"
)

// Valid reports whether s is a recognized SourceCoverageStatus.
func (s SourceCoverageStatus) Valid() bool {
	switch s {
	case SourceCoverageNone,
		SourceCoveragePartial,
		SourceCoverageComplete,
		SourceCoverageUnknown:
		return true
	default:
		return false
	}
}

// ValidateTaskAcceptance enforces the terminal invariant for an accepted task:
// an accepted task must have a committed output reference and must not have
// failed, error, or unrun mandatory validation.
func ValidateTaskAcceptance(attempt TaskAttempt) error {
	if attempt.Status != AttemptStatusAccepted {
		return NewError(ErrCodeInvalidTransition, fmt.Sprintf("attempt status must be accepted, got %q", attempt.Status))
	}
	if attempt.Output == nil || attempt.Output.PayloadID == "" || attempt.Output.ContentHash == "" || !attempt.Output.Published {
		return NewError(ErrCodeValidationFailed, "accepted task attempt must have a committed, published output reference with content hash")
	}
	switch attempt.ValidationStatus {
	case ValidationStatusPassed, ValidationStatusPassedWithWarning, ValidationStatusBypassed:
		return nil
	default:
		return NewError(ErrCodeValidationFailed, fmt.Sprintf("cannot accept task attempt with validation status %q", attempt.ValidationStatus))
	}
}

// ValidateRunCompletion enforces the terminal invariant for a completed run:
// all required deliverables must be committed and published.
func ValidateRunCompletion(run Run, plan PlanRevision) error {
	if run.Status != RunStatusCompleted && run.Status != RunStatusCompletedWithWarnings {
		return nil
	}
	for _, del := range plan.Deliverables {
		if !del.Required {
			continue
		}
		out, ok := run.DeliverableOutputs[del.Name]
		if !ok || out.PayloadID == "" || out.ContentHash == "" || !out.Published {
			return NewError(ErrCodeDeliverableMissing, fmt.Sprintf("required deliverable %q is not committed and published", del.Name))
		}
	}
	return nil
}
