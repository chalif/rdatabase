// Package flusher drains the Redis dirty queue into the warehouse. It uses a
// best-effort cross-instance lock and idempotent inserts, so duplicate work
// after a crash is harmless.
package flusher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rdatabase/rdatabase/internal/buffer"
	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/warehouse"
)

// Flusher periodically moves dirty buffered events to the warehouse.
type Flusher struct {
	buf *buffer.Store
	wh  warehouse.Warehouse
	cfg config.FlushConfig
	log *slog.Logger

	mu      sync.Mutex // serializes Run's passes and manual TriggerFlush calls
	trigger chan struct{}
	m       metrics
}

func New(buf *buffer.Store, wh warehouse.Warehouse, cfg config.FlushConfig, log *slog.Logger) *Flusher {
	if log == nil {
		log = slog.Default()
	}
	return &Flusher{
		buf:     buf,
		wh:      wh,
		cfg:     cfg,
		log:     log,
		trigger: make(chan struct{}, 1),
	}
}

// Trigger requests an immediate flush. It never blocks; if a request is already
// pending it is coalesced.
func (f *Flusher) Trigger() {
	select {
	case f.trigger <- struct{}{}:
	default:
	}
}

// Run blocks until ctx is canceled, flushing on the configured interval and on
// Trigger calls. Call it in a goroutine.
func (f *Flusher) Run(ctx context.Context) {
	f.m.start(time.Now())
	defer f.m.stop()

	if f.cfg.Startup {
		if err := f.Flush(ctx); err != nil && !errors.Is(err, context.Canceled) {
			f.log.Warn("startup flush failed; events stay buffered", "error", err)
		}
	}

	delay := f.cfg.Interval.Duration
	timer := time.NewTimer(delay)
	defer timer.Stop()
	var backoff time.Duration
	var nextRetry time.Time

	for {
		forced := false
		select {
		case <-ctx.Done():
			return
		case <-f.trigger:
			forced = true
		case <-timer.C:
		}

		if !forced && time.Now().Before(nextRetry) {
			timer.Reset(time.Until(nextRetry))
			continue
		}

		err := f.Flush(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if backoff == 0 {
				backoff = f.cfg.Interval.Duration
			} else {
				backoff *= 2
			}
			if max := f.cfg.MaxBackoff.Duration; max > 0 && backoff > max {
				backoff = max
			}
			nextRetry = time.Now().Add(backoff)
			f.m.setNextRetry(nextRetry)
			f.log.Warn("flush failed; events stay buffered", "error", err, "retry_in", time.Until(nextRetry).Round(time.Second))
			delay = time.Until(nextRetry)
		} else {
			backoff = 0
			nextRetry = time.Time{}
			f.m.setNextRetry(time.Time{})
			delay = f.cfg.Interval.Duration
		}
		timer.Reset(delay)
	}
}

// Flush performs up to MaxBatches insert passes. It is safe to call concurrently
// with Run; calls are serialized.
func (f *Flusher) Flush(ctx context.Context) (err error) {
	if f.cfg.BatchSize <= 0 {
		return fmt.Errorf("flusher: invalid batch size %d", f.cfg.BatchSize)
	}
	defer func() {
		if err != nil {
			f.m.errorSeen(err, time.Now())
		} else {
			f.m.clearError()
		}
	}()
	f.mu.Lock()
	defer f.mu.Unlock()

	token, ok, err := f.buf.TryLock(ctx, f.cfg.LockTTL.Duration)
	if err != nil {
		return err
	}
	if !ok {
		f.log.Debug("flush skipped: another instance holds the lock")
		return nil
	}
	defer func() {
		// Use a fresh context: the caller's context may already be canceled
		// during shutdown, but the lock must still be released.
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		f.buf.Unlock(unlockCtx, token)
	}()

	total := 0
	for batch := 0; batch < f.cfg.MaxBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		events, err := f.buf.DirtyBatch(ctx, f.cfg.BatchSize)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			if total > 0 {
				f.log.Debug("flush complete", "events", total)
			}
			return nil
		}
		if err := f.wh.Insert(ctx, events); err != nil {
			return fmt.Errorf("insert batch: %w", err)
		}
		if err := f.buf.MarkFlushed(ctx, events); err != nil {
			return fmt.Errorf("mark flushed: %w", err)
		}
		total += len(events)
		f.m.batchDone(len(events), time.Now())
		f.log.Debug("flushed batch", "events", len(events))
	}
	if total > 0 {
		f.log.Debug("flush pass reached max_batches", "events", total)
	}
	return nil
}

// Snapshot is the JSON representation exposed by the stats endpoint.
type Snapshot struct {
	Running           bool       `json:"running"`
	FlushedTotal      uint64     `json:"flushed_total"`
	BatchesTotal      uint64     `json:"batches_total"`
	ErrorsTotal       uint64     `json:"errors_total"`
	ConsecutiveErrors int64      `json:"consecutive_errors"`
	LastBatchSize     int64      `json:"last_batch_size"`
	LastSuccess       *time.Time `json:"last_success,omitempty"`
	LastError         *time.Time `json:"last_error,omitempty"`
	LastErrorText     string     `json:"last_error_text,omitempty"`
	NextRetry         *time.Time `json:"next_retry,omitempty"`
}

func (f *Flusher) Snapshot() Snapshot {
	return f.m.snapshot(time.Now())
}

type metrics struct {
	running      atomic.Bool
	flushedTotal atomic.Uint64
	batchesTotal atomic.Uint64
	errorsTotal  atomic.Uint64
	consecutive  atomic.Int64
	lastBatch    atomic.Int64
	lastSuccess  atomic.Int64 // Unix ms; 0 means never
	lastError    atomic.Int64
	nextRetry    atomic.Int64
	errMu        sync.RWMutex
	lastErrText  string
}

func (m *metrics) start(now time.Time) { m.running.Store(true) }
func (m *metrics) stop()               { m.running.Store(false) }

func (m *metrics) batchDone(size int, now time.Time) {
	m.flushedTotal.Add(uint64(size))
	m.batchesTotal.Add(1)
	m.consecutive.Store(0)
	m.lastBatch.Store(int64(size))
	m.lastSuccess.Store(now.UnixMilli())
	m.errMu.Lock()
	m.lastErrText = ""
	m.errMu.Unlock()
}

func (m *metrics) clearError() {
	m.consecutive.Store(0)
	m.errMu.Lock()
	m.lastErrText = ""
	m.errMu.Unlock()
}

func (m *metrics) errorSeen(err error, now time.Time) {
	m.errorsTotal.Add(1)
	m.consecutive.Add(1)
	m.lastError.Store(now.UnixMilli())
	m.errMu.Lock()
	m.lastErrText = err.Error()
	m.errMu.Unlock()
}

func (m *metrics) setNextRetry(t time.Time) {
	if t.IsZero() {
		m.nextRetry.Store(0)
		return
	}
	m.nextRetry.Store(t.UnixMilli())
}

func (m *metrics) snapshot(now time.Time) Snapshot {
	s := Snapshot{
		Running:           m.running.Load(),
		FlushedTotal:      m.flushedTotal.Load(),
		BatchesTotal:      m.batchesTotal.Load(),
		ErrorsTotal:       m.errorsTotal.Load(),
		ConsecutiveErrors: m.consecutive.Load(),
		LastBatchSize:     m.lastBatch.Load(),
	}
	if v := m.lastSuccess.Load(); v > 0 {
		t := time.UnixMilli(v).UTC()
		s.LastSuccess = &t
	}
	if v := m.lastError.Load(); v > 0 {
		t := time.UnixMilli(v).UTC()
		s.LastError = &t
	}
	if v := m.nextRetry.Load(); v > 0 && v > now.UnixMilli() {
		t := time.UnixMilli(v).UTC()
		s.NextRetry = &t
	}
	m.errMu.RLock()
	s.LastErrorText = m.lastErrText
	m.errMu.RUnlock()
	return s
}
