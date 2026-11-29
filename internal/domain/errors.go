package domain

import (
	"errors"
	"fmt"
)

// Sentinel errors returned by the service layer. The HTTP layer maps them to
// status codes, SDKs receive a stable machine-readable code instead.
var (
	ErrNotFound     = errors.New("event not found")
	ErrConflict     = errors.New("event already exists")
	ErrPrecondition = errors.New("version precondition failed")
	ErrUnavailable  = errors.New("storage temporarily unavailable")
	ErrTooLarge     = errors.New("request exceeds configured limit")
)

// ValidationError describes a malformed field. Field is the JSON field name.
type ValidationError struct {
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

func invalid(field, format string, args ...any) error {
	return &ValidationError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// AsValidation returns the ValidationError inside err, if any.
func AsValidation(err error) (*ValidationError, bool) {
	var ve *ValidationError
	if errors.As(err, &ve) {
		return ve, true
	}
	return nil, false
}
