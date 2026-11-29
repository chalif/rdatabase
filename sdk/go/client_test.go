package rdatabase

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T, fn func(w http.ResponseWriter, r *http.Request)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(fn))
	t.Cleanup(srv.Close)
	c, err := New(Config{BaseURL: srv.URL, APIKey: "secret", Namespace: "tenant"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCapture(t *testing.T) {
	var body map[string]any
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "secret" {
			t.Errorf("missing api key")
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/events" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"e1","namespace":"tenant","type":"signup","timestamp":"2026-11-29T12:00:00Z","properties":{"plan":"pro"},"version":1,"received_at":"2026-11-29T12:00:00Z","updated_at":"2026-11-29T12:00:00Z"}`))
	})
	ts := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	e, err := c.Capture(context.Background(), EventInput{Type: "signup", UserID: "u1", Timestamp: &ts, Properties: map[string]any{"plan": "pro"}})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "e1" || e.Version != 1 || e.Properties["plan"] != "pro" {
		t.Fatalf("unexpected event: %+v", e)
	}
	if body["namespace"] != "tenant" || body["type"] != "signup" {
		t.Fatalf("unexpected body: %+v", body)
	}
}

func TestUpdateIfMatchAndAPIError(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/events/missing" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"event not found"},"request_id":"r1"}`))
			return
		}
		if r.Header.Get("If-Match") != `"3"` {
			t.Errorf("If-Match: %q", r.Header.Get("If-Match"))
		}
		_, _ = w.Write([]byte(`{"id":"e1","type":"purchase","version":4}`))
	})
	e, err := c.Update(context.Background(), "e1", Patch{Type: String("purchase")}, Version(3))
	if err != nil {
		t.Fatal(err)
	}
	if e.Version != 4 {
		t.Fatalf("version: %d", e.Version)
	}
	_, err = c.Get(context.Background(), "missing")
	if !IsNotFound(err) {
		t.Fatalf("expected not found, got %v", err)
	}
	apiErr, ok := IsAPIError(err)
	if !ok || apiErr.RequestID != "r1" || apiErr.Code != "not_found" {
		t.Fatalf("unexpected error: %+v", apiErr)
	}
}

func TestListAndCountQuery(t *testing.T) {
	var query string
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		if strings.HasPrefix(r.URL.Path, "/v1/analytics") {
			_, _ = w.Write([]byte(`{"group_by":"type","from":"2026-11-01T00:00:00Z","to":"2026-11-30T00:00:00Z","total":7,"rows":[{"key":"signup","count":7}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"events":[{"id":"e1"}],"limit":10,"offset":0}`))
	})
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	list, err := c.List(context.Background(), ListParams{From: from, To: to, Type: "signup", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Events) != 1 {
		t.Fatalf("list: %+v", list)
	}
	if !strings.Contains(query, "namespace=tenant") || !strings.Contains(query, "type=signup") {
		t.Fatalf("query: %s", query)
	}
	count, err := c.Count(context.Background(), CountParams{From: from, To: to, GroupBy: GroupByType})
	if err != nil {
		t.Fatal(err)
	}
	if count.Total != 7 || count.Rows[0].Key != "signup" {
		t.Fatalf("count: %+v", count)
	}
}

func TestDeleteAndBatch(t *testing.T) {
	c := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/events":
			_, _ = w.Write([]byte(`{"id":"e1"}`))
		case "/v1/events/batch":
			_, _ = w.Write([]byte(`{"events":[{"id":"a"},{"id":"b"}]}`))
		case "/v1/events/e1":
			w.WriteHeader(http.StatusNoContent)
		case "/v1/admin/flush":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
	})
	events, err := c.CaptureBatch(context.Background(), []EventInput{{Type: "a"}, {Type: "b"}})
	if err != nil || len(events) != 2 {
		t.Fatalf("batch: %+v %v", events, err)
	}
	if err := c.Delete(context.Background(), "e1", Version(1)); err != nil {
		t.Fatal(err)
	}
	if err := c.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}
