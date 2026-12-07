package workflow

import (
	"context"
	"errors"
	"fmt"
)

// ErrorCode identifies a stable, machine-readable workflow engine error.
type ErrorCode string

const (
	ErrCodeInvalidContract     ErrorCode = "invalid_contract"
	ErrCodeUnsupportedVersion  ErrorCode = "unsupported_version"
	ErrCodeInvalidTransition   ErrorCode = "invalid_transition"
	ErrCodeCrossProjectRef     ErrorCode = "cross_project_ref"
	ErrCodePayloadTooLarge     ErrorCode = "payload_too_large"
	ErrCodeMalformedRef        ErrorCode = "malformed_ref"
	ErrCodeUnauthorized        ErrorCode = "unauthorized"
	ErrCodeForbidden           ErrorCode = "forbidden"
	ErrCodeNotFound            ErrorCode = "not_found"
	ErrCodeConflict            ErrorCode = "conflict"
	ErrCodeStaleLease          ErrorCode = "stale_lease"
	ErrCodeIdempotencyMismatch ErrorCode = "idempotency_mismatch"
	ErrCodeBudgetExhausted     ErrorCode = "budget_exhausted"
	ErrCodeCapabilityNotFound  ErrorCode = "capability_not_found"
	ErrCodeCapabilityDenied    ErrorCode = "capability_denied"
	ErrCodeInvalidArguments    ErrorCode = "invalid_arguments"
	ErrCodeValidationFailed    ErrorCode = "validation_failed"
	ErrCodeApprovalRequired    ErrorCode = "approval_required"
	ErrCodeApprovalInvalid     ErrorCode = "approval_invalid"
	ErrCodeUnknownEffect       ErrorCode = "unknown_effect"
	ErrCodeStorageOffline      ErrorCode = "storage_offline"
	ErrCodeProtocolUnsupported ErrorCode = "protocol_unsupported"
	ErrCodePlanInvalid         ErrorCode = "plan_invalid"
	ErrCodeCycleDetected       ErrorCode = "cycle_detected"
	ErrCodeDeliverableMissing  ErrorCode = "deliverable_missing"
	ErrCodeCanceled            ErrorCode = "canceled"
	ErrCodeDeadlineExceeded    ErrorCode = "deadline_exceeded"
	ErrCodeInternal            ErrorCode = "internal"
)

// Error is a structured error returned by workflow contracts, stores,
// capabilities, and executors. It must never contain raw credentials or
// private user content.
type Error struct {
	Code    ErrorCode
	Message string
	Field   string
	RunID   string
	TaskID  string
	Err     error
}

// NewError creates a structured workflow Error.
func NewError(code ErrorCode, message string) *Error {
	return &Error{
		Code:    code,
		Message: message,
	}
}

// FieldError creates a structured workflow Error tied to a specific field path.
func FieldError(code ErrorCode, field, message string) *Error {
	return &Error{
		Code:    code,
		Field:   field,
		Message: message,
	}
}

// WrapError wraps an underlying error with a stable workflow ErrorCode.
func WrapError(code ErrorCode, message string, err error) *Error {
	return &Error{
		Code:    code,
		Message: message,
		Err:     err,
	}
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	prefix := string(e.Code)
	if e.Field != "" {
		prefix = fmt.Sprintf("%s (%s)", prefix, e.Field)
	}
	switch {
	case e.Message != "" && e.Err != nil:
		return fmt.Sprintf("%s: %s: %v", prefix, e.Message, e.Err)
	case e.Message != "":
		return fmt.Sprintf("%s: %s", prefix, e.Message)
	case e.Err != nil:
		return fmt.Sprintf("%s: %v", prefix, e.Err)
	default:
		return prefix
	}
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Is matches another *Error with the same Code.
func (e *Error) Is(target error) bool {
	if e == nil {
		return false
	}
	var other *Error
	if errors.As(target, &other) && other.Code != "" {
		return e.Code == other.Code
	}
	return false
}

// CodeOf extracts a stable ErrorCode from err, mapping context errors cleanly.
func CodeOf(err error) ErrorCode {
	if err == nil {
		return ""
	}
	var werr *Error
	if errors.As(err, &werr) && werr.Code != "" {
		return werr.Code
	}
	if errors.Is(err, context.Canceled) {
		return ErrCodeCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrCodeDeadlineExceeded
	}
	return ErrCodeInternal
}

// IsRetryable reports whether an error may be retried under a bounded policy.
// Contract errors, auth/permission denials, stale leases, unknown effects,
// budget exhaustion, cancellation, and unsupported versions are never retryable.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	switch CodeOf(err) {
	case ErrCodeInvalidContract,
		ErrCodeUnsupportedVersion,
		ErrCodeInvalidTransition,
		ErrCodeCrossProjectRef,
		ErrCodePayloadTooLarge,
		ErrCodeMalformedRef,
		ErrCodeUnauthorized,
		ErrCodeForbidden,
		ErrCodeNotFound,
		ErrCodeConflict,
		ErrCodeStaleLease,
		ErrCodeIdempotencyMismatch,
		ErrCodeBudgetExhausted,
		ErrCodeCapabilityNotFound,
		ErrCodeCapabilityDenied,
		ErrCodeInvalidArguments,
		ErrCodeValidationFailed,
		ErrCodeApprovalRequired,
		ErrCodeApprovalInvalid,
		ErrCodeUnknownEffect,
		ErrCodeProtocolUnsupported,
		ErrCodePlanInvalid,
		ErrCodeCycleDetected,
		ErrCodeDeliverableMissing,
		ErrCodeCanceled,
		ErrCodeDeadlineExceeded:
		return false
	default:
		return true
	}
}
