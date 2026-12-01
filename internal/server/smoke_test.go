package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/store"
)

func smokeGet(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, body
}

func smokeCSRFToken(t *testing.T, baseURL string) string {
	t.Helper()
	_, body := smokeGet(t, baseURL+"/")
	for _, line := range strings.Split(string(body), "\n") {
		if strings.Contains(line, "csrf-token") {
			if parts := strings.Split(line, `content="`); len(parts) > 1 {
				return strings.Split(parts[1], `"`)[0]
			}
		}
	}
	t.Fatal("csrf token not found in index")
	return ""
}

func TestSmokeReadEndpoints(t *testing.T) {
	srv, baseURL := setupTestServer(t)
	defer srv.Stop()

	jsonEndpoints := []string{
		"/api/status",
		"/api/events",
		"/api/events?limit=5&kind=outage",
		"/api/samples",
		"/api/samples?failed_only=true&limit=5",
		"/api/rollups",
		"/api/targets",
		"/api/update/status",
		"/api/export/rollups.json",
	}
	for _, path := range jsonEndpoints {
		res, body := smokeGet(t, baseURL+path)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", path, res.StatusCode)
		}
		if !json.Valid(body) {
			t.Fatalf("%s: response is not valid JSON: %s", path, body)
		}
	}

	for _, path := range []string{"/api/export/events.csv", "/api/export/samples.csv", "/api/export/rollups.csv"} {
		res, body := smokeGet(t, baseURL+path)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", path, res.StatusCode)
		}
		if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
			t.Fatalf("%s: content type %q", path, ct)
		}
		if len(body) == 0 {
			t.Fatalf("%s: empty csv, expected a header row", path)
		}
	}

	res, body := smokeGet(t, baseURL+"/app.js")
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "calcState") {
		t.Fatalf("/app.js not served correctly: status %d", res.StatusCode)
	}

	var status struct {
		Version  string `json:"version"`
		Snapshot struct {
			StateString string `json:"state_string"`
		} `json:"snapshot"`
	}
	_, body = smokeGet(t, baseURL+"/api/status")
	if err := json.Unmarshal(body, &status); err != nil {
		t.Fatal(err)
	}
	if status.Version != "test" || status.Snapshot.StateString != "HEALTHY" {
		t.Fatalf("unexpected status payload: %+v", status)
	}
}

func TestSmokeEventDetailErrors(t *testing.T) {
	srv, baseURL := setupTestServer(t)
	defer srv.Stop()

	if res, _ := smokeGet(t, baseURL+"/api/events/not-a-number"); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad id: status %d, want 400", res.StatusCode)
	}
	if res, _ := smokeGet(t, baseURL+"/api/events/999999"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("missing event: status %d, want 404", res.StatusCode)
	}
}

func TestSmokeIncidentNotes(t *testing.T) {
	srv, baseURL := setupTestServer(t)
	defer srv.Stop()
	db, err := store.OpenDB(filepath.Join(os.Getenv("NETSCAN_DATA_DIR"), "srv.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Minute).UnixMilli()
	_, err = db.Exec(`INSERT INTO events (id, kind, classification, network_id, start_ms, start_uncert_ms, end_ms, duration_ms, gateway_ok_pct)
		VALUES (1, 'outage', 'WAN', 1, ?, 1000, ?, 5000, 100), (2, 'blip', 'DNS_SYSTEM', 1, ?, 500, ?, 500, 100);`,
		now, now+5000, now, now+500)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	token := smokeCSRFToken(t, baseURL)
	client := &http.Client{Timeout: 3 * time.Second}
	put := func(path, key, body string, want int) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, baseURL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-NetScan-Token", key)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("PUT %s returned %d, want %d", path, res.StatusCode, want)
		}
	}
	const path = "/api/events/1"
	const note = "Call froze <check Wi-Fi>"
	put(path, "", `{"note":"unexpected"}`, http.StatusForbidden)
	put(path, token, `{"note":null}`, http.StatusBadRequest)
	put(path, token, `{"note":"`+strings.Repeat("a", 281)+`"}`, http.StatusBadRequest)
	put("/api/events/2", token, `{"note":"blip"}`, http.StatusNotFound)
	put("/api/events/99", token, `{"note":"missing"}`, http.StatusNotFound)
	put(path, token, `{"note":"First note"}`, http.StatusOK)
	put(path, token, `{"note":"  `+note+`  "}`, http.StatusOK)

	checkNote := func(want string) {
		t.Helper()
		res, body := smokeGet(t, baseURL+path)
		var detail store.EventDetail
		if err := json.Unmarshal(body, &detail); err != nil || res.StatusCode != http.StatusOK || detail.Note != want {
			t.Fatalf("GET %s returned %d, note %q, error %v; want %q", path, res.StatusCode, detail.Note, err, want)
		}
	}
	checkNote(note)
	for _, report := range []struct{ path, withNotes, expected string }{
		{"/api/export/report.html?period=7d", "&notes=1", "Call froze &lt;check Wi-Fi&gt;"},
		{"/api/export/isp-report.txt", "?notes=1", note},
	} {
		res, body := smokeGet(t, baseURL+report.path)
		if res.StatusCode != http.StatusOK || strings.Contains(string(body), "Call froze") {
			t.Fatalf("%s returned %d or exposed a note without opting in", report.path, res.StatusCode)
		}
		res, body = smokeGet(t, baseURL+report.path+report.withNotes)
		if res.StatusCode != http.StatusOK || !strings.Contains(string(body), report.expected) {
			t.Fatalf("%s returned %d or omitted its note", report.path, res.StatusCode)
		}
	}
	put(path, token, `{"note":""}`, http.StatusOK)
	checkNote("")
}

func TestSmokePauseAndResume(t *testing.T) {
	srv, baseURL := setupTestServer(t)
	defer srv.Stop()

	token := smokeCSRFToken(t, baseURL)
	client := &http.Client{Timeout: 3 * time.Second}
	for _, path := range []string{"/api/pause", "/api/resume"} {
		req, _ := http.NewRequest(http.MethodPost, baseURL+path, nil)
		req.Header.Set("X-NetScan-Token", token)
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("POST %s: status %d", path, res.StatusCode)
		}
	}

	req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/pause", nil)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without token: status %d, want 403", res.StatusCode)
	}
}

func TestExportReport(t *testing.T) {
	srv, baseURL := setupTestServer(t)
	defer srv.Stop()

	for _, period := range []string{"", "24h", "7d", "30d"} {
		url := baseURL + "/api/export/report.html"
		if period != "" {
			url += "?period=" + period
		}
		res, body := smokeGet(t, url)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("period %q: status %d: %s", period, res.StatusCode, body)
		}
		if ct := res.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Errorf("period %q: content type %q", period, ct)
		}
		if res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("period %q: report may be cached", period)
		}
		if res.Header.Get("Content-Disposition") != "" {
			t.Errorf("period %q: report should open inline", period)
		}
		if !strings.Contains(string(body), "Connection stability report") || !strings.HasSuffix(strings.TrimSpace(string(body)), "</html>") {
			t.Errorf("period %q: not a complete report page", period)
		}
	}

	res, _ := smokeGet(t, baseURL+"/api/export/report.html?period=7d&download=1")
	if cd := res.Header.Get("Content-Disposition"); cd != `attachment; filename="netscan-report-7d.html"` {
		t.Errorf("download header = %q", cd)
	}

	if res, _ := smokeGet(t, baseURL+"/api/export/report.html?period=1y"); res.StatusCode != http.StatusBadRequest {
		t.Errorf("bad period: status %d, want 400", res.StatusCode)
	}

	resp, err := http.Post(baseURL+"/api/export/report.html", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Errorf("POST was accepted")
	}
}
