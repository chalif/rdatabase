package rdatabase

import (
	"errors"
	"fmt"
	"time"
)

// GroupBy values accepted by the analytics endpoint.
const (
	GroupByType      = "type"
	GroupByNamespace = "namespace"
	GroupByUserID    = "user_id"
)

// Event is a record returned by the server.
type Event struct {
	ID         string         `json:"id"`
	Namespace  string         `json:"namespace"`
	Type       string         `json:"type"`
	UserID     string         `json:"user_id,omitempty"`
	Timestamp  time.Time      `json:"timestamp"`
	Properties map[string]any `json:"properties"`
	Version    uint64         `json:"version"`
	Deleted    bool           `json:"deleted,omitempty"`
	ReceivedAt time.Time      `json:"received_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

// EventInput is the payload for Capture and CaptureBatch. Timestamp is optional;
// the server uses its own clock when it is nil.
type EventInput struct {
	ID         string         `json:"id,omitempty"`
	Namespace  string         `json:"namespace,omitempty"`
	Type       string         `json:"type"`
	UserID     string         `json:"user_id,omitempty"`
	Timestamp  *time.Time     `json:"timestamp,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
}

// Patch updates selected event fields. Nil fields are left unchanged.
type Patch struct {
	Type       *string         `json:"type,omitempty"`
	Namespace  *string         `json:"namespace,omitempty"`
	UserID     *string         `json:"user_id,omitempty"`
	Timestamp  *time.Time      `json:"timestamp,omitempty"`
	Properties *map[string]any `json:"properties,omitempty"`
}

// ListParams filters and paginates List.
type ListParams struct {
	Namespace string
	Type      string
	UserID    string
	From      time.Time
	To        time.Time
	Limit     int
	Offset    int
}

// ListResult is a page of events.
type ListResult struct {
	Events []*Event `json:"events"`
	Limit  int      `json:"limit"`
	Offset int      `json:"offset"`
}

// CountParams filters grouped counts.
type CountParams struct {
	Namespace string
	Type      string
	UserID    string
	From      time.Time
	To        time.Time
	GroupBy   string
	Limit     int
}

// CountResult is a grouped analytics response.
type CountResult struct {
	GroupBy      string       `json:"group_by"`
	From         time.Time    `json:"from"`
	To           time.Time    `json:"to"`
	Total        uint64       `json:"total"`
	Rows         []GroupCount `json:"rows"`
	PendingDirty int          `json:"pending_dirty,omitempty"`
}

// GroupCount is one aggregation row.
type GroupCount struct {
	Key   string `json:"key"`
	Count uint64 `json:"count"`
}

// Version returns a pointer suitable for Update/Delete optimistic concurrency.
func Version(v uint64) *uint64 { return &v }

// Time returns a pointer suitable for EventInput.Timestamp.
func Time(t time.Time) *time.Time { return &t }

// String returns a pointer for Patch fields.
func String(s string) *string { return &s }

// Properties returns a pointer for Patch.Properties.
func Properties(p map[string]any) *map[string]any { return &p }

// APIError is a non-2xx response from rdatabase.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	Field      string
	RequestID  string
}

func (e *APIError) Error() string {
	if e.Field != "" {
		return fmt.Sprintf("rdatabase: %s (%s, field %s, HTTP %d)", e.Message, e.Code, e.Field, e.StatusCode)
	}
	return fmt.Sprintf("rdatabase: %s (%s, HTTP %d)", e.Message, e.Code, e.StatusCode)
}

// IsNotFound reports whether err is a 404 API error.
func IsNotFound(err error) bool { return hasStatus(err, 404) }

// IsConflict reports whether err is a 409 API error.
func IsConflict(err error) bool { return hasStatus(err, 409) }

// IsPrecondition reports whether err is a 412 API error.
func IsPrecondition(err error) bool { return hasStatus(err, 412) }

func hasStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == status
}
