package service_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/rdatabase/rdatabase/internal/buffer"
	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/domain"
	"github.com/rdatabase/rdatabase/internal/flusher"
	"github.com/rdatabase/rdatabase/internal/service"
	"github.com/rdatabase/rdatabase/internal/warehouse/memory"
)

type fixture struct {
	svc *service.Service
	buf *buffer.Store
	wh  *memory.Warehouse
	fl  *flusher.Flusher
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	cfg := config.Default()
	cfg.Redis.Prefix = "svc"
	cfg.Buffer.MaxBatchSize = 20
	cfg.Analytics.DefaultRange.Duration = 24 * time.Hour
	cfg.Analytics.MaxRange.Duration = 90 * 24 * time.Hour
	buf := buffer.NewWithClient(client, "svc", 1000)
	wh := memory.New()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Now().UTC().Truncate(time.Millisecond)
	svc := service.NewWithClock(buf, wh, cfg, log, func() time.Time { return now })
	fl := flusher.New(buf, wh, cfg.Flush, log)
	return &fixture{svc: svc, buf: buf, wh: wh, fl: fl, now: now}
}

func (f *fixture) create(t *testing.T, typ, user string, props map[string]any) *domain.Event {
	t.Helper()
	e, err := f.svc.Create(context.Background(), domain.CreateInput{Type: typ, UserID: user, Properties: props})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return e
}

func (f *fixture) flush(t *testing.T) {
	t.Helper()
	if err := f.fl.Flush(context.Background()); err != nil {
		t.Fatalf("flush: %v", err)
	}
}

func TestCRUDAndVersioning(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	e := f.create(t, "signup", "u1", map[string]any{"plan": "pro"})

	got, err := f.svc.Get(ctx, e.ID)
	if err != nil || got.Version != 1 {
		t.Fatalf("get: %+v %v", got, err)
	}
	plan := "enterprise"
	patched, err := f.svc.Update(ctx, e.ID, domain.Patch{Properties: &map[string]any{"plan": plan}}, nil)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if patched.Version != 2 || patched.Properties["plan"] != "enterprise" {
		t.Fatalf("unexpected patched event: %+v", patched)
	}
	// Stale If-Match must fail.
	one := uint64(1)
	if _, err := f.svc.Update(ctx, e.ID, domain.Patch{Type: strPtr("other")}, &one); !errors.Is(err, domain.ErrPrecondition) {
		t.Fatalf("expected precondition, got %v", err)
	}
	if err := f.svc.Delete(ctx, e.ID, nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := f.svc.Get(ctx, e.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	// Delete is idempotent.
	if err := f.svc.Delete(ctx, e.ID, nil); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}

func TestListMergesHotAndFlushedEvents(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	old := f.now.Add(-time.Minute)
	e1, err := f.svc.Create(ctx, domain.CreateInput{Type: "signup", UserID: "u1", Timestamp: &old})
	if err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	e2 := f.create(t, "purchase", "u1", nil)

	res, err := f.svc.List(ctx, domain.ListQuery{Filter: domain.Filter{Namespace: "default"}, Limit: 10})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(res.Events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(res.Events))
	}
	if res.Events[0].ID != e2.ID || res.Events[1].ID != e1.ID {
		t.Fatalf("wrong order: %+v", res.Events)
	}
	res, err = f.svc.List(ctx, domain.ListQuery{Filter: domain.Filter{Namespace: "default", Type: "signup"}, Limit: 10})
	if err != nil {
		t.Fatalf("filtered list: %v", err)
	}
	if len(res.Events) != 1 || res.Events[0].ID != e1.ID {
		t.Fatalf("unexpected filtered list: %+v", res.Events)
	}
}

func TestCountOverlaysDirtyUpdatesAndDeletes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	e1 := f.create(t, "signup", "u1", nil)
	e2 := f.create(t, "signup", "u2", nil)
	f.flush(t)

	res, err := f.svc.Count(ctx, domain.CountQuery{Filter: domain.Filter{Namespace: "default"}, GroupBy: domain.GroupByType, Limit: 10})
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if res.Total != 2 || res.Rows[0].Key != "signup" || res.Rows[0].Count != 2 {
		t.Fatalf("unexpected count: %+v", res)
	}

	// Change a type while the old version is still in the warehouse.
	if _, err := f.svc.Update(ctx, e1.ID, domain.Patch{Type: strPtr("signup_v2")}, nil); err != nil {
		t.Fatalf("update: %v", err)
	}
	res, err = f.svc.Count(ctx, domain.CountQuery{Filter: domain.Filter{Namespace: "default"}, GroupBy: domain.GroupByType, Limit: 10})
	if err != nil {
		t.Fatalf("count after update: %v", err)
	}
	if res.Total != 2 {
		t.Fatalf("expected total 2, got %d (%+v)", res.Total, res.Rows)
	}
	counts := map[string]uint64{}
	for _, row := range res.Rows {
		counts[row.Key] = row.Count
	}
	if counts["signup"] != 1 || counts["signup_v2"] != 1 {
		t.Fatalf("unexpected counts: %+v", counts)
	}

	// Delete e2 before it is flushed; its buffered tombstone must hide the
	// warehouse row.
	if err := f.svc.Delete(ctx, e2.ID, nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	res, err = f.svc.Count(ctx, domain.CountQuery{Filter: domain.Filter{Namespace: "default"}, GroupBy: domain.GroupByType, Limit: 10})
	if err != nil {
		t.Fatalf("count after delete: %v", err)
	}
	if res.Total != 1 || res.Rows[0].Key != "signup_v2" {
		t.Fatalf("unexpected counts after delete: %+v", res)
	}
}

func TestListOverlayHidesOldFilterFields(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	e := f.create(t, "signup", "u1", nil)
	f.flush(t)
	if _, err := f.svc.Update(ctx, e.ID, domain.Patch{
		Type:      strPtr("purchase"),
		Namespace: strPtr("other"),
	}, nil); err != nil {
		t.Fatalf("update: %v", err)
	}
	// The warehouse still has signup/default until the flush; neither the old
	// type nor the old namespace may leak into a merged read.
	res, err := f.svc.List(ctx, domain.ListQuery{Filter: domain.Filter{Namespace: "default"}, Limit: 10})
	if err != nil {
		t.Fatalf("list default: %v", err)
	}
	if len(res.Events) != 0 {
		t.Fatalf("stale warehouse row leaked: %+v", res.Events)
	}
	res, err = f.svc.List(ctx, domain.ListQuery{Filter: domain.Filter{Namespace: "other", Type: "purchase"}, Limit: 10})
	if err != nil {
		t.Fatalf("list other: %v", err)
	}
	if len(res.Events) != 1 || res.Events[0].ID != e.ID {
		t.Fatalf("updated event missing: %+v", res.Events)
	}
	count, err := f.svc.Count(ctx, domain.CountQuery{Filter: domain.Filter{Namespace: "default"}, GroupBy: domain.GroupByType, Limit: 10})
	if err != nil {
		t.Fatalf("count default: %v", err)
	}
	if count.Total != 0 {
		t.Fatalf("stale count: %+v", count)
	}
}

func TestUpdateAfterRedisEviction(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	old := f.now.Add(-2 * time.Hour)
	e, err := f.svc.Create(ctx, domain.CreateInput{Type: "old", Timestamp: &old})
	if err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	// Simulate hot-retention eviction of a clean event.
	if n, err := f.buf.Cleanup(ctx, time.Hour, 100); err != nil || n != 1 {
		t.Fatalf("cleanup n=%d err=%v", n, err)
	}
	if _, err := f.buf.Get(ctx, e.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected redis miss, got %v", err)
	}
	got, err := f.svc.Get(ctx, e.ID)
	if err != nil || got.ID != e.ID {
		t.Fatalf("warehouse get: %+v %v", got, err)
	}
	updated, err := f.svc.Update(ctx, e.ID, domain.Patch{UserID: strPtr("u2")}, nil)
	if err != nil {
		t.Fatalf("update from warehouse: %v", err)
	}
	if updated.Version != 2 || updated.UserID != "u2" {
		t.Fatalf("unexpected update: %+v", updated)
	}
	f.flush(t)
	got, err = f.wh.Get(ctx, e.ID)
	if err != nil || got.Version != 2 || got.UserID != "u2" {
		t.Fatalf("warehouse update: %+v %v", got, err)
	}
}

func TestCustomIDCannotResurrectDeletedEvent(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	e, err := f.svc.Create(ctx, domain.CreateInput{ID: "custom-1", Type: "signup"})
	if err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	if err := f.svc.Delete(ctx, e.ID, nil); err != nil {
		t.Fatal(err)
	}
	f.flush(t)
	if _, err := f.buf.Get(ctx, e.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("tombstone should be evicted after flush, got %v", err)
	}
	_, err = f.svc.Create(ctx, domain.CreateInput{ID: "custom-1", Type: "signup"})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected conflict for tombstoned id, got %v", err)
	}
}

func TestBatchAtomicallyRejectsDuplicateIDs(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, err := f.svc.CreateBatch(ctx, []domain.CreateInput{
		{ID: "same", Type: "a"},
		{ID: "same", Type: "b"},
	})
	if err == nil {
		t.Fatal("expected validation error")
	}
	if _, err := f.svc.Get(ctx, "same"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("no event should have been written, got %v", err)
	}
}

func strPtr(s string) *string { return &s }
