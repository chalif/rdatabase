package domain

import (
	"errors"
	"testing"
	"time"
)

func TestNewEventDefaultsAndValidation(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	e, err := NewEvent(CreateInput{Type: "signup", UserID: "u1", Properties: map[string]any{"plan": "pro"}}, now, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if e.Namespace != DefaultNamespace || e.Version != 1 || e.Timestamp != now || e.ReceivedAt != now {
		t.Fatalf("unexpected defaults: %+v", e)
	}
	if !ValidID(e.ID) {
		t.Fatalf("generated id is invalid: %q", e.ID)
	}

	bad := []CreateInput{
		{Type: ""},
		{Type: "bad type"},
		{Type: "ok", Namespace: "bad namespace"},
		{Type: "ok", Timestamp: ptrTime(now.Add(10 * time.Minute))},
		{Type: "ok", Properties: map[string]any{"blob": string(make([]byte, 70_000))}},
	}
	for i, in := range bad {
		if _, err := NewEvent(in, now, DefaultLimits()); err == nil {
			t.Fatalf("case %d should fail", i)
		}
	}
}

func TestCustomID(t *testing.T) {
	now := time.Now().UTC()
	e, err := NewEvent(CreateInput{ID: "custom-1", Type: "signup"}, now, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "custom-1" {
		t.Fatalf("id: %s", e.ID)
	}
	if _, err := NewEvent(CreateInput{ID: "has space", Type: "signup"}, now, DefaultLimits()); err == nil {
		t.Fatal("invalid id accepted")
	}
}

func TestPatchApply(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	base, err := NewEvent(CreateInput{Type: "signup", UserID: "u1", Properties: map[string]any{"a": 1}}, now, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if (Patch{}).Empty() != true {
		t.Fatal("empty patch not detected")
	}
	if _, err := (Patch{}).Apply(*base, now, DefaultLimits()); err == nil {
		t.Fatal("empty patch accepted")
	}
	if _, err := (Patch{Type: str("bad type")}).Apply(*base, now, DefaultLimits()); err == nil {
		t.Fatal("invalid type accepted")
	}
	next, err := (Patch{
		Type:       str("purchase"),
		UserID:     str(""),
		Properties: &map[string]any{"b": 2},
	}).Apply(*base, now, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if next.Type != "purchase" || next.UserID != "" || next.Properties["b"] != 2 {
		t.Fatalf("unexpected patch result: %+v", next)
	}
	if err := next.Validate(now, DefaultLimits()); err != nil {
		t.Fatal(err)
	}
}

func TestPatchDoesNotMutateBase(t *testing.T) {
	now := time.Now().UTC()
	base, _ := NewEvent(CreateInput{Type: "signup", Properties: map[string]any{"a": 1}}, now, DefaultLimits())
	if _, err := (Patch{Properties: &map[string]any{"b": 2}}).Apply(*base, now, DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	if _, ok := base.Properties["b"]; ok {
		t.Fatal("base properties were mutated")
	}
}

func TestValidationErrorField(t *testing.T) {
	_, err := NewEvent(CreateInput{Type: "bad type"}, time.Now(), DefaultLimits())
	ve, ok := AsValidation(err)
	if !ok || ve.Field != "type" {
		t.Fatalf("unexpected error: %#v", err)
	}
	if errors.Is(err, ErrNotFound) {
		t.Fatal("unexpected sentinel match")
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
func str(s string) *string           { return &s }
