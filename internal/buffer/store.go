// Package buffer implements the Redis write buffer. Events are written to Redis
// synchronously (so writes are immediately readable) and marked dirty; the
// flusher drains the dirty queue into the warehouse and only then clears the
// marker. A crash between the warehouse insert and the marker update merely
// causes an idempotent replay, because ClickHouse deduplicates by version.
package buffer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/domain"
)

// Store is a Redis-backed hot buffer.
type Store struct {
	client  *redis.Client
	prefix  string
	maxScan int
}

// New connects to Redis according to cfg. The caller owns readiness checks.
func New(cfg config.RedisConfig, maxScan int) *Store {
	client := redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Username:     cfg.Username,
		Password:     cfg.Password,
		DB:           cfg.DB,
		DialTimeout:  cfg.DialTimeout.Duration,
		ReadTimeout:  cfg.ReadTimeout.Duration,
		WriteTimeout: cfg.WriteTimeout.Duration,
		PoolSize:     cfg.PoolSize,
		MinIdleConns: cfg.MinIdleConns,
	})
	return NewWithClient(client, cfg.Prefix, maxScan)
}

// NewWithClient is used by tests and by callers that manage the Redis client.
func NewWithClient(client *redis.Client, prefix string, maxScan int) *Store {
	prefix = strings.Trim(strings.TrimSpace(prefix), ":")
	if prefix == "" {
		prefix = "rdb"
	}
	if maxScan <= 0 {
		maxScan = 10_000
	}
	return &Store{client: client, prefix: prefix, maxScan: maxScan}
}

// Client exposes the underlying client for health checks.
func (s *Store) Client() *redis.Client { return s.client }

func (s *Store) Close() error { return s.client.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.client.Ping(ctx).Err() }

func (s *Store) eventKey(id string) string { return s.prefix + ":event:" + id }
func (s *Store) idsKey() string            { return s.prefix + ":ids" }
func (s *Store) dirtyKey() string          { return s.prefix + ":dirty" }
func (s *Store) lockKey() string           { return s.prefix + ":flush:lock" }

// CreateBatch atomically creates all events. It returns domain.ErrConflict if
// any id already exists; in that case nothing is written.
func (s *Store) CreateBatch(ctx context.Context, events []*domain.Event) error {
	if len(events) == 0 {
		return nil
	}
	keys := make([]string, len(events))
	args := make([]any, 0, 1+len(events)*4)
	args = append(args, s.prefix)
	for i, e := range events {
		if e == nil {
			return errors.New("buffer: nil event")
		}
		keys[i] = s.eventKey(e.ID)
		data, err := json.Marshal(e)
		if err != nil {
			return fmt.Errorf("buffer: marshal event %s: %w", e.ID, err)
		}
		args = append(args,
			e.ID,
			strconv.FormatInt(e.Timestamp.UnixMilli(), 10),
			string(data),
			strconv.FormatInt(e.UpdatedAt.UnixMilli(), 10),
		)
	}
	idx, err := createScript.Run(ctx, s.client, keys, args...).Int64()
	if err != nil {
		return fmt.Errorf("buffer: create: %w", err)
	}
	if idx > 0 {
		return fmt.Errorf("%w: %s", domain.ErrConflict, events[idx-1].ID)
	}
	return nil
}

// Upsert writes an event if its current version equals expected, or if the
// event is not present in Redis at all. The returned bool is false on a version
// conflict (another writer got there first).
func (s *Store) Upsert(ctx context.Context, event *domain.Event, expectedVersion uint64) (bool, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return false, fmt.Errorf("buffer: marshal event %s: %w", event.ID, err)
	}
	state := "active"
	if event.Deleted {
		state = "deleted"
	}
	ok, err := upsertScript.Run(ctx, s.client,
		[]string{s.eventKey(event.ID), s.idsKey(), s.dirtyKey()},
		strconv.FormatUint(expectedVersion, 10),
		strconv.FormatUint(event.Version, 10),
		string(data),
		strconv.FormatInt(event.Timestamp.UnixMilli(), 10),
		state,
		strconv.FormatInt(event.UpdatedAt.UnixMilli(), 10),
		event.ID,
	).Int64()
	if err != nil {
		return false, fmt.Errorf("buffer: upsert: %w", err)
	}
	return ok == 1, nil
}

// Get returns the buffered event. Deleted tombstones are returned with
// Deleted=true; callers decide whether that means "not found".
func (s *Store) Get(ctx context.Context, id string) (*domain.Event, error) {
	fields, err := s.client.HGetAll(ctx, s.eventKey(id)).Result()
	if err != nil {
		return nil, fmt.Errorf("buffer: get %s: %w", id, err)
	}
	if len(fields) == 0 {
		return nil, domain.ErrNotFound
	}
	return parseHash(id, fields)
}

// Recent returns up to limit active events matching f, newest first. It scans
// at most maxScan ids; the service merges the result with the warehouse, so a
// partial result is acceptable when a filter is very selective.
func (s *Store) Recent(ctx context.Context, f domain.Filter, limit int) ([]*domain.Event, error) {
	if limit <= 0 {
		return nil, nil
	}
	if limit > s.maxScan {
		limit = s.maxScan
	}
	scan := limit * 3
	if scan < 200 {
		scan = 200
	}
	if scan > s.maxScan {
		scan = s.maxScan
	}

	min := "-inf"
	if !f.From.IsZero() {
		min = strconv.FormatInt(f.From.UnixMilli(), 10)
	}
	max := "+inf"
	if !f.To.IsZero() {
		ms := f.To.UnixMilli() - 1
		if ms < 0 {
			return nil, nil
		}
		max = strconv.FormatInt(ms, 10)
		if !f.From.IsZero() && f.To.UnixMilli() <= f.From.UnixMilli() {
			return nil, nil
		}
	}

	ids, err := s.client.ZRevRangeByScore(ctx, s.idsKey(), &redis.ZRangeBy{
		Min: min, Max: max, Offset: 0, Count: int64(scan),
	}).Result()
	if err != nil {
		return nil, fmt.Errorf("buffer: list: %w", err)
	}
	out := make([]*domain.Event, 0, limit)
	for start := 0; start < len(ids) && len(out) < limit; start += 200 {
		end := start + 200
		if end > len(ids) {
			end = len(ids)
		}
		events, err := s.fetchMany(ctx, ids[start:end])
		if err != nil {
			return nil, err
		}
		for _, e := range events {
			if e == nil || e.Deleted {
				continue
			}
			if !matches(f, e) {
				continue
			}
			out = append(out, e)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

// DirtyBatch returns up to limit dirty events, oldest update first. The entries
// stay in the dirty queue until MarkFlushed succeeds.
func (s *Store) DirtyBatch(ctx context.Context, limit int) ([]*domain.Event, error) {
	if limit <= 0 {
		return nil, nil
	}
	ids, err := s.client.ZRangeByScore(ctx, s.dirtyKey(), &redis.ZRangeBy{
		Min: "-inf", Max: "+inf", Offset: 0, Count: int64(limit),
	}).Result()
	if err != nil {
		return nil, fmt.Errorf("buffer: dirty list: %w", err)
	}
	out := make([]*domain.Event, 0, len(ids))
	for start := 0; start < len(ids); start += 200 {
		end := start + 200
		if end > len(ids) {
			end = len(ids)
		}
		events, err := s.fetchMany(ctx, ids[start:end])
		if err != nil {
			return nil, err
		}
		for i, e := range events {
			if e == nil {
				// The hash disappeared between ZRANGE and HGETALL. Drop the
				// stale index entry; MarkFlushed/cleanup would have removed it.
				_ = s.client.ZRem(ctx, s.dirtyKey(), ids[start+i]).Err()
				continue
			}
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *Store) fetchMany(ctx context.Context, ids []string) ([]*domain.Event, error) {
	pipe := s.client.Pipeline()
	cmds := make([]*redis.MapStringStringCmd, len(ids))
	for i, id := range ids {
		cmds[i] = pipe.HGetAll(ctx, s.eventKey(id))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("buffer: fetch batch: %w", err)
	}
	out := make([]*domain.Event, len(ids))
	for i, cmd := range cmds {
		fields, err := cmd.Result()
		if err != nil {
			return nil, fmt.Errorf("buffer: fetch %s: %w", ids[i], err)
		}
		if len(fields) == 0 {
			continue
		}
		e, err := parseHash(ids[i], fields)
		if err != nil {
			return nil, err
		}
		out[i] = e
	}
	return out, nil
}

// MarkFlushed clears the dirty marker for events whose version is unchanged.
// A concurrent update leaves its dirty marker in place for the next pass.
func (s *Store) MarkFlushed(ctx context.Context, events []*domain.Event) error {
	if len(events) == 0 {
		return nil
	}
	pipe := s.client.Pipeline()
	for _, e := range events {
		pipe.Eval(ctx, markFlushedLua,
			[]string{s.eventKey(e.ID), s.idsKey(), s.dirtyKey()},
			strconv.FormatUint(e.Version, 10), e.ID,
		)
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("buffer: mark flushed: %w", err)
	}
	return nil
}

// Cleanup removes clean, cold events from Redis. Dirty events are never
// removed, regardless of age, so a warehouse outage cannot lose data.
func (s *Store) Cleanup(ctx context.Context, retention time.Duration, batch int) (int, error) {
	if retention <= 0 || batch <= 0 {
		return 0, nil
	}
	cutoff := time.Now().Add(-retention).UnixMilli()
	ids, err := s.client.ZRangeByScore(ctx, s.idsKey(), &redis.ZRangeBy{
		Min: "-inf", Max: strconv.FormatInt(cutoff, 10), Offset: 0, Count: int64(batch),
	}).Result()
	if err != nil {
		return 0, fmt.Errorf("buffer: cleanup scan: %w", err)
	}
	removed := 0
	for _, id := range ids {
		fields, err := s.client.HMGet(ctx, s.eventKey(id), "version", "dirty").Result()
		if err != nil {
			return removed, fmt.Errorf("buffer: cleanup read %s: %w", id, err)
		}
		if len(fields) != 2 || fields[0] == nil {
			// Stale index entry; let the script remove it atomically.
			fields = []any{"", nil}
		}
		version, _ := fields[0].(string)
		ok, err := cleanupScript.Run(ctx, s.client,
			[]string{s.eventKey(id), s.idsKey()}, version, id,
		).Int64()
		if err != nil {
			return removed, fmt.Errorf("buffer: cleanup %s: %w", id, err)
		}
		if ok == 1 {
			removed++
		}
	}
	return removed, nil
}

// TryLock acquires the cross-instance flush lock. The lock is best-effort: a
// stale lock only delays a flush until its TTL expires.
func (s *Store) TryLock(ctx context.Context, ttl time.Duration) (token string, ok bool, err error) {
	if ttl <= 0 {
		return "", true, nil
	}
	token = domain.NewID()
	ok, err = s.client.SetNX(ctx, s.lockKey(), token, ttl).Result()
	if err != nil {
		return "", false, fmt.Errorf("buffer: acquire flush lock: %w", err)
	}
	return token, ok, nil
}

// Unlock releases the flush lock only if token still owns it.
func (s *Store) Unlock(ctx context.Context, token string) {
	if token == "" {
		return
	}
	_ = releaseLockScript.Run(ctx, s.client, []string{s.lockKey()}, token).Err()
}

// Stats describes buffer depth.
type Stats struct {
	Pending int64      `json:"pending"`
	Hot     int64      `json:"hot"`
	Oldest  *time.Time `json:"oldest_dirty,omitempty"`
}

// Stats returns buffer depth counters.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	pipe := s.client.Pipeline()
	pending := pipe.ZCard(ctx, s.dirtyKey())
	hot := pipe.ZCard(ctx, s.idsKey())
	oldest := pipe.ZRangeWithScores(ctx, s.dirtyKey(), 0, 0)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return Stats{}, fmt.Errorf("buffer: stats: %w", err)
	}
	st := Stats{Pending: pending.Val(), Hot: hot.Val()}
	if rows := oldest.Val(); len(rows) > 0 {
		t := time.UnixMilli(int64(rows[0].Score)).UTC()
		st.Oldest = &t
	}
	return st, nil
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

func parseHash(id string, fields map[string]string) (*domain.Event, error) {
	raw, ok := fields["data"]
	if !ok || raw == "" {
		return nil, fmt.Errorf("buffer: event %s has no data field", id)
	}
	var e domain.Event
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return nil, fmt.Errorf("buffer: decode event %s: %w", id, err)
	}
	if e.ID == "" {
		e.ID = id
	}
	if v, err := strconv.ParseUint(fields["version"], 10, 64); err == nil {
		e.Version = v
	}
	e.Deleted = fields["state"] == "deleted"
	return &e, nil
}
