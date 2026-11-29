package buffer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/rdatabase/rdatabase/internal/domain"
)

func newTestStore(t *testing.T) (*Store, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return NewWithClient(client, "test", 1000), mr
}

func testEvent(id, eventType string, ts time.Time) *domain.Event {
	return &domain.Event{
		ID:         id,
		Namespace:  "default",
		Type:       eventType,
		UserID:     "u1",
		Timestamp:  ts.UTC(),
		Properties: map[string]any{"n": 1},
		Version:    1,
		ReceivedAt: ts.UTC(),
		UpdatedAt:  ts.UTC(),
	}
}

func TestCreateGetAndConflict(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	e1 := testEvent("e1", "signup", now)
	e2 := testEvent("e2", "purchase", now.Add(-time.Minute))

	if err := st.CreateBatch(ctx, []*domain.Event{e1, e2}); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := st.Get(ctx, "e1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Type != "signup" || got.Version != 1 || got.Deleted {
		t.Fatalf("unexpected event: %+v", got)
	}
	if err := st.CreateBatch(ctx, []*domain.Event{testEvent("e1", "dup", now)}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if _, err := st.Get(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestUpsertDirtyAndMarkFlushed(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	e := testEvent("e1", "signup", now)
	if err := st.CreateBatch(ctx, []*domain.Event{e}); err != nil {
		t.Fatal(err)
	}

	updated := *e
	updated.Type = "signup_v2"
	updated.Version = 2
	updated.UpdatedAt = now.Add(time.Second)
	ok, err := st.Upsert(ctx, &updated, 1)
	if err != nil || !ok {
		t.Fatalf("upsert ok=%v err=%v", ok, err)
	}
	// Stale expected version must not overwrite.
	stale := *e
	stale.Type = "stale"
	stale.Version = 2
	ok, err = st.Upsert(ctx, &stale, 1)
	if err != nil || ok {
		t.Fatalf("expected CAS failure, ok=%v err=%v", ok, err)
	}

	dirty, err := st.DirtyBatch(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirty) != 1 || dirty[0].Type != "signup_v2" || dirty[0].Version != 2 {
		t.Fatalf("unexpected dirty: %+v", dirty)
	}
	if err := st.MarkFlushed(ctx, dirty); err != nil {
		t.Fatal(err)
	}
	dirty, err = st.DirtyBatch(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirty) != 0 {
		t.Fatalf("expected empty dirty queue, got %+v", dirty)
	}
	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Pending != 0 || stats.Hot != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestDeleteTombstoneAndCleanup(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	old := time.Now().UTC().Add(-2 * time.Hour)
	e := testEvent("e1", "signup", old)
	if err := st.CreateBatch(ctx, []*domain.Event{e}); err != nil {
		t.Fatal(err)
	}
	// An old dirty event must survive cleanup.
	if n, err := st.Cleanup(ctx, time.Hour, 10); err != nil || n != 0 {
		t.Fatalf("cleanup removed dirty event: n=%d err=%v", n, err)
	}

	dirty, err := st.DirtyBatch(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkFlushed(ctx, dirty); err != nil {
		t.Fatal(err)
	}
	if n, err := st.Cleanup(ctx, time.Hour, 10); err != nil || n != 1 {
		t.Fatalf("cleanup n=%d err=%v", n, err)
	}
	if _, err := st.Get(ctx, "e1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected evicted event, got %v", err)
	}

	// Tombstones are removed immediately after a successful flush.
	e2 := testEvent("e2", "signup", time.Now().UTC())
	if err := st.CreateBatch(ctx, []*domain.Event{e2}); err != nil {
		t.Fatal(err)
	}
	tomb := *e2
	tomb.Deleted = true
	tomb.Version = 2
	tomb.UpdatedAt = e2.UpdatedAt.Add(time.Second)
	if ok, err := st.Upsert(ctx, &tomb, 1); err != nil || !ok {
		t.Fatalf("tombstone upsert ok=%v err=%v", ok, err)
	}
	dirty, err = st.DirtyBatch(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkFlushed(ctx, dirty); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(ctx, "e2"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected tombstone removal, got %v", err)
	}
}

func TestRecentAndLock(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	events := []*domain.Event{
		testEvent("e1", "signup", now.Add(-2*time.Minute)),
		testEvent("e2", "purchase", now.Add(-time.Minute)),
		testEvent("e3", "signup", now),
	}
	if err := st.CreateBatch(ctx, events); err != nil {
		t.Fatal(err)
	}
	got, err := st.Recent(ctx, domain.Filter{Namespace: "default", Type: "signup"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "e3" || got[1].ID != "e1" {
		t.Fatalf("unexpected recent: %+v", got)
	}
	got, err = st.Recent(ctx, domain.Filter{Namespace: "default", From: now.Add(-90 * time.Second)}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2, got %d", len(got))
	}

	token, ok, err := st.TryLock(ctx, time.Minute)
	if err != nil || !ok {
		t.Fatalf("lock ok=%v err=%v", ok, err)
	}
	if _, ok, _ := st.TryLock(ctx, time.Minute); ok {
		t.Fatal("second lock should fail")
	}
	st.Unlock(ctx, token)
	if _, ok, err := st.TryLock(ctx, time.Minute); err != nil || !ok {
		t.Fatalf("lock after unlock ok=%v err=%v", ok, err)
	}
}
