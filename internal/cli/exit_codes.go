package cli

import (
	"errors"

	"github.com/voidvenom/gitspend/internal/guard"
	"github.com/voidvenom/gitspend/internal/license"
)

const (
	// ExitSuccess indicates successful completion (including guard pass and guard --dry-run preview).
	ExitSuccess = 0
	// ExitOperationalError indicates a runtime, configuration, flag-validation, or log-parsing failure.
	ExitOperationalError = 1
	// ExitPolicyViolation indicates a budget, waste, or tool-error policy limit was breached.
	ExitPolicyViolation = guard.ExitViolation
	// ExitLicenseRequired indicates a Pro/Team capability was invoked without an active valid license.
	ExitLicenseRequired = 3
)

// ExitError wraps an error with a deterministic process exit code.
type ExitError struct {
	Code int
	Err  error
}

// Error returns the underlying error message.
func (e *ExitError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}

	return e.Err.Error()
}

// Unwrap returns the wrapped error for errors.Is / errors.AsType inspection.
func (e *ExitError) Unwrap() error {
	if e == nil {
		return nil
	}

	return e.Err
}

// ExitCode returns the process exit code associated with this error.
func (e *ExitError) ExitCode() int {
	if e == nil {
		return ExitSuccess
	}

	return e.Code
}

// ExitCode extracts the process exit code for err:
//   - 0 (ExitSuccess) for nil
//   - custom Code for *ExitError
//   - 3 (ExitLicenseRequired) for license.ErrProRequired
//   - 1 (ExitOperationalError) for all other errors.
func ExitCode(err error) int {
	if err == nil {
		return ExitSuccess
	}

	if exitErr, ok := errors.AsType[*ExitError](err); ok {
		return exitErr.Code
	}

	if errors.Is(err, license.ErrProRequired) {
		return ExitLicenseRequired
	}

	return ExitOperationalError
}
