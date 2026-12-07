package api

import (
	"net/http"

	"github.com/obra/edition/internal/service"
)

func (h *handlers) ignoreRules(w http.ResponseWriter, r *http.Request) {
	if h.stream == nil {
		WriteError(w, http.StatusServiceUnavailable, "reader unavailable")
		return
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodPost:
		var rule service.IgnoreRule
		if !decodeJSONBody(w, r, &rule) {
			return
		}
		if err := h.stream.AddIgnoreRule(ctx, rule); err != nil {
			writeServiceError(w, err)
			return
		}
	case http.MethodDelete:
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		if err := h.stream.RemoveIgnoreRule(ctx, id); err != nil {
			writeServiceError(w, err)
			return
		}
	}
	rules, err := h.stream.IgnoreRules(ctx)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	WriteJSON(w, http.StatusOK, rules)
}
