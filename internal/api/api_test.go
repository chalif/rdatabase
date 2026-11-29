package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/rdatabase/rdatabase/internal/api"
	"github.com/rdatabase/rdatabase/internal/buffer"
	"github.com/rdatabase/rdatabase/internal/config"
	"github.com/rdatabase/rdatabase/internal/domain"
	"github.com/rdatabase/rdatabase/internal/flusher"
	"github.com/rdatabase/rdatabase/internal/service"
	"github.com/rdatabase/rdatabase/internal/warehouse/memory"
)

type apiFixture struct {
	srv *httptest.Server
	svc *service.Service
	fl  *flusher.Flusher
}

func newAPIFixture(t *testing.T) *apiFixture {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	cfg := config.Default()
	cfg.Server.APIKeys = []string{"secret"}
	cfg.Server.CORSOrigins = []string{"https://example.com"}
	cfg.Server.MaxBodyBytes = 1 << 20
	cfg.Analytics.DefaultListLimit = 50
	cfg.Flush.Interval.Duration = time.Hour // tests call Flush explicitly

	buf := buffer.NewWithClient(client, "api", 1000)
	wh := memory.New()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Now().UTC().Truncate(time.Millisecond)
	svc := service.NewWithClock(buf, wh, cfg, log, func() time.Time { return now })
	fl := flusher.New(buf, wh, cfg.Flush, log)
	handler := api.New(svc, fl, cfg, log).Handler()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &apiFixture{srv: srv, svc: svc, fl: fl}
}

func (f *apiFixture) do(t *testing.T, method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, f.srv.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-API-Key", "secret")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, data
}

func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode %s: %v", string(data), err)
	}
	return out
}

func TestAuthAndHealth(t *testing.T) {
	f := newAPIFixture(t)
	resp, err := http.Get(f.srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz: %d", resp.StatusCode)
	}
	resp, _ = f.do(t, http.MethodGet, "/v1/events", nil, map[string]string{"X-API-Key": ""})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}
	resp, _ = f.do(t, http.MethodGet, "/v1/events", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestEventLifecycle(t *testing.T) {
	f := newAPIFixture(t)
	resp, data := f.do(t, http.MethodPost, "/v1/events", map[string]any{
		"type": "signup", "user_id": "u1", "properties": map[string]any{"plan": "pro"},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.StatusCode, data)
	}
	created := decode[domain.Event](t, data)
	etag := resp.Header.Get("ETag")
	if etag != `"1"` {
		t.Fatalf("etag: %q", etag)
	}

	// Conditional GET.
	resp, _ = f.do(t, http.MethodGet, "/v1/events/"+created.ID, nil, map[string]string{"If-None-Match": etag})
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", resp.StatusCode)
	}

	resp, data = f.do(t, http.MethodPatch, "/v1/events/"+created.ID, map[string]any{
		"properties": map[string]any{"plan": "enterprise"},
	}, map[string]string{"If-Match": `"1"`})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch: %d %s", resp.StatusCode, data)
	}
	updated := decode[domain.Event](t, data)
	if updated.Version != 2 || updated.Properties["plan"] != "enterprise" {
		t.Fatalf("unexpected update: %+v", updated)
	}

	// Stale If-Match.
	resp, _ = f.do(t, http.MethodPatch, "/v1/events/"+created.ID, map[string]any{"type": "other"}, map[string]string{"If-Match": `"1"`})
	if resp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("expected 412, got %d", resp.StatusCode)
	}

	resp, data = f.do(t, http.MethodGet, "/v1/events?limit=10", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list: %d %s", resp.StatusCode, data)
	}
	list := decode[domain.ListResult](t, data)
	if len(list.Events) != 1 || list.Events[0].ID != created.ID {
		t.Fatalf("unexpected list: %+v", list)
	}

	resp, data = f.do(t, http.MethodGet, "/v1/analytics/count?group_by=type", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("count: %d %s", resp.StatusCode, data)
	}
	count := decode[domain.CountResult](t, data)
	if count.Total != 1 || len(count.Rows) != 1 || count.Rows[0].Key != "signup" {
		t.Fatalf("unexpected count: %+v", count)
	}

	// Admin flush then delete.
	resp, data = f.do(t, http.MethodPost, "/v1/admin/flush", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("flush: %d %s", resp.StatusCode, data)
	}
	resp, _ = f.do(t, http.MethodDelete, "/v1/events/"+created.ID, nil, map[string]string{"If-Match": `"2"`})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	resp, _ = f.do(t, http.MethodGet, "/v1/events/"+created.ID, nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
	// Deleting again is idempotent.
	resp, _ = f.do(t, http.MethodDelete, "/v1/events/"+created.ID, nil, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("idempotent delete: %d", resp.StatusCode)
	}
}

func TestBatchValidationAndCustomIDs(t *testing.T) {
	f := newAPIFixture(t)
	resp, data := f.do(t, http.MethodPost, "/v1/events/batch", map[string]any{
		"events": []map[string]any{
			{"id": "batch-1", "type": "a"},
			{"id": "batch-2", "type": "b"},
		},
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("batch: %d %s", resp.StatusCode, data)
	}
	var out struct {
		Events []domain.Event `json:"events"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Events) != 2 {
		t.Fatalf("expected 2 events: %+v", out.Events)
	}

	// Duplicate id in the same batch is rejected atomically.
	resp, _ = f.do(t, http.MethodPost, "/v1/events/batch", map[string]any{
		"events": []map[string]any{{"id": "dup", "type": "a"}, {"id": "dup", "type": "b"}},
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}

	resp, _ = f.do(t, http.MethodPost, "/v1/events", map[string]any{"type": "bad type"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
	// Unknown JSON fields are rejected.
	resp, _ = f.do(t, http.MethodPost, "/v1/events", map[string]any{"type": "ok", "unknown": 1}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown field, got %d", resp.StatusCode)
	}
}

func TestCORSAndMetricsAndStats(t *testing.T) {
	f := newAPIFixture(t)
	req, _ := http.NewRequest(http.MethodOptions, f.srv.URL+"/v1/events", nil)
	req.Header.Set("Origin", "https://example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("preflight: %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://example.com" {
		t.Fatalf("cors origin: %q", got)
	}

	f.do(t, http.MethodPost, "/v1/events", map[string]any{"type": "signup"}, nil)
	resp, data := f.do(t, http.MethodGet, "/v1/stats", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stats: %d %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), `"warehouse"`) {
		t.Fatalf("unexpected stats: %s", data)
	}
	resp, data = f.do(t, http.MethodGet, "/metrics", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metrics: %d %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), "rdatabase_http_requests_total") || !strings.Contains(string(data), "rdatabase_buffer_up 1") {
		t.Fatalf("unexpected metrics: %s", data)
	}
}
