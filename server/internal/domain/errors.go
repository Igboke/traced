package domain

import "errors"

var (
	// ErrTraceNotFound means the trace does not exist, has no root, or is outside the window.
	ErrTraceNotFound = errors.New("trace not found")
	// ErrInvalidTraceID means a trace id is not a canonical UUID.
	ErrInvalidTraceID = errors.New("invalid trace id")
)

// ValidationError is returned for malformed client input. Adapters map it to HTTP 400.
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string {
	return e.Message
}

// NewValidationError builds a ValidationError with a human-readable message.
func NewValidationError(message string) *ValidationError {
	return &ValidationError{Message: message}
}
