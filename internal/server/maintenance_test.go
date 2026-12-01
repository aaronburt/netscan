package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/detector"
	"github.com/aaronburt/netscan/internal/store"
)

func TestMaintenanceWindows(t *testing.T) {
	srv, baseURL := setupTestServer(t)
	defer srv.Stop()
	const path = "/api/maintenance"
	token := smokeCSRFToken(t, baseURL)
	client := &http.Client{Timeout: 3 * time.Second}
	request := func(method, suffix, jsonBody string, want int) {
		t.Helper()
		req, err := http.NewRequest(method, baseURL+path+suffix, strings.NewReader(jsonBody))
		if err != nil {
			t.Fatal(err)
		}
		if want != http.StatusForbidden {
			req.Header.Set("X-NetScan-Token", token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d", method, suffix, res.StatusCode, want)
		}
	}
	list := func() []store.MaintenanceWindow {
		t.Helper()
		res, body := smokeGet(t, baseURL+path)
		var payload struct {
			Windows []store.MaintenanceWindow `json:"windows"`
		}
		if err := json.Unmarshal(body, &payload); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("list: %d %s (%v)", res.StatusCode, body, err)
		}
		return payload.Windows
	}
	request(http.MethodPost, "", `{"duration_minutes":15}`, http.StatusForbidden)
	request(http.MethodPost, "", `{"duration_minutes":-1}`, http.StatusBadRequest)
	request(http.MethodPost, "", `{"duration_minutes":15}`, http.StatusNoContent)
	future := time.Now().Add(time.Hour).UnixMilli()
	scheduled := fmt.Sprintf(`{"start_ms":%d,"end_ms":%d,"label":"Router update"}`, future, future+60000)
	request(http.MethodPost, "", scheduled, http.StatusNoContent)
	windows := list()
	if len(windows) != 2 || windows[0].EndMS-windows[0].StartMS != 15*60000 || windows[1].Label != "Router update" {
		t.Fatalf("unexpected windows: %+v", windows)
	}
	active, upcoming := windows[0], windows[1]
	activePath := fmt.Sprintf("/%d", active.ID)
	upcomingPath := fmt.Sprintf("/%d", upcoming.ID)
	request(http.MethodPut, activePath, scheduled, http.StatusConflict)
	request(http.MethodPut, upcomingPath, strings.Replace(scheduled, "Router update", "Modem replacement", 1), http.StatusNoContent)
	if windows = list(); len(windows) != 2 || windows[1].Label != "Modem replacement" {
		t.Fatalf("edit did not persist: %+v", windows)
	}
	request(http.MethodDelete, upcomingPath, "", http.StatusNoContent)

	db, err := store.OpenDB(filepath.Join(os.Getenv("NETSCAN_DATA_DIR"), "srv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reader := store.NewStoreReader(db)
	if muted, err := reader.OutageMuted(active.StartMS); err != nil || !muted {
		t.Fatalf("active mute: %v, %v", muted, err)
	}
	_, err = db.Exec(`INSERT INTO events (id, kind, classification, network_id, start_ms, start_uncert_ms, end_ms)
		VALUES (1, 'outage', 'WAN', 1, ?, 1000, NULL), (2, 'outage', 'WAN', 1, ?, 1000, ?);`,
		active.StartMS-10000, active.StartMS-20000, active.StartMS)
	if err != nil {
		t.Fatal(err)
	}
	request(http.MethodDelete, activePath, "", http.StatusNoContent)
	if windows = list(); len(windows) != 0 {
		t.Fatalf("ended or cancelled windows still listed: %+v", windows)
	}
	if muted, err := reader.OutageMuted(time.Now().UnixMilli()); err != nil || muted {
		t.Fatalf("early end did not unmute: %v, %v", muted, err)
	}
	if muted, err := reader.OutageMuted(active.StartMS); err != nil || !muted {
		t.Fatalf("early end erased the elapsed mute: %v, %v", muted, err)
	}
	res, body := smokeGet(t, baseURL+"/api/events")
	var events []detector.Event
	if err := json.Unmarshal(body, &events); err != nil || res.StatusCode != http.StatusOK || len(events) != 2 || !events[0].Maintenance || events[1].Maintenance {
		t.Fatalf("unexpected event maintenance markers: %d %s (%v)", res.StatusCode, body, err)
	}
	res, body = smokeGet(t, baseURL+"/api/events/1")
	var detail store.EventDetail
	if err := json.Unmarshal(body, &detail); err != nil || res.StatusCode != http.StatusOK || !detail.Event.Maintenance {
		t.Fatalf("unexpected detail maintenance marker: %d %s (%v)", res.StatusCode, body, err)
	}
}
