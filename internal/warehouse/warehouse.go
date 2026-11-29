// Package warehouse defines the durable analytics storage contract and its
// implementations. ClickHouse is the production implementation; the in-memory
// one exists for tests and local demos.
package warehouse

import (
	"context"

	"github.com/rdatabase/rdatabase/internal/domain"
)

// Warehouse is the durable, queryable side of the system. Implementations must
// be safe for concurrent use.
type Warehouse interface {
	// Insert writes a batch. Replaying a batch with the same versions must be
	// harmless (upsert semantics).
	Insert(ctx context.Context, events []*domain.Event) error
	// Get returns an event, including a soft-deleted tombstone. If no row
	// exists, it returns domain.ErrNotFound.
	Get(ctx context.Context, id string) (*domain.Event, error)
	// List returns active events matching q, newest first.
	List(ctx context.Context, q domain.ListQuery) ([]*domain.Event, error)
	// Count returns grouped active event counts.
	Count(ctx context.Context, q domain.CountQuery) ([]domain.GroupCount, error)
	// Ping verifies connectivity.
	Ping(ctx context.Context) error
	// EnsureSchema creates tables if configured to do so.
	EnsureSchema(ctx context.Context) error
	Close() error
}
