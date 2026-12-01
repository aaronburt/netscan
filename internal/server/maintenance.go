package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/aaronburt/netscan/internal/store"
)

func (s *Server) handleMaintenance(w http.ResponseWriter, r *http.Request) {
	nowMS := time.Now().UnixMilli()
	windows, err := s.storeReader.MaintenanceWindows(r.Context(), nowMS)
	if err != nil {
		http.Error(w, "Could not load maintenance windows", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"now_ms": nowMS, "windows": windows})
}

func (s *Server) handleSaveMaintenance(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StartMS         int64  `json:"start_ms"`
		EndMS           int64  `json:"end_ms"`
		DurationMinutes int64  `json:"duration_minutes"`
		Label           string `json:"label"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || json.Unmarshal(body, &req) != nil {
		http.Error(w, "Expected a JSON maintenance window", http.StatusBadRequest)
		return
	}
	label := strings.TrimSpace(req.Label)
	if len(utf16.Encode([]rune(label))) > 120 {
		http.Error(w, "Labels can be up to 120 characters", http.StatusBadRequest)
		return
	}
	nowMS := time.Now().UnixMilli()
	const latestMS = 8_640_000_000_000_000
	const minuteMS = time.Minute / time.Millisecond
	if req.DurationMinutes != 0 {
		if r.Method != http.MethodPost || req.StartMS != 0 || req.EndMS != 0 || req.DurationMinutes < 1 || req.DurationMinutes > (latestMS-nowMS)/int64(minuteMS) {
			http.Error(w, "Enter a valid mute duration in minutes", http.StatusBadRequest)
			return
		}
		req.StartMS = nowMS
		req.EndMS = nowMS + req.DurationMinutes*int64(minuteMS)
	} else if req.StartMS <= nowMS || req.EndMS <= req.StartMS || req.EndMS > latestMS {
		http.Error(w, "Choose a future start time and an end time after it", http.StatusBadRequest)
		return
	}
	window := store.MaintenanceWindow{StartMS: req.StartMS, EndMS: req.EndMS, Label: label}
	if r.Method == http.MethodPost {
		err = s.storeWriter.CreateMaintenance(r.Context(), window)
	} else {
		window.ID, err = strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || window.ID <= 0 {
			http.Error(w, "Invalid maintenance window ID", http.StatusBadRequest)
			return
		}
		err = s.storeWriter.UpdateMaintenance(r.Context(), window, nowMS)
	}
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "This window is no longer upcoming", http.StatusConflict)
	} else if err != nil {
		http.Error(w, "Could not save maintenance window", http.StatusInternalServerError)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleCancelMaintenance(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid maintenance window ID", http.StatusBadRequest)
		return
	}
	err = s.storeWriter.CancelMaintenance(r.Context(), id, time.Now().UnixMilli())
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "This window has already ended or been cancelled", http.StatusConflict)
	} else if err != nil {
		http.Error(w, "Could not end or cancel maintenance", http.StatusInternalServerError)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}
