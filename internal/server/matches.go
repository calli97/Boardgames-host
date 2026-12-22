package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/calli97/Boardgames-host/internal/gameengine"
	"github.com/calli97/Boardgames-host/internal/room"
)

// listMatches: GET /api/admin/matches?game=owner/repo. Partidas guardadas, la
// última que se jugó primero. Se cargan por WebSocket (admin.loadMatch).
func listMatches(rm *room.Room) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ms, err := rm.SavedMatches(r.Context(), r.URL.Query().Get("game"))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"matches": ms})
	}
}

// deleteMatch: DELETE /api/admin/matches/{id}.
func deleteMatch(rm *room.Room) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_id"})
			return
		}
		switch err := rm.DeleteSaved(r.Context(), id); {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, gameengine.ErrNoSaved):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": err.Error()})
		case errors.Is(err, room.ErrSavedInUse):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "in_use", "message": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		}
	}
}
