package cli

import "errors"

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
		return 0
	}

	return e.Code
}

// ExitCode extracts the process exit code for err (0 for nil, custom code for ExitError, else 1).
func ExitCode(err error) int {
	if err == nil {
		return 0
	}

	if exitErr, ok := errors.AsType[*ExitError](err); ok {
		return exitErr.Code
	}

	return 1
}
