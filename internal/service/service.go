// Package service contains the CRUD and query semantics that sit between the
// Redis buffer and the durable warehouse.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/rdatabase/rdatabase/internal/buffer"
	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/domain"
	"github.com/rdatabase/rdatabase/internal/warehouse"
)

const maxCASRetries = 5

// Service exposes event CRUD, merged reads and analytics.
type Service struct {
	buf   *buffer.Store
	wh    warehouse.Warehouse
	cfg   config.Config
	log   *slog.Logger
	now   func() time.Time
	limit domain.Limits
}

func New(buf *buffer.Store, wh warehouse.Warehouse, cfg config.Config, log *slog.Logger) *Service {
	return NewWithClock(buf, wh, cfg, log, time.Now)
}

// NewWithClock is useful in tests that need deterministic timestamps.
func NewWithClock(buf *buffer.Store, wh warehouse.Warehouse, cfg config.Config, log *slog.Logger, now func() time.Time) *Service {
	if log == nil {
		log = slog.Default()
	}
	if now == nil {
		now = time.Now
	}
	return &Service{
		buf: buf,
		wh:  wh,
		cfg: cfg,
		log: log,
		now: now,
		limit: domain.Limits{
			MaxEventBytes: cfg.Buffer.MaxEventBytes,
			MaxClockSkew:  cfg.Buffer.MaxClockSkew.Duration,
		},
	}
}

// Create validates and buffers a single event.
func (s *Service) Create(ctx context.Context, in domain.CreateInput) (*domain.Event, error) {
	events, err := s.create(ctx, []domain.CreateInput{in})
	if err != nil {
		return nil, err
	}
	return events[0], nil
}

// CreateBatch validates and atomically buffers a batch of events. Either all
// events are accepted or none are.
func (s *Service) CreateBatch(ctx context.Context, inputs []domain.CreateInput) ([]*domain.Event, error) {
	return s.create(ctx, inputs)
}

func (s *Service) create(ctx context.Context, inputs []domain.CreateInput) ([]*domain.Event, error) {
	if len(inputs) == 0 {
		return nil, &domain.ValidationError{Message: "at least one event is required"}
	}
	if max := s.cfg.Buffer.MaxBatchSize; len(inputs) > max {
		return nil, &domain.ValidationError{Field: "events", Message: fmt.Sprintf("batch size %d exceeds limit %d", len(inputs), max)}
	}
	now := s.now().UTC()
	events := make([]*domain.Event, 0, len(inputs))
	seen := make(map[string]struct{}, len(inputs))
	custom := make([]*domain.Event, 0, len(inputs))
	for _, in := range inputs {
		e, err := domain.NewEvent(in, now, s.limit)
		if err != nil {
			return nil, err
		}
		if _, ok := seen[e.ID]; ok {
			return nil, &domain.ValidationError{Field: "id", Message: "duplicate id in batch: " + e.ID}
		}
		seen[e.ID] = struct{}{}
		if strings.TrimSpace(in.ID) != "" {
			custom = append(custom, e)
		}
		events = append(events, e)
	}

	// A client-supplied id could refer to a record that was deleted long ago and
	// has already been evicted from Redis. Ask the warehouse before accepting it,
	// otherwise a lower-version create could be shadowed by the tombstone forever.
	for _, e := range custom {
		_, err := s.wh.Get(ctx, e.ID)
		switch {
		case err == nil:
			return nil, fmt.Errorf("%w: %s", domain.ErrConflict, e.ID)
		case errors.Is(err, domain.ErrNotFound):
			// Fine: the id is free.
		default:
			return nil, fmt.Errorf("%w: check id in warehouse: %v", domain.ErrUnavailable, err)
		}
	}

	if err := s.buf.CreateBatch(ctx, events); err != nil {
		return nil, err
	}
	return events, nil
}

// Get returns the newest version of an event, preferring the Redis buffer.
func (s *Service) Get(ctx context.Context, id string) (*domain.Event, error) {
	if !domain.ValidID(id) {
		return nil, &domain.ValidationError{Field: "id", Message: "invalid event id"}
	}
	buffered, bufErr := s.buf.Get(ctx, id)
	if bufErr == nil {
		if buffered.Deleted {
			return nil, domain.ErrNotFound
		}
		return buffered, nil
	}
	if !errors.Is(bufErr, domain.ErrNotFound) {
		s.log.Warn("redis get failed; falling back to warehouse", "id", id, "error", bufErr)
	}

	event, whErr := s.wh.Get(ctx, id)
	if whErr == nil {
		if event.Deleted {
			return nil, domain.ErrNotFound
		}
		return event, nil
	}
	if errors.Is(whErr, domain.ErrNotFound) {
		if bufErr != nil && !errors.Is(bufErr, domain.ErrNotFound) {
			return nil, fmt.Errorf("%w: redis: %v", domain.ErrUnavailable, bufErr)
		}
		return nil, domain.ErrNotFound
	}
	return nil, fmt.Errorf("%w: warehouse: %v", domain.ErrUnavailable, whErr)
}

// Update applies a patch with optimistic concurrency. expectedVersion may be nil
// to let the service retry CAS conflicts automatically.
func (s *Service) Update(ctx context.Context, id string, patch domain.Patch, expectedVersion *uint64) (*domain.Event, error) {
	if !domain.ValidID(id) {
		return nil, &domain.ValidationError{Field: "id", Message: "invalid event id"}
	}
	if patch.Empty() {
		return nil, &domain.ValidationError{Message: "patch must contain at least one field"}
	}
	for attempt := 0; attempt < maxCASRetries; attempt++ {
		base, err := s.readForUpdate(ctx, id)
		if err != nil {
			return nil, err
		}
		if expectedVersion != nil && *expectedVersion != base.Version {
			return nil, fmt.Errorf("%w: current version is %d", domain.ErrPrecondition, base.Version)
		}
		next, err := patch.Apply(*base, s.now().UTC(), s.limit)
		if err != nil {
			return nil, err
		}
		next.Version = base.Version + 1
		ok, err := s.buf.Upsert(ctx, next, base.Version)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrUnavailable, err)
		}
		if ok {
			return next, nil
		}
		if expectedVersion != nil {
			return nil, fmt.Errorf("%w: event changed concurrently", domain.ErrPrecondition)
		}
	}
	return nil, fmt.Errorf("%w: too many concurrent updates", domain.ErrConflict)
}

// Delete writes a soft-delete tombstone. It is idempotent.
func (s *Service) Delete(ctx context.Context, id string, expectedVersion *uint64) error {
	if !domain.ValidID(id) {
		return &domain.ValidationError{Field: "id", Message: "invalid event id"}
	}
	for attempt := 0; attempt < maxCASRetries; attempt++ {
		base, err := s.readForUpdate(ctx, id)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) && expectedVersion == nil {
				return nil
			}
			return err
		}
		if base.Deleted {
			if expectedVersion == nil || *expectedVersion == base.Version {
				return nil
			}
			return fmt.Errorf("%w: current version is %d", domain.ErrPrecondition, base.Version)
		}
		if expectedVersion != nil && *expectedVersion != base.Version {
			return fmt.Errorf("%w: current version is %d", domain.ErrPrecondition, base.Version)
		}
		tombstone := *base
		tombstone.Deleted = true
		tombstone.Version = base.Version + 1
		tombstone.UpdatedAt = s.now().UTC()
		ok, err := s.buf.Upsert(ctx, &tombstone, base.Version)
		if err != nil {
			return fmt.Errorf("%w: %v", domain.ErrUnavailable, err)
		}
		if ok {
			return nil
		}
		if expectedVersion != nil {
			return fmt.Errorf("%w: event changed concurrently", domain.ErrPrecondition)
		}
	}
	return fmt.Errorf("%w: too many concurrent deletes", domain.ErrConflict)
}

func (s *Service) readForUpdate(ctx context.Context, id string) (*domain.Event, error) {
	e, err := s.buf.Get(ctx, id)
	if err == nil {
		if e.Deleted {
			return nil, domain.ErrNotFound
		}
		return e, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("%w: redis: %v", domain.ErrUnavailable, err)
	}
	e, err = s.wh.Get(ctx, id)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("%w: warehouse: %v", domain.ErrUnavailable, err)
	}
	if e.Deleted {
		return nil, domain.ErrNotFound
	}
	return e, nil
}

// List returns a merged view: buffered events override warehouse versions, and
// deleted tombstones hide warehouse rows even before the tombstone is flushed.
func (s *Service) List(ctx context.Context, q domain.ListQuery) (*domain.ListResult, error) {
	if err := s.normalizeList(&q); err != nil {
		return nil, err
	}
	need := q.Limit + q.Offset

	hot, hotErr := s.buf.Recent(ctx, q.Filter, need)
	if hotErr != nil {
		s.log.Warn("redis list failed; serving warehouse only", "error", hotErr)
	}
	dirty, dirtyErr := s.buf.DirtyBatch(ctx, s.cfg.Analytics.MaxDirtyOverlay+1)
	if dirtyErr != nil {
		if hotErr == nil {
			return nil, fmt.Errorf("%w: redis dirty overlay: %v", domain.ErrUnavailable, dirtyErr)
		}
		dirty = nil
	} else if len(dirty) > s.cfg.Analytics.MaxDirtyOverlay {
		return nil, fmt.Errorf("%w: more than %d buffered records; wait for the next flush", domain.ErrUnavailable, s.cfg.Analytics.MaxDirtyOverlay)
	}

	// Every dirty id is hidden from the warehouse query. A dirty update may have
	// changed namespace/type/timestamp, so the old warehouse row is not
	// necessarily matched by the current filter and cannot be deduplicated by id
	// alone.
	exclude := make([]string, 0, len(dirty))
	for _, e := range dirty {
		exclude = append(exclude, e.ID)
	}
	chLimit := need*2 + 25 + len(dirty)
	if chLimit > 50_000 {
		chLimit = 50_000
	}
	cold, chErr := s.wh.List(ctx, domain.ListQuery{Filter: q.Filter, Limit: chLimit, ExcludeIDs: exclude})
	if chErr != nil && hotErr != nil {
		return nil, fmt.Errorf("%w: redis: %v; warehouse: %v", domain.ErrUnavailable, hotErr, chErr)
	}
	if chErr != nil {
		return nil, fmt.Errorf("%w: warehouse: %v", domain.ErrUnavailable, chErr)
	}
	overlay := make([]*domain.Event, 0, len(hot)+len(dirty))
	overlay = append(overlay, hot...)
	overlay = append(overlay, dirty...)
	events := mergeEvents(overlay, cold)
	filtered := events[:0]
	for _, e := range events {
		if matches(q.Filter, e) {
			filtered = append(filtered, e)
		}
	}
	events = filtered
	sortEvents(events)
	if q.Offset >= len(events) {
		events = nil
	} else {
		events = events[q.Offset:]
	}
	if len(events) > q.Limit {
		events = events[:q.Limit]
	}
	if events == nil {
		events = make([]*domain.Event, 0)
	}
	return &domain.ListResult{Events: events, Limit: q.Limit, Offset: q.Offset}, nil
}

// Count merges warehouse aggregates with buffered (dirty) records. All dirty ids
// are excluded from the warehouse query, so updates and deletes are reflected
// even when the warehouse still holds the previous version.
func (s *Service) Count(ctx context.Context, q domain.CountQuery) (*domain.CountResult, error) {
	if err := s.normalizeCount(&q); err != nil {
		return nil, err
	}
	maxDirty := s.cfg.Analytics.MaxDirtyOverlay
	dirty, err := s.buf.DirtyBatch(ctx, maxDirty+1)
	if err != nil {
		return nil, fmt.Errorf("%w: redis: %v", domain.ErrUnavailable, err)
	}
	if len(dirty) > maxDirty {
		return nil, fmt.Errorf("%w: more than %d buffered records; wait for the next flush", domain.ErrUnavailable, maxDirty)
	}

	exclude := make([]string, 0, len(dirty))
	groups := make(map[string]uint64, 8)
	for _, e := range dirty {
		exclude = append(exclude, e.ID)
		if e.Deleted || !matches(q.Filter, e) {
			continue
		}
		groups[groupKey(e, q.GroupBy)]++
	}

	cold, err := s.wh.Count(ctx, domain.CountQuery{
		Filter:     q.Filter,
		GroupBy:    q.GroupBy,
		Limit:      q.Limit,
		ExcludeIDs: exclude,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: warehouse: %v", domain.ErrUnavailable, err)
	}
	for _, row := range cold {
		groups[row.Key] += row.Count
	}

	rows := make([]domain.GroupCount, 0, len(groups))
	var total uint64
	for k, v := range groups {
		rows = append(rows, domain.GroupCount{Key: k, Count: v})
		total += v
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Count == rows[j].Count {
			return rows[i].Key < rows[j].Key
		}
		return rows[i].Count > rows[j].Count
	})
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
	}
	return &domain.CountResult{
		GroupBy:      q.GroupBy,
		From:         q.From,
		To:           q.To,
		Total:        total,
		Rows:         rows,
		PendingDirty: len(dirty),
	}, nil
}

// BufferStats returns Redis buffer depth without touching the warehouse.
func (s *Service) BufferStats(ctx context.Context) (buffer.Stats, error) {
	st, err := s.buf.Stats(ctx)
	if err != nil {
		return buffer.Stats{}, fmt.Errorf("%w: %v", domain.ErrUnavailable, err)
	}
	return st, nil
}

// Stats is a point-in-time health snapshot for the API.
type Stats struct {
	Buffer         buffer.Stats `json:"buffer"`
	WarehouseOK    bool         `json:"warehouse_ok"`
	WarehouseError string       `json:"warehouse_error,omitempty"`
}

func (s *Service) Stats(ctx context.Context) (Stats, error) {
	bufStats, err := s.buf.Stats(ctx)
	if err != nil {
		return Stats{}, fmt.Errorf("%w: %v", domain.ErrUnavailable, err)
	}
	out := Stats{Buffer: bufStats}
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.wh.Ping(checkCtx); err != nil {
		out.WarehouseError = err.Error()
	} else {
		out.WarehouseOK = true
	}
	return out, nil
}

func (s *Service) normalizeList(q *domain.ListQuery) error {
	if q.Limit == 0 {
		q.Limit = s.cfg.Analytics.DefaultListLimit
	}
	if q.Limit < 0 {
		return &domain.ValidationError{Field: "limit", Message: "must be >= 0"}
	}
	if max := s.cfg.Analytics.MaxLimit; q.Limit > max {
		q.Limit = max
	}
	if q.Offset < 0 {
		return &domain.ValidationError{Field: "offset", Message: "must be >= 0"}
	}
	if q.Limit+q.Offset > s.cfg.Analytics.MaxLimit*10 {
		return &domain.ValidationError{Field: "offset", Message: "limit + offset is too large; narrow the time range"}
	}
	return s.normalizeFilter(&q.Filter)
}

func (s *Service) normalizeCount(q *domain.CountQuery) error {
	if q.GroupBy == "" {
		q.GroupBy = domain.GroupBy(s.cfg.Analytics.DefaultGroupBy)
	}
	if !q.GroupBy.Valid() {
		return &domain.ValidationError{Field: "group_by", Message: "must be type, namespace or user_id"}
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	if max := s.cfg.Analytics.MaxLimit; q.Limit > max {
		q.Limit = max
	}
	return s.normalizeFilter(&q.Filter)
}

func (s *Service) normalizeFilter(f *domain.Filter) error {
	now := s.now().UTC()
	f.Namespace = strings.TrimSpace(f.Namespace)
	if f.Namespace == "" {
		f.Namespace = domain.DefaultNamespace
	}
	if !domain.ValidNamespace(f.Namespace) {
		return &domain.ValidationError{Field: "namespace", Message: "invalid namespace"}
	}
	f.Type = strings.TrimSpace(f.Type)
	if f.Type != "" && !domain.ValidType(f.Type) {
		return &domain.ValidationError{Field: "type", Message: "invalid event type"}
	}
	if len(f.UserID) > 256 {
		return &domain.ValidationError{Field: "user_id", Message: "must be at most 256 bytes"}
	}
	if f.To.IsZero() {
		// Events created during this request have timestamp <= now. A tiny
		// forward bias keeps the exclusive upper bound inclusive of "just now"
		// without making the range meaningfully open-ended.
		f.To = now.Add(time.Millisecond)
	}
	f.To = f.To.UTC()
	if f.From.IsZero() {
		f.From = f.To.Add(-s.cfg.Analytics.DefaultRange.Duration)
	}
	f.From = f.From.UTC()
	if !f.From.Before(f.To) {
		return &domain.ValidationError{Field: "from", Message: "must be before to"}
	}
	if f.To.Sub(f.From) > s.cfg.Analytics.MaxRange.Duration {
		return &domain.ValidationError{Field: "from", Message: "range exceeds analytics.max_range"}
	}
	return nil
}

func mergeEvents(hot, cold []*domain.Event) []*domain.Event {
	byID := make(map[string]*domain.Event, len(hot)+len(cold))
	for _, e := range hot {
		if e == nil {
			continue
		}
		if prev, ok := byID[e.ID]; !ok || e.Version > prev.Version {
			byID[e.ID] = e
		}
	}
	for _, e := range cold {
		if e == nil {
			continue
		}
		if prev, ok := byID[e.ID]; ok && prev.Version >= e.Version {
			continue
		}
		byID[e.ID] = e
	}
	out := make([]*domain.Event, 0, len(byID))
	for _, e := range byID {
		if !e.Deleted {
			out = append(out, e)
		}
	}
	return out
}

func sortEvents(events []*domain.Event) {
	sort.Slice(events, func(i, j int) bool {
		if events[i].Timestamp.Equal(events[j].Timestamp) {
			return events[i].ID > events[j].ID
		}
		return events[i].Timestamp.After(events[j].Timestamp)
	})
}

func groupKey(e *domain.Event, g domain.GroupBy) string {
	switch g {
	case domain.GroupByNamespace:
		return e.Namespace
	case domain.GroupByUserID:
		return e.UserID
	default:
		return e.Type
	}
}

func matches(f domain.Filter, e *domain.Event) bool {
	if f.Namespace != "" && e.Namespace != f.Namespace {
		return false
	}
	if f.Type != "" && e.Type != f.Type {
		return false
	}
	if f.UserID != "" && e.UserID != f.UserID {
		return false
	}
	if !f.From.IsZero() && e.Timestamp.Before(f.From) {
		return false
	}
	if !f.To.IsZero() && !e.Timestamp.Before(f.To) {
		return false
	}
	return true
}
