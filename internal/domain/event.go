package domain

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	// DefaultNamespace is used when neither the event nor the client selects one.
	DefaultNamespace = "default"

	// MaxEventBytes is the default serialized size limit for Properties.
	MaxEventBytes = 64 * 1024
)

var (
	identifierRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	idRe         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

// Event is the canonical record stored in Redis and ClickHouse.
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

// CreateInput is the client-facing payload for POST /v1/events.
type CreateInput struct {
	ID         string         `json:"id,omitempty"`
	Namespace  string         `json:"namespace,omitempty"`
	Type       string         `json:"type"`
	UserID     string         `json:"user_id,omitempty"`
	Timestamp  *time.Time     `json:"timestamp,omitempty"`
	Properties map[string]any `json:"properties,omitempty"`
}

// Limits controls validation of untrusted input.
type Limits struct {
	MaxEventBytes int
	MaxClockSkew  time.Duration
}

// DefaultLimits returns the limits used when configuration is omitted.
func DefaultLimits() Limits {
	return Limits{MaxEventBytes: MaxEventBytes, MaxClockSkew: 5 * time.Minute}
}

// ValidID reports whether id is safe to use as an event identifier.
func ValidID(id string) bool { return idRe.MatchString(id) }

// ValidNamespace reports whether namespace matches the identifier rules.
func ValidNamespace(namespace string) bool { return identifierRe.MatchString(namespace) }

// ValidType reports whether an event type matches the identifier rules.
func ValidType(eventType string) bool { return identifierRe.MatchString(eventType) }

// NewID returns a random RFC 4122 version 4 UUID. IDs are generated on the
// server unless the client supplies its own (useful for idempotent ingestion).
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure means the process cannot safely generate IDs.
		panic("rdatabase: crypto/rand unavailable: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:])
}

// NewEvent validates input and builds a new active event at version 1.
func NewEvent(in CreateInput, now time.Time, limits Limits) (*Event, error) {
	if limits.MaxEventBytes <= 0 {
		limits.MaxEventBytes = MaxEventBytes
	}
	if limits.MaxClockSkew <= 0 {
		limits.MaxClockSkew = 5 * time.Minute
	}
	now = now.UTC()

	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = NewID()
	}
	namespace := strings.TrimSpace(in.Namespace)
	if namespace == "" {
		namespace = DefaultNamespace
	}
	eventType := strings.TrimSpace(in.Type)
	timestamp := now
	if in.Timestamp != nil {
		timestamp = in.Timestamp.UTC()
	}
	properties := in.Properties
	if properties == nil {
		properties = map[string]any{}
	}

	event := &Event{
		ID:         id,
		Namespace:  namespace,
		Type:       eventType,
		UserID:     strings.TrimSpace(in.UserID),
		Timestamp:  timestamp,
		Properties: properties,
		Version:    1,
		ReceivedAt: now,
		UpdatedAt:  now,
	}
	if err := event.Validate(now, limits); err != nil {
		return nil, err
	}
	return event, nil
}

// Validate checks invariants that must hold for every stored event.
func (e *Event) Validate(now time.Time, limits Limits) error {
	if e == nil {
		return invalid("", "event is required")
	}
	if !idRe.MatchString(e.ID) {
		return invalid("id", "must match %s", idRe.String())
	}
	if !identifierRe.MatchString(e.Namespace) {
		return invalid("namespace", "must match %s", identifierRe.String())
	}
	if !identifierRe.MatchString(e.Type) {
		return invalid("type", "must match %s", identifierRe.String())
	}
	if len(e.UserID) > 256 {
		return invalid("user_id", "must be at most 256 bytes")
	}
	for _, r := range e.UserID {
		if unicode.IsControl(r) {
			return invalid("user_id", "must not contain control characters")
		}
	}
	if e.Timestamp.IsZero() {
		return invalid("timestamp", "is required")
	}
	if e.Timestamp.Year() < 1970 {
		return invalid("timestamp", "must be after 1970-01-01")
	}
	if limits.MaxClockSkew > 0 && e.Timestamp.After(now.Add(limits.MaxClockSkew)) {
		return invalid("timestamp", "is more than %s in the future", limits.MaxClockSkew)
	}
	if e.Version == 0 {
		return invalid("version", "must be greater than zero")
	}
	if e.Properties == nil {
		e.Properties = map[string]any{}
	}
	raw, err := json.Marshal(e.Properties)
	if err != nil {
		return invalid("properties", "must be JSON serializable: %v", err)
	}
	if limits.MaxEventBytes > 0 && len(raw) > limits.MaxEventBytes {
		return &ValidationError{
			Field:   "properties",
			Message: "serialized size " + itoa(len(raw)) + " exceeds limit " + itoa(limits.MaxEventBytes) + " bytes",
		}
	}
	return nil
}

func itoa(n int) string {
	// Small local helper keeps validation errors allocation-light.
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = digits[n%10]
		n /= 10
	}
	return string(buf[i:])
}

// Patch is a partial update. Nil fields are left untouched; an empty
// properties object clears the event's properties.
type Patch struct {
	Type       *string         `json:"type,omitempty"`
	Namespace  *string         `json:"namespace,omitempty"`
	UserID     *string         `json:"user_id,omitempty"`
	Timestamp  *time.Time      `json:"timestamp,omitempty"`
	Properties *map[string]any `json:"properties,omitempty"`
}

// Empty reports whether the patch contains no mutable fields.
func (p Patch) Empty() bool {
	return p.Type == nil && p.Namespace == nil && p.UserID == nil && p.Timestamp == nil && p.Properties == nil
}

// Apply returns a copy of base with the patch applied. Version is not bumped;
// the service owns versioning.
func (p Patch) Apply(base Event, now time.Time, limits Limits) (*Event, error) {
	if p.Empty() {
		return nil, invalid("", "patch must contain at least one field")
	}
	next := base
	next.Properties = cloneMap(base.Properties)
	if p.Type != nil {
		next.Type = strings.TrimSpace(*p.Type)
	}
	if p.Namespace != nil {
		next.Namespace = strings.TrimSpace(*p.Namespace)
	}
	if p.UserID != nil {
		next.UserID = strings.TrimSpace(*p.UserID)
	}
	if p.Timestamp != nil {
		next.Timestamp = p.Timestamp.UTC()
	}
	if p.Properties != nil {
		next.Properties = cloneMap(*p.Properties)
		if next.Properties == nil {
			next.Properties = map[string]any{}
		}
	}
	next.UpdatedAt = now.UTC()
	if err := next.Validate(now.UTC(), limits); err != nil {
		return nil, err
	}
	return &next, nil
}

// WithVersion returns a shallow copy at the given version.
func (e Event) WithVersion(v uint64) Event {
	e.Version = v
	return e
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
