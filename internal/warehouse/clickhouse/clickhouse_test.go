package clickhouse

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/domain"
)

func TestSchemaInsertAndReads(t *testing.T) {
	var (
		lastQuery string
		lastBody  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		lastBody = string(body)
		switch {
		case r.URL.Path == "/ping":
			_, _ = w.Write([]byte("Ok.\n"))
			return
		case strings.Contains(lastBody, "CREATE DATABASE"):
			w.WriteHeader(http.StatusOK)
			return
		case strings.Contains(lastBody, "CREATE TABLE"):
			lastQuery = lastBody
			w.WriteHeader(http.StatusOK)
			return
		case strings.Contains(r.URL.Query().Get("query"), "INSERT INTO"):
			lastQuery = r.URL.Query().Get("query")
			w.WriteHeader(http.StatusOK)
			return
		}
		sql := lastBody
		lastQuery = sql
		w.Header().Set("Content-Type", "application/x-ndjson")
		switch {
		case strings.Contains(sql, "count()"):
			_, _ = w.Write([]byte(`{"key":"signup","count":"7"}` + "\n"))
		case strings.Contains(sql, "WHERE id ="):
			_, _ = w.Write([]byte(`{"id":"e1","namespace":"default","type":"signup","user_id":"u1","timestamp":"2026-11-29 12:00:00.000","received_at":"2026-11-29 12:00:01.000","updated_at":"2026-11-29 12:00:02.000","version":"2","is_deleted":0,"properties":"{\"plan\":\"pro\"}"}` + "\n"))
		default:
			_, _ = w.Write([]byte(`{"id":"e1","namespace":"default","type":"signup","user_id":"u1","timestamp":"2026-11-29 12:00:00.000","received_at":"2026-11-29 12:00:01.000","updated_at":"2026-11-29 12:00:02.000","version":"2","is_deleted":0,"properties":"{\"plan\":\"pro\"}"}` + "\n"))
		}
	}))
	defer srv.Close()

	cfg := config.Default().ClickHouse
	cfg.URL = srv.URL
	cfg.Database = "rdb"
	cfg.Table = "events"
	cfg.TTLDays = 30
	wh, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := wh.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if err := wh.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastQuery, "ReplacingMergeTree(version)") || !strings.Contains(lastQuery, "INTERVAL 30 DAY") {
		t.Fatalf("unexpected schema: %s", lastQuery)
	}

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	e := &domain.Event{
		ID: "e1", Namespace: "default", Type: "signup", UserID: "u1",
		Timestamp: now, Properties: map[string]any{"plan": "pro"},
		Version: 2, ReceivedAt: now.Add(time.Second), UpdatedAt: now.Add(2 * time.Second),
	}
	if err := wh.Insert(ctx, []*domain.Event{e}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastQuery, "FORMAT JSONEachRow") {
		t.Fatalf("unexpected insert query: %s", lastQuery)
	}
	var row insertRow
	if err := json.Unmarshal([]byte(strings.TrimSpace(lastBody)), &row); err != nil {
		t.Fatalf("insert body is not JSONEachRow: %v (%s)", err, lastBody)
	}
	if row.ID != "e1" || row.Version != 2 || row.Properties != `{"plan":"pro"}` {
		t.Fatalf("unexpected row: %+v", row)
	}

	got, err := wh.Get(ctx, "e1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "e1" || got.Version != 2 || got.Properties["plan"] != "pro" {
		t.Fatalf("unexpected get: %+v", got)
	}

	list, err := wh.List(ctx, domain.ListQuery{Filter: domain.Filter{Namespace: "default", Type: "signup"}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "e1" {
		t.Fatalf("unexpected list: %+v", list)
	}
	if !strings.Contains(lastQuery, "AND type = {type:String}") {
		t.Fatalf("filter missing from query: %s", lastQuery)
	}

	count, err := wh.Count(ctx, domain.CountQuery{Filter: domain.Filter{Namespace: "default"}, GroupBy: domain.GroupByType, Limit: 10, ExcludeIDs: []string{"dirty-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(count) != 1 || count[0].Key != "signup" || count[0].Count != 7 {
		t.Fatalf("unexpected count: %+v", count)
	}
	if !strings.Contains(lastQuery, "id NOT IN ('dirty-1')") {
		t.Fatalf("exclusion missing from query: %s", lastQuery)
	}
}

func TestHTTPErrorIsExposed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Code: 62. Syntax error", http.StatusBadRequest)
	}))
	defer srv.Close()
	cfg := config.Default().ClickHouse
	cfg.URL = srv.URL
	wh, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := wh.Ping(context.Background()); err == nil {
		t.Fatal("expected ping error")
	}
}

func TestGetEscapesParams(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		_, _ = w.Write(nil)
	}))
	defer srv.Close()
	cfg := config.Default().ClickHouse
	cfg.URL = srv.URL
	wh, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wh.Get(context.Background(), "e'1"); err == nil {
		// No rows is expected; just check that no SQL error occurred.
	}
	if got.Get("param_event_id") != "e'1" {
		t.Fatalf("unexpected params: %v", got)
	}
}
