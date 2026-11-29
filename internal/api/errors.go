package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rdatabase/rdatabase/internal/domain"
)

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

type errorResponse struct {
	Error     apiError `json:"error"`
	RequestID string   `json:"request_id,omitempty"`
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, status int, code, message, field string) {
	s.writeJSON(w, status, errorResponse{
		Error:     apiError{Code: code, Message: message, Field: field},
		RequestID: requestIDFrom(r.Context()),
	})
}

func (s *Server) failService(w http.ResponseWriter, r *http.Request, err error) {
	if ve, ok := domain.AsValidation(err); ok {
		s.fail(w, r, http.StatusBadRequest, "validation_error", ve.Message, ve.Field)
		return
	}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		s.fail(w, r, http.StatusNotFound, "not_found", "event not found", "")
	case errors.Is(err, domain.ErrConflict):
		s.fail(w, r, http.StatusConflict, "conflict", err.Error(), "")
	case errors.Is(err, domain.ErrPrecondition):
		s.fail(w, r, http.StatusPreconditionFailed, "precondition_failed", err.Error(), "")
	case errors.Is(err, domain.ErrTooLarge):
		s.fail(w, r, http.StatusRequestEntityTooLarge, "too_large", err.Error(), "")
	case errors.Is(err, domain.ErrUnavailable):
		s.log.Warn("storage unavailable", "request_id", requestIDFrom(r.Context()), "error", err)
		s.fail(w, r, http.StatusServiceUnavailable, "unavailable", "storage temporarily unavailable", "")
	default:
		s.log.Error("request failed", "request_id", requestIDFrom(r.Context()), "error", err)
		s.fail(w, r, http.StatusInternalServerError, "internal_error", "internal server error", "")
	}
}

func (s *Server) failDecode(w http.ResponseWriter, r *http.Request, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		s.fail(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", fmt.Sprintf("request body exceeds %d bytes", maxErr.Limit), "")
		return
	}
	s.fail(w, r, http.StatusBadRequest, "invalid_json", err.Error(), "")
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		s.log.Debug("write json failed", "error", err)
	}
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = s.cfg.Server.MaxBodyBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return &domain.ValidationError{Message: "request body must be valid JSON"}
		}
		return err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return &domain.ValidationError{Message: "request body must contain exactly one JSON object"}
	}
	return nil
}

func (s *Server) writeEvent(w http.ResponseWriter, r *http.Request, status int, e *domain.Event) {
	etag := fmt.Sprintf(`"%d"`, e.Version)
	w.Header().Set("ETag", etag)
	if r.Method == http.MethodGet && status == http.StatusOK {
		if inm := r.Header.Get("If-None-Match"); inm != "" {
			if matchesETag(inm, etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	if status == http.StatusCreated {
		w.Header().Set("Location", "/v1/events/"+e.ID)
	}
	s.writeJSON(w, status, e)
}

func matchesETag(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || part == etag || strings.TrimPrefix(part, "W/") == etag {
			return true
		}
	}
	return false
}

// parseVersion parses an If-Match value such as `"3"`, `3` or `W/"3"`.
func parseVersion(value string) (uint64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, errors.New("empty version")
	}
	if value == "*" {
		return 0, errAnyVersion
	}
	value = strings.TrimPrefix(value, "W/")
	value = strings.Trim(value, `"`)
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil || n == 0 {
		return 0, errors.New("version must be a positive integer")
	}
	return n, nil
}

var errAnyVersion = errors.New("any version")

func (s *Server) expectedVersion(r *http.Request) (*uint64, error) {
	var out *uint64
	if raw := r.Header.Get("If-Match"); raw != "" {
		v, err := parseVersion(raw)
		switch {
		case errors.Is(err, errAnyVersion):
			// If-Match: * means "any current version"; existence is enforced by
			// the service on update/delete.
		case err != nil:
			return nil, &domain.ValidationError{Field: "If-Match", Message: err.Error()}
		default:
			out = &v
		}
	}
	if raw := r.URL.Query().Get("version"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || v == 0 {
			return nil, &domain.ValidationError{Field: "version", Message: "must be a positive integer"}
		}
		if out != nil && *out != v {
			return nil, &domain.ValidationError{Field: "version", Message: "conflicts with If-Match header"}
		}
		out = &v
	}
	return out, nil
}

func parseQueryTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		// Heuristic: values above 10^11 are milliseconds.
		if n > 100_000_000_000 {
			return time.UnixMilli(n).UTC(), nil
		}
		return time.Unix(n, 0).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("expected RFC3339 or unix timestamp")
}

func parseInt(raw string, def int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, errors.New("must be an integer")
	}
	return n, nil
}
