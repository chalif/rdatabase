// Package memory provides a non-durable Warehouse for tests and demos.
package memory

import (
	"context"
	"sort"
	"sync"

	"github.com/rdatabase/rdatabase/internal/domain"
)

type Warehouse struct {
	mu     sync.RWMutex
	events map[string]*domain.Event
}

func New() *Warehouse {
	return &Warehouse{events: make(map[string]*domain.Event)}
}

func (w *Warehouse) Insert(_ context.Context, events []*domain.Event) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range events {
		if e == nil {
			continue
		}
		cp := *e
		if cur, ok := w.events[e.ID]; !ok || cp.Version >= cur.Version {
			w.events[e.ID] = &cp
		}
	}
	return nil
}

func (w *Warehouse) Get(_ context.Context, id string) (*domain.Event, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	e, ok := w.events[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	cp := *e
	cp.Properties = clone(e.Properties)
	return &cp, nil
}

func (w *Warehouse) List(_ context.Context, q domain.ListQuery) ([]*domain.Event, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	excluded := make(map[string]struct{}, len(q.ExcludeIDs))
	for _, id := range q.ExcludeIDs {
		excluded[id] = struct{}{}
	}
	var all []*domain.Event
	for _, e := range w.events {
		if e.Deleted || !match(q.Filter, e) {
			continue
		}
		if _, skip := excluded[e.ID]; skip {
			continue
		}
		cp := *e
		cp.Properties = clone(e.Properties)
		all = append(all, &cp)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Timestamp.Equal(all[j].Timestamp) {
			return all[i].ID > all[j].ID
		}
		return all[i].Timestamp.After(all[j].Timestamp)
	})
	if q.Offset >= len(all) {
		return nil, nil
	}
	all = all[q.Offset:]
	if q.Limit > 0 && len(all) > q.Limit {
		all = all[:q.Limit]
	}
	return all, nil
}

func (w *Warehouse) Count(_ context.Context, q domain.CountQuery) ([]domain.GroupCount, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	excluded := make(map[string]struct{}, len(q.ExcludeIDs))
	for _, id := range q.ExcludeIDs {
		excluded[id] = struct{}{}
	}
	groups := map[string]uint64{}
	for _, e := range w.events {
		if e.Deleted || !match(q.Filter, e) {
			continue
		}
		if _, skip := excluded[e.ID]; skip {
			continue
		}
		var key string
		switch q.GroupBy {
		case domain.GroupByType:
			key = e.Type
		case domain.GroupByNamespace:
			key = e.Namespace
		case domain.GroupByUserID:
			key = e.UserID
		default:
			key = e.Type
		}
		groups[key]++
	}
	out := make([]domain.GroupCount, 0, len(groups))
	for k, v := range groups {
		out = append(out, domain.GroupCount{Key: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count == out[j].Count {
			return out[i].Key < out[j].Key
		}
		return out[i].Count > out[j].Count
	})
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (w *Warehouse) Ping(context.Context) error         { return nil }
func (w *Warehouse) EnsureSchema(context.Context) error { return nil }
func (w *Warehouse) Close() error                       { return nil }

// ReplaceAll is a test helper that overwrites warehouse contents.
func (w *Warehouse) ReplaceAll(events []*domain.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = make(map[string]*domain.Event, len(events))
	for _, e := range events {
		cp := *e
		cp.Properties = clone(e.Properties)
		w.events[e.ID] = &cp
	}
}

func match(f domain.Filter, e *domain.Event) bool {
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

func clone(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
