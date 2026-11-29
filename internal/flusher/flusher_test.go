package flusher_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/rdatabase/rdatabase/internal/buffer"
	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/domain"
	"github.com/rdatabase/rdatabase/internal/flusher"
	"github.com/rdatabase/rdatabase/internal/warehouse/memory"
)

type flakyWarehouse struct {
	mu   sync.Mutex
	fail bool
	mem  *memory.Warehouse
}

func (f *flakyWarehouse) Insert(ctx context.Context, events []*domain.Event) error {
	f.mu.Lock()
	fail := f.fail
	f.mu.Unlock()
	if fail {
		return errors.New("warehouse down")
	}
	return f.mem.Insert(ctx, events)
}
func (f *flakyWarehouse) Get(ctx context.Context, id string) (*domain.Event, error) {
	return f.mem.Get(ctx, id)
}
func (f *flakyWarehouse) List(ctx context.Context, q domain.ListQuery) ([]*domain.Event, error) {
	return f.mem.List(ctx, q)
}
func (f *flakyWarehouse) Count(ctx context.Context, q domain.CountQuery) ([]domain.GroupCount, error) {
	return f.mem.Count(ctx, q)
}
func (f *flakyWarehouse) Ping(context.Context) error         { return nil }
func (f *flakyWarehouse) EnsureSchema(context.Context) error { return nil }
func (f *flakyWarehouse) Close() error                       { return nil }

func (f *flakyWarehouse) setFail(v bool) {
	f.mu.Lock()
	f.fail = v
	f.mu.Unlock()
}

func setup(t *testing.T, batch, maxBatches int) (*buffer.Store, *flakyWarehouse, *flusher.Flusher) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	buf := buffer.NewWithClient(client, "fl", 1000)
	wh := &flakyWarehouse{mem: memory.New()}
	cfg := config.Default().Flush
	cfg.BatchSize = batch
	cfg.MaxBatches = maxBatches
	cfg.LockTTL.Duration = time.Minute
	fl := flusher.New(buf, wh, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return buf, wh, fl
}

func addEvents(t *testing.T, buf *buffer.Store, n int) {
	t.Helper()
	now := time.Now().UTC()
	events := make([]*domain.Event, 0, n)
	for i := 0; i < n; i++ {
		events = append(events, &domain.Event{
			ID:        "e" + string(rune('a'+i)),
			Namespace: "default",
			Type:      "test",
			Timestamp: now.Add(time.Duration(i) * time.Millisecond),
			Version:   1, ReceivedAt: now, UpdatedAt: now,
			Properties: map[string]any{},
		})
	}
	if err := buf.CreateBatch(context.Background(), events); err != nil {
		t.Fatal(err)
	}
}

func TestFlushRetriesAfterFailure(t *testing.T) {
	ctx := context.Background()
	buf, wh, fl := setup(t, 100, 10)
	addEvents(t, buf, 2)
	wh.setFail(true)
	if err := fl.Flush(ctx); err == nil {
		t.Fatal("expected flush failure")
	}
	dirty, err := buf.DirtyBatch(ctx, 10)
	if err != nil || len(dirty) != 2 {
		t.Fatalf("dirty should remain after failure: n=%d err=%v", len(dirty), err)
	}
	wh.setFail(false)
	if err := fl.Flush(ctx); err != nil {
		t.Fatalf("retry flush: %v", err)
	}
	dirty, _ = buf.DirtyBatch(ctx, 10)
	if len(dirty) != 0 {
		t.Fatalf("dirty queue not cleared: %+v", dirty)
	}
	if _, err := wh.Get(ctx, "ea"); err != nil {
		t.Fatalf("warehouse missing event: %v", err)
	}
	snap := fl.Snapshot()
	if snap.FlushedTotal != 2 || snap.ErrorsTotal != 1 {
		t.Fatalf("unexpected metrics: %+v", snap)
	}
}

func TestMaxBatchesLeavesRemainderForNextPass(t *testing.T) {
	ctx := context.Background()
	buf, _, fl := setup(t, 2, 1)
	addEvents(t, buf, 3)
	if err := fl.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	dirty, _ := buf.DirtyBatch(ctx, 10)
	if len(dirty) != 1 {
		t.Fatalf("expected one remaining event, got %d", len(dirty))
	}
	if err := fl.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	dirty, _ = buf.DirtyBatch(ctx, 10)
	if len(dirty) != 0 {
		t.Fatalf("expected empty queue, got %d", len(dirty))
	}
}

func TestConcurrentFlushIsSerialized(t *testing.T) {
	buf, _, fl := setup(t, 100, 10)
	addEvents(t, buf, 5)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- fl.Flush(context.Background())
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("flush: %v", err)
		}
	}
	dirty, _ := buf.DirtyBatch(context.Background(), 10)
	if len(dirty) != 0 {
		t.Fatalf("events left: %+v", dirty)
	}
}
