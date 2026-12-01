package server

import (
	"encoding/json"
	"net/http"

	"github.com/aaronburt/netscan/internal/store"
)

func (s *Server) SetBackups(b *store.Backups) {
	s.backups = b
}

type backupsResponse struct {
	Dir     string             `json:"dir"`
	Backups []store.BackupInfo `json:"backups"`
}

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	if s.backups == nil {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if _, err := s.backups.Create("manual"); err != nil {
			http.Error(w, "backup failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	list, err := s.backups.List()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []store.BackupInfo{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(backupsResponse{Dir: s.backups.Dir(), Backups: list})
}
