package reliability

import (
	"context"
	"errors"
	"fmt"
)

// ErrorCode identifies a stable, machine-readable reliability engine error.
type ErrorCode string

const (
	ErrCodeInvalidConfig             ErrorCode = "invalid_config"
	ErrCodeUnknownValidator          ErrorCode = "unknown_validator"
	ErrCodeDuplicateValidator        ErrorCode = "duplicate_validator"
	ErrCodeRequiredCheckSkipped      ErrorCode = "required_check_skipped"
	ErrCodeRequiredCheckFailed       ErrorCode = "required_check_failed"
	ErrCodeRequiredCheckUnverifiable ErrorCode = "required_check_unverifiable"
	ErrCodeValidatorError            ErrorCode = "validator_error"
	ErrCodeBudgetExhausted           ErrorCode = "budget_exhausted"
	ErrCodeCanceled                  ErrorCode = "canceled"
	ErrCodeDeadlineExceeded          ErrorCode = "deadline_exceeded"
	ErrCodeAuthDenied                ErrorCode = "auth_denied"
	ErrCodeCrossDeviceDenied         ErrorCode = "cross_device_denied"
	ErrCodePrivacyDenied             ErrorCode = "privacy_denied"
	ErrCodeModelUnavailable          ErrorCode = "model_unavailable"
)

// Error is a structured error returned by the reliability engine and its adapters.
type Error struct {
	Code      ErrorCode
	Message   string
	Validator string
	Err       error
}

// NewError creates a structured reliability Error.
func NewError(code ErrorCode, message string) *Error {
	return &Error{
		Code:    code,
		Message: message,
	}
}

// WrapError wraps an underlying error with a stable reliability ErrorCode.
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
	if e.Validator != "" {
		prefix = fmt.Sprintf("%s (%s)", prefix, e.Validator)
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

// Is supports matching against another *Error with the same Code.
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
	var rerr *Error
	if errors.As(err, &rerr) && rerr.Code != "" {
		return rerr.Code
	}
	if errors.Is(err, context.Canceled) {
		return ErrCodeCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrCodeDeadlineExceeded
	}
	return ErrCodeValidatorError
}

// IsRetryable reports whether an error may be retried under a bounded policy.
// Cancellation, deadline exhaustion, authorization/privacy denials, budget
// exhaustion, and invalid configuration are never retryable.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	switch CodeOf(err) {
	case ErrCodeCanceled,
		ErrCodeDeadlineExceeded,
		ErrCodeAuthDenied,
		ErrCodeCrossDeviceDenied,
		ErrCodePrivacyDenied,
		ErrCodeBudgetExhausted,
		ErrCodeInvalidConfig,
		ErrCodeUnknownValidator,
		ErrCodeDuplicateValidator,
		ErrCodeRequiredCheckSkipped:
		return false
	default:
		return true
	}
}
