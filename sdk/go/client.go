// Package rdatabase is the official Go client for the rdatabase HTTP API.
//
//	client, err := rdatabase.New(rdatabase.Config{
//	    BaseURL: "http://localhost:8080",
//	    APIKey:  "dev-key",
//	})
//	event, err := client.Capture(ctx, rdatabase.EventInput{
//	    Type: "signup", UserID: "u1", Properties: map[string]any{"plan": "pro"},
//	})
package rdatabase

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
)

const maxResponseBytes = 16 << 20

// Config configures a Client.
type Config struct {
	BaseURL    string
	APIKey     string
	Namespace  string
	HTTPClient *http.Client
	Timeout    time.Duration
	UserAgent  string
}

// Client talks to one rdatabase deployment.
type Client struct {
	baseURL   *url.URL
	apiKey    string
	namespace string
	userAgent string
	http      *http.Client
}

// New validates configuration and returns a client.
func New(cfg Config) (*Client, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = "http://localhost:8080"
	}
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("rdatabase: invalid BaseURL %q", cfg.BaseURL)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
		hc = &http.Client{Timeout: timeout}
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = "rdatabase-go-sdk/0.1.0"
	}
	return &Client{
		baseURL:   u,
		apiKey:    cfg.APIKey,
		namespace: strings.TrimSpace(cfg.Namespace),
		userAgent: ua,
		http:      hc,
	}, nil
}

// Capture creates one event.
func (c *Client) Capture(ctx context.Context, in EventInput) (*Event, error) {
	in.Namespace = c.namespaceOrDefault(in.Namespace)
	var out Event
	if err := c.do(ctx, http.MethodPost, "/v1/events", nil, in, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CaptureBatch atomically creates up to 500 events.
func (c *Client) CaptureBatch(ctx context.Context, events []EventInput) ([]*Event, error) {
	payloadEvents := make([]EventInput, len(events))
	copy(payloadEvents, events)
	for i := range payloadEvents {
		payloadEvents[i].Namespace = c.namespaceOrDefault(payloadEvents[i].Namespace)
	}
	payload := struct {
		Events []EventInput `json:"events"`
	}{Events: payloadEvents}
	var out struct {
		Events []*Event `json:"events"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/events/batch", nil, payload, nil, &out); err != nil {
		return nil, err
	}
	return out.Events, nil
}

// Get fetches one event.
func (c *Client) Get(ctx context.Context, id string) (*Event, error) {
	var out Event
	if err := c.do(ctx, http.MethodGet, "/v1/events/"+url.PathEscape(id), nil, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update patches an event. version enables If-Match optimistic concurrency.
func (c *Client) Update(ctx context.Context, id string, patch Patch, version *uint64) (*Event, error) {
	headers := map[string]string{}
	if version != nil {
		headers["If-Match"] = quoteVersion(*version)
	}
	var out Event
	if err := c.do(ctx, http.MethodPatch, "/v1/events/"+url.PathEscape(id), nil, patch, headers, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete soft-deletes an event. Deleting an already-deleted event succeeds.
func (c *Client) Delete(ctx context.Context, id string, version *uint64) error {
	headers := map[string]string{}
	if version != nil {
		headers["If-Match"] = quoteVersion(*version)
	}
	return c.do(ctx, http.MethodDelete, "/v1/events/"+url.PathEscape(id), nil, nil, headers, nil)
}

// List returns a merged page of recent (Redis) and historical (ClickHouse) events.
func (c *Client) List(ctx context.Context, params ListParams) (*ListResult, error) {
	q := url.Values{}
	addTime(q, "from", params.From)
	addTime(q, "to", params.To)
	if params.Namespace != "" {
		q.Set("namespace", params.Namespace)
	} else if c.namespace != "" {
		q.Set("namespace", c.namespace)
	}
	if params.Type != "" {
		q.Set("type", params.Type)
	}
	if params.UserID != "" {
		q.Set("user_id", params.UserID)
	}
	if params.Limit > 0 {
		q.Set("limit", strconv.Itoa(params.Limit))
	}
	if params.Offset > 0 {
		q.Set("offset", strconv.Itoa(params.Offset))
	}
	var out ListResult
	if err := c.do(ctx, http.MethodGet, "/v1/events", q, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Count returns grouped counts from the merged warehouse + buffer view.
func (c *Client) Count(ctx context.Context, params CountParams) (*CountResult, error) {
	q := url.Values{}
	addTime(q, "from", params.From)
	addTime(q, "to", params.To)
	if params.Namespace != "" {
		q.Set("namespace", params.Namespace)
	} else if c.namespace != "" {
		q.Set("namespace", c.namespace)
	}
	if params.Type != "" {
		q.Set("type", params.Type)
	}
	if params.UserID != "" {
		q.Set("user_id", params.UserID)
	}
	if params.GroupBy != "" {
		q.Set("group_by", params.GroupBy)
	}
	if params.Limit > 0 {
		q.Set("limit", strconv.Itoa(params.Limit))
	}
	var out CountResult
	if err := c.do(ctx, http.MethodGet, "/v1/analytics/count", q, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Flush asks the server to drain the Redis dirty queue immediately.
func (c *Client) Flush(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/v1/admin/flush", nil, nil, nil, nil)
}

func (c *Client) namespaceOrDefault(ns string) string {
	if strings.TrimSpace(ns) != "" {
		return ns
	}
	return c.namespace
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, headers map[string]string, out any) error {
	u := *c.baseURL
	u.Path = strings.TrimRight(u.Path, "/") + path
	if query != nil {
		u.RawQuery = query.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("rdatabase: encode request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return fmt.Errorf("rdatabase: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("X-API-Key", c.apiKey)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("rdatabase: request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("rdatabase: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeAPIError(resp, data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("rdatabase: decode response: %w", err)
	}
	return nil
}

func decodeAPIError(resp *http.Response, data []byte) error {
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Field   string `json:"field"`
		} `json:"error"`
		RequestID string `json:"request_id"`
	}
	_ = json.Unmarshal(data, &payload)
	msg := payload.Error.Message
	if msg == "" {
		msg = strings.TrimSpace(string(data))
	}
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &APIError{
		StatusCode: resp.StatusCode,
		Code:       payload.Error.Code,
		Message:    msg,
		Field:      payload.Error.Field,
		RequestID:  payload.RequestID,
	}
}

func quoteVersion(v uint64) string { return `"` + strconv.FormatUint(v, 10) + `"` }

func addTime(q url.Values, key string, t time.Time) {
	if !t.IsZero() {
		q.Set(key, t.UTC().Format(time.RFC3339Nano))
	}
}

// IsAPIError extracts an *APIError.
func IsAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}
