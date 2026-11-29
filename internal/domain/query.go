package domain

import "time"

// Filter selects events for list and aggregate queries.
type Filter struct {
	Namespace string
	Type      string
	UserID    string
	From      time.Time
	To        time.Time
}

// ListQuery is a Filter plus pagination.
type ListQuery struct {
	Filter
	Limit  int
	Offset int
	// ExcludeIDs removes buffered records from the warehouse result. It is
	// populated by the service so a dirty update that changes a filter field
	// (for example namespace or type) cannot leak the previous warehouse row.
	ExcludeIDs []string
}

// GroupBy is an allow-listed aggregation dimension. Arbitrary SQL is never
// accepted from clients.
type GroupBy string

const (
	GroupByType      GroupBy = "type"
	GroupByNamespace GroupBy = "namespace"
	GroupByUserID    GroupBy = "user_id"
)

// Valid reports whether g is one of the supported dimensions.
func (g GroupBy) Valid() bool {
	switch g {
	case GroupByType, GroupByNamespace, GroupByUserID:
		return true
	}
	return false
}

// CountQuery selects grouped event counts.
type CountQuery struct {
	Filter
	GroupBy GroupBy
	Limit   int
	// ExcludeIDs removes buffered records that the service overlays onto the
	// warehouse result, keeping aggregate counts exact.
	ExcludeIDs []string
}

// GroupCount is one row of an aggregation result.
type GroupCount struct {
	Key   string `json:"key"`
	Count uint64 `json:"count"`
}

// ListResult is returned by the service and API.
type ListResult struct {
	Events []*Event `json:"events"`
	Limit  int      `json:"limit"`
	Offset int      `json:"offset"`
}

// CountResult is returned by the service and API.
type CountResult struct {
	GroupBy GroupBy      `json:"group_by"`
	From    time.Time    `json:"from"`
	To      time.Time    `json:"to"`
	Total   uint64       `json:"total"`
	Rows    []GroupCount `json:"rows"`
	// PendingDirty is the number of buffered records overlaid on the
	// warehouse result to make it consistent with recent writes.
	PendingDirty int `json:"pending_dirty,omitempty"`
}
