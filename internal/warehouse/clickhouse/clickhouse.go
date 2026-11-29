// Package clickhouse implements the durable warehouse over the ClickHouse HTTP
// interface. It intentionally depends only on net/http: the insert format is
// JSONEachRow and every query uses server-side parameter binding.
package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/domain"
)

const (
	maxResponseBytes = 128 << 20
	maxErrorBytes    = 64 << 10
)

// Warehouse is a ClickHouse-backed warehouse.
type Warehouse struct {
	baseURL  *url.URL
	database string
	table    string
	username string
	password string
	useFinal bool
	ttlDays  int
	client   *http.Client
}

// New validates configuration and prepares an HTTP client. It does not connect;
// call EnsureSchema and Ping during startup.
func New(cfg config.ClickHouseConfig) (*Warehouse, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("clickhouse: url scheme must be http or https")
	}
	if u.Host == "" {
		return nil, fmt.Errorf("clickhouse: url has no host")
	}
	if !validIdent(cfg.Database) || !validIdent(cfg.Table) {
		return nil, fmt.Errorf("clickhouse: invalid database or table identifier")
	}
	timeout := cfg.Timeout.Duration
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 16
	transport.IdleConnTimeout = 90 * time.Second
	return &Warehouse{
		baseURL:  u,
		database: cfg.Database,
		table:    cfg.Table,
		username: cfg.Username,
		password: cfg.Password,
		useFinal: cfg.UseFinal,
		ttlDays:  cfg.TTLDays,
		client: &http.Client{
			Timeout:   timeout,
			Transport: transport,
		},
	}, nil
}

func validIdent(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

func (w *Warehouse) qualified() string {
	return quoteIdent(w.database) + "." + quoteIdent(w.table)
}

func quoteIdent(s string) string {
	return "`" + strings.ReplaceAll(s, "`", "``") + "`"
}

func (w *Warehouse) Close() error {
	w.client.CloseIdleConnections()
	return nil
}

// EnsureSchema creates the database and the ReplacingMergeTree table.
func (w *Warehouse) EnsureSchema(ctx context.Context) error {
	createDB := "CREATE DATABASE IF NOT EXISTS " + quoteIdent(w.database)
	if _, err := w.send(ctx, http.MethodPost, createDB, nil, nil); err != nil {
		return fmt.Errorf("clickhouse: create database: %w", err)
	}
	ttl := ""
	if w.ttlDays > 0 {
		ttl = fmt.Sprintf("\nTTL toDateTime(timestamp) + INTERVAL %d DAY DELETE", w.ttlDays)
	}
	createTable := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
    id String,
    namespace LowCardinality(String),
    type LowCardinality(String),
    user_id String,
    timestamp DateTime64(3, 'UTC'),
    received_at DateTime64(3, 'UTC'),
    updated_at DateTime64(3, 'UTC'),
    version UInt64,
    is_deleted UInt8,
    properties String
) ENGINE = ReplacingMergeTree(version)
PARTITION BY toYYYYMM(received_at)
ORDER BY id%s`, w.qualified(), ttl)
	if _, err := w.send(ctx, http.MethodPost, createTable, nil, nil); err != nil {
		return fmt.Errorf("clickhouse: create table: %w", err)
	}
	return nil
}

func (w *Warehouse) Ping(ctx context.Context) error {
	_, err := w.send(ctx, http.MethodGet, "/ping", nil, nil)
	if err != nil {
		return fmt.Errorf("clickhouse: ping: %w", err)
	}
	return nil
}

type insertRow struct {
	ID         string `json:"id"`
	Namespace  string `json:"namespace"`
	Type       string `json:"type"`
	UserID     string `json:"user_id"`
	Timestamp  string `json:"timestamp"`
	ReceivedAt string `json:"received_at"`
	UpdatedAt  string `json:"updated_at"`
	Version    uint64 `json:"version"`
	IsDeleted  uint8  `json:"is_deleted"`
	Properties string `json:"properties"`
}

const insertColumns = "id, namespace, type, user_id, timestamp, received_at, updated_at, version, is_deleted, properties"

func (w *Warehouse) Insert(ctx context.Context, events []*domain.Event) error {
	if len(events) == 0 {
		return nil
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	for _, e := range events {
		if e == nil {
			continue
		}
		props, err := json.Marshal(e.Properties)
		if err != nil {
			return fmt.Errorf("clickhouse: marshal properties for %s: %w", e.ID, err)
		}
		del := uint8(0)
		if e.Deleted {
			del = 1
		}
		row := insertRow{
			ID:         e.ID,
			Namespace:  e.Namespace,
			Type:       e.Type,
			UserID:     e.UserID,
			Timestamp:  e.Timestamp.UTC().Format(time.RFC3339Nano),
			ReceivedAt: e.ReceivedAt.UTC().Format(time.RFC3339Nano),
			UpdatedAt:  e.UpdatedAt.UTC().Format(time.RFC3339Nano),
			Version:    e.Version,
			IsDeleted:  del,
			Properties: string(props),
		}
		if err := enc.Encode(row); err != nil {
			return fmt.Errorf("clickhouse: encode event %s: %w", e.ID, err)
		}
	}
	q := "INSERT INTO " + w.qualified() + " (" + insertColumns + ") FORMAT JSONEachRow"
	params := url.Values{"date_time_input_format": {"best_effort"}}
	if _, err := w.send(ctx, http.MethodPost, q, body.Bytes(), params); err != nil {
		return fmt.Errorf("clickhouse: insert %d events: %w", len(events), err)
	}
	return nil
}

type chEvent struct {
	ID         string   `json:"id"`
	Namespace  string   `json:"namespace"`
	Type       string   `json:"type"`
	UserID     string   `json:"user_id"`
	Timestamp  string   `json:"timestamp"`
	ReceivedAt string   `json:"received_at"`
	UpdatedAt  string   `json:"updated_at"`
	Version    chUint64 `json:"version"`
	IsDeleted  chUint8  `json:"is_deleted"`
	Properties string   `json:"properties"`
}

type chUint64 uint64

func (u *chUint64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*u = 0
		return nil
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return err
	}
	*u = chUint64(v)
	return nil
}

type chUint8 uint8

func (u *chUint8) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*u = 0
		return nil
	}
	v, err := strconv.ParseUint(s, 10, 8)
	if err != nil {
		return err
	}
	*u = chUint8(v)
	return nil
}

func (w *Warehouse) Get(ctx context.Context, id string) (*domain.Event, error) {
	q := fmt.Sprintf(`SELECT %s FROM %s%s WHERE id = {event_id:String} LIMIT 1`,
		insertColumns, w.qualified(), w.final())
	params := url.Values{"param_event_id": {id}}
	body, err := w.send(ctx, http.MethodPost, q+" FORMAT JSONEachRow", nil, params)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: get: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	var row chEvent
	if err := dec.Decode(&row); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("clickhouse: decode event: %w", err)
	}
	return row.toDomain()
}

func (w *Warehouse) List(ctx context.Context, q domain.ListQuery) ([]*domain.Event, error) {
	if q.Limit <= 0 {
		return nil, nil
	}
	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(insertColumns)
	b.WriteString(" FROM ")
	b.WriteString(w.qualified())
	b.WriteString(w.final())
	b.WriteString(" WHERE is_deleted = 0 AND namespace = {namespace:String}")
	params := url.Values{"param_namespace": {q.Namespace}}
	appendFilters(&b, params, q.Filter)
	appendExclusions(&b, q.ExcludeIDs)
	b.WriteString(" ORDER BY timestamp DESC, id DESC LIMIT ")
	b.WriteString(strconv.Itoa(q.Limit))
	if q.Offset > 0 {
		b.WriteString(" OFFSET ")
		b.WriteString(strconv.Itoa(q.Offset))
	}
	body, err := w.send(ctx, http.MethodPost, b.String()+" FORMAT JSONEachRow", nil, params)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: list: %w", err)
	}
	return decodeEvents(body)
}

func (w *Warehouse) Count(ctx context.Context, q domain.CountQuery) ([]domain.GroupCount, error) {
	var groupExpr string
	switch q.GroupBy {
	case domain.GroupByType:
		groupExpr = "toString(type)"
	case domain.GroupByNamespace:
		groupExpr = "toString(namespace)"
	case domain.GroupByUserID:
		groupExpr = "toString(user_id)"
	default:
		return nil, fmt.Errorf("clickhouse: unsupported group_by %q", q.GroupBy)
	}
	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(groupExpr)
	b.WriteString(" AS key, count() AS count FROM ")
	b.WriteString(w.qualified())
	b.WriteString(w.final())
	b.WriteString(" WHERE is_deleted = 0 AND namespace = {namespace:String}")
	params := url.Values{"param_namespace": {q.Namespace}}
	appendFilters(&b, params, q.Filter)
	appendExclusions(&b, q.ExcludeIDs)
	b.WriteString(" GROUP BY key ORDER BY count DESC, key ASC LIMIT ")
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	b.WriteString(strconv.Itoa(limit))

	body, err := w.send(ctx, http.MethodPost, b.String()+" FORMAT JSONEachRow", nil, params)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: count: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	out := make([]domain.GroupCount, 0, limit)
	for {
		var row struct {
			Key   string   `json:"key"`
			Count chUint64 `json:"count"`
		}
		if err := dec.Decode(&row); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("clickhouse: decode count: %w", err)
		}
		out = append(out, domain.GroupCount{Key: row.Key, Count: uint64(row.Count)})
	}
	return out, nil
}

func appendFilters(b *strings.Builder, params url.Values, f domain.Filter) {
	if f.Type != "" {
		b.WriteString(" AND type = {type:String}")
		params.Set("param_type", f.Type)
	}
	if f.UserID != "" {
		b.WriteString(" AND user_id = {user_id:String}")
		params.Set("param_user_id", f.UserID)
	}
	if !f.From.IsZero() {
		b.WriteString(" AND timestamp >= parseDateTime64BestEffort({from:String}, 3, 'UTC')")
		params.Set("param_from", f.From.UTC().Format(time.RFC3339Nano))
	}
	if !f.To.IsZero() {
		b.WriteString(" AND timestamp < parseDateTime64BestEffort({to:String}, 3, 'UTC')")
		params.Set("param_to", f.To.UTC().Format(time.RFC3339Nano))
	}
}

func appendExclusions(b *strings.Builder, ids []string) {
	if len(ids) == 0 {
		return
	}
	b.WriteString(" AND id NOT IN (")
	for i, id := range ids {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(quoteString(id))
	}
	b.WriteString(")")
}

func quoteString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return "'" + s + "'"
}

func (w *Warehouse) final() string {
	if w.useFinal {
		return " FINAL"
	}
	return ""
}

func decodeEvents(body []byte) ([]*domain.Event, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	var out []*domain.Event
	for {
		var row chEvent
		if err := dec.Decode(&row); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("clickhouse: decode row: %w", err)
		}
		e, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (r chEvent) toDomain() (*domain.Event, error) {
	ts, err := parseCHTime(r.Timestamp)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: parse timestamp %q: %w", r.Timestamp, err)
	}
	received, err := parseCHTime(r.ReceivedAt)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: parse received_at %q: %w", r.ReceivedAt, err)
	}
	updated, err := parseCHTime(r.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: parse updated_at %q: %w", r.UpdatedAt, err)
	}
	props := map[string]any{}
	if r.Properties != "" {
		if err := json.Unmarshal([]byte(r.Properties), &props); err != nil {
			return nil, fmt.Errorf("clickhouse: decode properties for %s: %w", r.ID, err)
		}
	}
	return &domain.Event{
		ID:         r.ID,
		Namespace:  r.Namespace,
		Type:       r.Type,
		UserID:     r.UserID,
		Timestamp:  ts,
		Properties: props,
		Version:    uint64(r.Version),
		Deleted:    uint8(r.IsDeleted) == 1,
		ReceivedAt: received,
		UpdatedAt:  updated,
	}, nil
}

func parseCHTime(s string) (time.Time, error) {
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05.999999999",
	}
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported time format")
}

// send executes one HTTP request. query may be a path (for /ping) or SQL.
func (w *Warehouse) send(ctx context.Context, method, query string, body []byte, extra url.Values) ([]byte, error) {
	u := *w.baseURL
	if strings.HasPrefix(query, "/") && !strings.ContainsAny(query, " \n\t") {
		u.Path = strings.TrimRight(u.Path, "/") + query
	} else {
		u.Path = strings.TrimRight(u.Path, "/") + "/"
		q := u.Query()
		// Insert data must stay in the body, so the statement goes into the
		// query parameter. SELECT/CREATE statements travel in the body, which
		// avoids URL length limits for large NOT IN lists.
		if body != nil {
			q.Set("query", query)
		}
		for k, vals := range extra {
			for _, v := range vals {
				q.Add(k, v)
			}
		}
		u.RawQuery = q.Encode()
	}
	if body == nil && !strings.HasPrefix(query, "/") {
		body = []byte(query)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return nil, err
	}
	if w.username != "" {
		req.SetBasicAuth(w.username, w.password)
	}
	req.Header.Set("User-Agent", "rdatabase/1")
	if body != nil {
		if strings.HasPrefix(query, "/") || method == http.MethodPost && strings.Contains(query, "INSERT INTO") {
			req.Header.Set("Content-Type", "application/octet-stream")
		} else {
			req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		}
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
		return nil, &Error{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	// /ping returns "Ok.\n"; reads are bounded to protect this process.
	if method == http.MethodGet && query == "/ping" {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	return b, nil
}

// Error is a non-2xx ClickHouse response.
type Error struct {
	StatusCode int
	Body       string
}

func (e *Error) Error() string {
	return fmt.Sprintf("clickhouse http %d: %s", e.StatusCode, e.Body)
}

// Scan is a helper used by tests and tooling to run a raw SQL query.
func (w *Warehouse) Scan(ctx context.Context, sql string, params url.Values) ([]byte, error) {
	return w.send(ctx, http.MethodPost, sql, nil, params)
}
