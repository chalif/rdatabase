package api

import (
	"net/http"
	"strings"

	"github.com/rdatabase/rdatabase/internal/domain"
)

type createBatchRequest struct {
	Events []domain.CreateInput `json:"events"`
}

type createBatchResponse struct {
	Events []*domain.Event `json:"events"`
}

func (s *Server) handleCreateEvent(w http.ResponseWriter, r *http.Request) {
	var in domain.CreateInput
	if err := s.decodeJSON(w, r, &in, s.cfg.Server.MaxBodyBytes); err != nil {
		s.failDecode(w, r, err)
		return
	}
	event, err := s.svc.Create(r.Context(), in)
	if err != nil {
		s.failService(w, r, err)
		return
	}
	s.writeEvent(w, r, http.StatusCreated, event)
}

func (s *Server) handleCreateBatch(w http.ResponseWriter, r *http.Request) {
	var in createBatchRequest
	if err := s.decodeJSON(w, r, &in, s.cfg.Server.MaxBodyBytes); err != nil {
		s.failDecode(w, r, err)
		return
	}
	events, err := s.svc.CreateBatch(r.Context(), in.Events)
	if err != nil {
		s.failService(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, createBatchResponse{Events: events})
}

func (s *Server) handleGetEvent(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	event, err := s.svc.Get(r.Context(), id)
	if err != nil {
		s.failService(w, r, err)
		return
	}
	s.writeEvent(w, r, http.StatusOK, event)
}

func (s *Server) handleUpdateEvent(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	version, err := s.expectedVersion(r)
	if err != nil {
		s.failService(w, r, err)
		return
	}
	var patch domain.Patch
	if err := s.decodeJSON(w, r, &patch, s.cfg.Server.MaxBodyBytes); err != nil {
		s.failDecode(w, r, err)
		return
	}
	event, err := s.svc.Update(r.Context(), id, patch, version)
	if err != nil {
		s.failService(w, r, err)
		return
	}
	s.writeEvent(w, r, http.StatusOK, event)
}

func (s *Server) handleDeleteEvent(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	version, err := s.expectedVersion(r)
	if err != nil {
		s.failService(w, r, err)
		return
	}
	if err := s.svc.Delete(r.Context(), id, version); err != nil {
		s.failService(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	filter, err := s.filterFromQuery(r)
	if err != nil {
		s.failService(w, r, err)
		return
	}
	limit, err := parseInt(r.URL.Query().Get("limit"), 0)
	if err != nil {
		s.failService(w, r, &domain.ValidationError{Field: "limit", Message: err.Error()})
		return
	}
	offset, err := parseInt(r.URL.Query().Get("offset"), 0)
	if err != nil {
		s.failService(w, r, &domain.ValidationError{Field: "offset", Message: err.Error()})
		return
	}
	result, err := s.svc.List(r.Context(), domain.ListQuery{Filter: filter, Limit: limit, Offset: offset})
	if err != nil {
		s.failService(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleCount(w http.ResponseWriter, r *http.Request) {
	filter, err := s.filterFromQuery(r)
	if err != nil {
		s.failService(w, r, err)
		return
	}
	limit, err := parseInt(r.URL.Query().Get("limit"), 0)
	if err != nil {
		s.failService(w, r, &domain.ValidationError{Field: "limit", Message: err.Error()})
		return
	}
	groupBy := domain.GroupBy(strings.TrimSpace(r.URL.Query().Get("group_by")))
	result, err := s.svc.Count(r.Context(), domain.CountQuery{
		Filter:  filter,
		GroupBy: groupBy,
		Limit:   limit,
	})
	if err != nil {
		s.failService(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}

func (s *Server) filterFromQuery(r *http.Request) (domain.Filter, error) {
	q := r.URL.Query()
	from, err := parseQueryTime(q.Get("from"))
	if err != nil {
		return domain.Filter{}, &domain.ValidationError{Field: "from", Message: err.Error()}
	}
	to, err := parseQueryTime(q.Get("to"))
	if err != nil {
		return domain.Filter{}, &domain.ValidationError{Field: "to", Message: err.Error()}
	}
	return domain.Filter{
		Namespace: strings.TrimSpace(q.Get("namespace")),
		Type:      strings.TrimSpace(q.Get("type")),
		UserID:    strings.TrimSpace(q.Get("user_id")),
		From:      from,
		To:        to,
	}, nil
}
