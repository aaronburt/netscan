package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/aaronburt/netscan/internal/config"
	"github.com/aaronburt/netscan/internal/detector"
	"github.com/aaronburt/netscan/internal/export"
	"github.com/aaronburt/netscan/internal/health"
	"github.com/aaronburt/netscan/internal/hub"
	"github.com/aaronburt/netscan/internal/netenv"
	"github.com/aaronburt/netscan/internal/notify"
	"github.com/aaronburt/netscan/internal/probe"
	"github.com/aaronburt/netscan/internal/report"
	"github.com/aaronburt/netscan/internal/scheduler"
	"github.com/aaronburt/netscan/internal/store"
	"github.com/aaronburt/netscan/internal/switcher"
	"github.com/aaronburt/netscan/internal/updater"
)

//go:embed web/*
var webFS embed.FS

type Server struct {
	cfg         config.Config
	storeReader *store.StoreReader
	storeWriter *store.StoreWriter
	detector    *detector.Detector
	hub         *hub.Hub
	scheduler   *scheduler.Scheduler
	netEnv      *netenv.NetEnv
	registry    *probe.TargetRegistry
	updaterMgr  *updater.Manager
	version     string

	port      int
	csrfToken string

	notifier      *notify.Notifier
	health        *health.Monitor
	backups       *store.Backups
	persistNotify func(bool) error
	server        *http.Server
	listener      net.Listener
	lock          sync.Mutex

	// The profile fields are set by SetProfiles. custom mirrors the custom
	// profiles in config.json and is guarded by lock; profilesMu serialises
	// changes to them.
	profiles     *switcher.Switcher
	profilesPath string
	custom       []config.Profile
	profilesMu   sync.Mutex
}

func NewServer(
	cfg config.Config,
	storeReader *store.StoreReader,
	storeWriter *store.StoreWriter,
	det *detector.Detector,
	h *hub.Hub,
	sched *scheduler.Scheduler,
	ne *netenv.NetEnv,
	reg *probe.TargetRegistry,
	version string,
) (*Server, error) {
	tokenBytes := make([]byte, 16)
	_, _ = rand.Read(tokenBytes)
	token := hex.EncodeToString(tokenBytes)

	return &Server{
		cfg:         cfg,
		storeReader: storeReader,
		storeWriter: storeWriter,
		detector:    det,
		hub:         h,
		scheduler:   sched,
		netEnv:      ne,
		registry:    reg,
		version:     version,
		csrfToken:   token,
	}, nil
}

func (s *Server) SetNotifier(n *notify.Notifier, persist func(bool) error) {
	s.notifier = n
	s.persistNotify = persist
}

func (s *Server) handleNotify(w http.ResponseWriter, r *http.Request) {
	if s.notifier == nil {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body); err != nil || body.Enabled == nil {
			http.Error(w, "expected {\"enabled\": true|false}", http.StatusBadRequest)
			return
		}
		s.notifier.SetEnabled(*body.Enabled)
		if s.persistNotify != nil {
			if err := s.persistNotify(*body.Enabled); err != nil {
				http.Error(w, "could not save the setting: "+err.Error(), http.StatusInternalServerError)
				return
			}
		}
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"enabled": s.notifier.Enabled()})
}

func (s *Server) Port() int {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.port
}

func (s *Server) SetUpdaterManager(mgr *updater.Manager) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.updaterMgr = mgr
}

// Start binds the listener and serves the dashboard. It is a no-op if the
// server is already running, and can be called again after Stop.
func (s *Server) Start() error {
	s.lock.Lock()
	running := s.server != nil
	s.lock.Unlock()
	if running {
		return nil
	}

	basePort := s.cfg.HTTP.Port
	if basePort <= 0 {
		basePort = 9095
	}

	var listener net.Listener
	var chosenPort int
	var err error

	for p := basePort; p <= basePort+10; p++ {
		addr := fmt.Sprintf("%s:%d", s.cfg.HTTP.Addr, p)
		listener, err = net.Listen("tcp", addr)
		if err == nil {
			chosenPort = p
			break
		}
	}
	if listener == nil {
		return fmt.Errorf("unable to bind to any port between %d and %d: %w", basePort, basePort+10, err)
	}

	_ = os.WriteFile(config.PortPath(), []byte(strconv.Itoa(chosenPort)), 0644)

	mux := http.NewServeMux()
	s.registerRoutes(mux)

	handler := s.securityMiddleware(mux)
	srv := &http.Server{
		Handler:      handler,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
	}

	s.lock.Lock()
	s.port = chosenPort
	s.listener = listener
	s.server = srv
	s.lock.Unlock()

	go func() {
		_ = srv.Serve(listener)
	}()

	return nil
}

// Running reports whether the dashboard is currently being served.
func (s *Server) Running() bool {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.server != nil
}

// Stop shuts the dashboard down and frees its port. The server can be
// started again afterwards.
func (s *Server) Stop() error {
	s.lock.Lock()
	srv := s.server
	s.server = nil
	s.listener = nil
	s.port = 0
	s.lock.Unlock()

	if srv == nil {
		return nil
	}
	_ = os.Remove(config.PortPath())
	return srv.Close()
}

func (s *Server) securityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if strings.Contains(host, ":") {
			h, _, err := net.SplitHostPort(host)
			if err == nil {
				host = h
			}
		}

		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "Forbidden host", http.StatusForbidden)
			return
		}

		w.Header().Set("Content-Security-Policy", "default-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; font-src 'self' https://fonts.gstatic.com data:; img-src 'self' data:; connect-src 'self';")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")

		// Every route that changes state needs the CSRF token.
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			token := r.Header.Get("X-NetScan-Token")
			if token != s.csrfToken {
				http.Error(w, "Invalid CSRF token", http.StatusForbidden)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/styles.css", s.handleStyles)
	mux.HandleFunc("/favicon.svg", s.handleFavicon)
	mux.HandleFunc("/app.js", s.handleAppJS)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/targets", s.handleTargets)
	mux.HandleFunc("/api/stream", s.handleStream)
	mux.HandleFunc("/api/events", s.handleEvents)
	mux.HandleFunc("/api/events/", s.handleEventDetail)
	mux.HandleFunc("GET /api/ip-family-events", s.handleIPFamilyEvents)
	mux.HandleFunc("/api/samples", s.handleSamples)
	mux.HandleFunc("/api/rollups", s.handleRollups)
	mux.HandleFunc("/api/pause", s.handlePause)
	mux.HandleFunc("/api/resume", s.handleResume)
	mux.HandleFunc("/api/notify", s.handleNotify)
	mux.HandleFunc("GET /api/maintenance", s.handleMaintenance)
	mux.HandleFunc("POST /api/maintenance", s.handleSaveMaintenance)
	mux.HandleFunc("PUT /api/maintenance/{id}", s.handleSaveMaintenance)
	mux.HandleFunc("DELETE /api/maintenance/{id}", s.handleCancelMaintenance)
	mux.HandleFunc("/api/export/isp-report.txt", s.handleExportISPReport)
	mux.HandleFunc("/api/export/report.html", s.handleExportReport)
	mux.HandleFunc("/api/export/events.csv", s.handleExportEventsCSV)
	mux.HandleFunc("/api/export/samples.csv", s.handleExportSamplesCSV)
	mux.HandleFunc("/api/export/rollups.csv", s.handleExportRollupsCSV)
	mux.HandleFunc("/api/export/rollups.json", s.handleExportRollupsJSON)
	mux.HandleFunc("/api/update/status", s.handleUpdateStatus)
	mux.HandleFunc("/api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("/api/update/apply", s.handleUpdateApply)
	mux.HandleFunc("/api/update/restart", s.handleUpdateRestart)
	mux.HandleFunc("/api/history/reset", s.handleResetHistory)
	mux.HandleFunc("/api/backups", s.handleBackups)
	mux.HandleFunc("/api/profiles/history", s.handleProfileHistory)
	mux.HandleFunc("/api/profiles", s.handleProfiles)
	mux.HandleFunc("/api/profiles/validate", s.handleProfilesValidate)
	mux.HandleFunc("/api/profiles/test-hosts", s.handleProfilesTestHosts)
	mux.HandleFunc("/api/profiles/reload", s.handleProfilesReload)
	mux.HandleFunc("/api/profiles/", s.handleProfile)
}

func (s *Server) handleResetHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if s.backups != nil {
		if _, err := s.backups.Create("pre-reset"); err != nil {
			http.Error(w, fmt.Sprintf("Could not back up history before reset, nothing was changed: %v", err), http.StatusInternalServerError)
			return
		}
	}

	if s.storeWriter != nil {
		if err := s.storeWriter.ResetHistory(); err != nil {
			http.Error(w, fmt.Sprintf("Failed to reset history: %v", err), http.StatusInternalServerError)
			return
		}
	}

	if s.detector != nil {
		s.detector.Reset()
		if s.hub != nil {
			s.hub.PublishSnapshot(s.detector.GetSnapshot())
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"ok":true,"message":"Timeline history successfully reset"}`))
}

func (s *Server) SetHealth(m *health.Monitor) {
	s.health = m
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if s.health == nil {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"app":"netscan","status":"ok"}`))
		return
	}
	rep := s.health.Evaluate(r.Context())
	if !rep.Healthy() {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(rep)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	content, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "Failed to load index.html", http.StatusInternalServerError)
		return
	}

	htmlStr := strings.ReplaceAll(string(content), "{{CSRF_TOKEN}}", s.csrfToken)
	htmlStr = strings.ReplaceAll(htmlStr, "{{VERSION}}", s.version)
	htmlStr = strings.ReplaceAll(htmlStr, "{{UPDATES_HIDDEN}}", s.updatesHidden())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_, _ = w.Write([]byte(htmlStr))
}

// updatesHidden returns the class that hides the header's update button.
// A container updates by pulling a new image, so there is nothing to offer.
func (s *Server) updatesHidden() string {
	s.lock.Lock()
	mgr := s.updaterMgr
	s.lock.Unlock()
	if mgr != nil && mgr.Status().Container {
		return " hidden"
	}
	return ""
}

func (s *Server) handleStyles(w http.ResponseWriter, _ *http.Request) {
	content, err := webFS.ReadFile("web/styles.css")
	if err != nil {
		http.Error(w, "Failed to load styles.css", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_, _ = w.Write(content)
}

func (s *Server) handleFavicon(w http.ResponseWriter, _ *http.Request) {
	content, err := webFS.ReadFile("web/favicon.svg")
	if err != nil {
		http.Error(w, "Failed to load favicon.svg", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(content)
}

func (s *Server) handleAppJS(w http.ResponseWriter, _ *http.Request) {
	content, err := webFS.ReadFile("web/app.js")
	if err != nil {
		http.Error(w, "Failed to load app.js", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_, _ = w.Write(content)
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	snap := s.detector.GetSnapshot()
	netInfo := s.netEnv.GetNetworkInfo()
	gatewayIP := ""
	if netInfo.GatewayIP != nil {
		gatewayIP = netInfo.GatewayIP.String()
	}

	payload := map[string]any{
		"version":  s.version,
		"snapshot": snap,
		"store":    s.storeWriter.Stats(),
		"scheduler": map[string]any{
			"dropped_results": s.scheduler.DroppedResults(),
		},
		"network": map[string]any{
			"gateway_ip":  gatewayIP,
			"gateway_mac": netInfo.GatewayMAC,
			"is_vpn":      netInfo.IsVPN,
			"interface":   netInfo.InterfaceName,
		},
		"active_profile": s.activeProfileSummary(),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

// handleTargets lists every target currently being probed, so the dashboard
// can label and group them without hard-coding ids.
func (s *Server) handleTargets(w http.ResponseWriter, _ *http.Request) {
	targets := []probe.Target{}
	if s.registry != nil {
		targets = s.registry.GetAllTargets()
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].ID < targets[j].ID })
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(targets)
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	// The server's WriteTimeout would otherwise cut the stream after 30s.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	sub := s.hub.Subscribe()
	defer s.hub.Unsubscribe(sub)

	initialSnap := s.detector.GetSnapshot()
	initMsg, _ := json.Marshal(map[string]any{
		"kind":     "snapshot",
		"snapshot": initialSnap,
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", initMsg)
	flusher.Flush()

	heartbeatTicker := time.NewTicker(15 * time.Second)
	defer heartbeatTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.Done():
			// The hub dropped us for falling behind. Ending the response
			// makes the browser's EventSource reconnect with a fresh snapshot.
			return
		case <-heartbeatTicker.C:
			_, _ = fmt.Fprintf(w, ": heartbeat\n\n")
			flusher.Flush()
		case msg := <-sub.Channel():
			if e := msg.Event; e != nil && e.Kind == detector.EventKindOutage {
				event := *e
				endMS := time.Now().UnixMilli()
				if e.EndMS != nil {
					endMS = *e.EndMS
				}
				event.Maintenance, _ = s.storeReader.OverlapsMaintenance(r.Context(), e.StartMS, endMS)
				msg.Event = &event
			}
			data, err := json.Marshal(msg)
			if err == nil {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
				flusher.Flush()
			}
		}
	}
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	fromMS, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	toMS, _ := strconv.ParseInt(q.Get("to"), 10, 64)

	filter := store.EventFilter{
		FromMS:         fromMS,
		ToMS:           toMS,
		Kind:           q.Get("kind"),
		Classification: q.Get("classification"),
		Limit:          limit,
	}

	events, err := s.storeReader.QueryEvents(filter)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(events)
}

func (s *Server) handleIPFamilyEvents(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	events, err := s.storeReader.QuerySystemEvents(max(from, now.Add(-7*24*time.Hour).UnixMilli()), now.UnixMilli())
	if err != nil {
		http.Error(w, "Could not load IP family history", http.StatusInternalServerError)
		return
	}
	familyEvents := []netenv.SystemEvent{}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == netenv.SysEventIPFamilyDown || events[i].Kind == netenv.SysEventIPFamilyRecovered {
			familyEvents = append(familyEvents, events[i])
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, familyEvents)
}

func (s *Server) handleEventDetail(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimPrefix(r.URL.Path, "/api/events/")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid event id", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodPut {
		s.handleOutageNote(w, r, id)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD, PUT")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	detail, err := s.storeReader.QueryEventByID(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(detail)
}

func (s *Server) handleOutageNote(w http.ResponseWriter, r *http.Request, id int64) {
	var req struct {
		Note *string `json:"note"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || json.Unmarshal(body, &req) != nil || req.Note == nil {
		http.Error(w, "Expected a JSON note", http.StatusBadRequest)
		return
	}
	if len(utf16.Encode([]rune(*req.Note))) > 280 {
		http.Error(w, "Notes can be up to 280 characters", http.StatusBadRequest)
		return
	}
	note := strings.TrimSpace(*req.Note)
	switch s.storeWriter.UpdateOutageNote(r.Context(), id, note) {
	case nil:
		writeJSON(w, http.StatusOK, map[string]string{"note": note})
	case sql.ErrNoRows:
		http.Error(w, "Outage not found", http.StatusNotFound)
	default:
		http.Error(w, "Could not save note", http.StatusInternalServerError)
	}
}

func (s *Server) handleSamples(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fromMS, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	toMS, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	targetID, _ := strconv.Atoi(q.Get("target_id"))
	failedOnly := q.Get("failed_only") == "true"
	limit, _ := strconv.Atoi(q.Get("limit"))

	samples, err := s.storeReader.QuerySamplesRange(fromMS, toMS, targetID, failedOnly, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(samples)
}

func (s *Server) handleRollups(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fromMS, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	toMS, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	targetID, _ := strconv.Atoi(q.Get("target_id"))
	layer := q.Get("layer")

	rollups, err := s.storeReader.QueryRollups(fromMS, toMS, targetID, layer)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rollups)
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.scheduler.Pause()
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"paused"}`))
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.scheduler.Resume()
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"resumed"}`))
}

// handleProfileHistory returns the profile log for a period, and how much of the
// period each profile covered. The period defaults to the last seven days.
func (s *Server) handleProfileHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	now := time.Now().UTC()
	fromMS := now.AddDate(0, 0, -7).UnixMilli()
	toMS := now.UnixMilli()
	if v, err := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64); err == nil {
		fromMS = v
	}
	if v, err := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64); err == nil {
		toMS = v
	}

	profiles, err := s.storeReader.QueryProfiles(fromMS, toMS)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"from_ms":  fromMS,
		"to_ms":    toMS,
		"profiles": profiles,
		"usage":    store.SummarizeProfiles(profiles, fromMS, toMS),
	})
}

func (s *Server) handleExportISPReport(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	toMS := now.UnixMilli()
	fromMS := now.AddDate(0, 0, -7).UnixMilli()

	events, _ := s.storeReader.QueryEvents(store.EventFilter{
		FromMS: fromMS, ToMS: toMS, Limit: 1000, IncludeNotes: r.URL.Query().Get("notes") == "1",
	})
	stats, _ := s.storeReader.QueryStats(now)
	profiles, _ := s.storeReader.QueryProfiles(fromMS, toMS)
	usage := store.SummarizeProfiles(profiles, fromMS, toMS)

	meta := export.ExportMeta{
		FromMS:       fromMS,
		ToMS:         toMS,
		GeneratedAt:  time.Now().Local().Format(time.RFC3339),
		AppVersion:   s.version,
		NetworkLabel: s.netEnv.GetFingerprint(),
	}

	netInfo := s.netEnv.GetNetworkInfo()
	gwStr := "N/A"
	if netInfo.GatewayIP != nil {
		gwStr = netInfo.GatewayIP.String()
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", "attachment; filename=\"netscan-isp-evidence-report.txt\"")
	_ = export.GenerateISPReport(w, meta, events, stats, usage, gwStr, "Detected ISP Gateway")
}

// handleExportReport serves the printable report. The page is built in memory
// first, so a failure is a clean 500 and not half a document. It opens inline
// by default, so it can be printed to PDF; download=1 saves it as a file.
func (s *Server) handleExportReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	period, ok := report.ParsePeriod(r.URL.Query().Get("period"))
	if !ok {
		http.Error(w, "period must be 24h, 7d or 30d", http.StatusBadRequest)
		return
	}

	info := s.netEnv.GetNetworkInfo()
	net := report.Network{Interface: info.InterfaceName, ID: s.netEnv.GetFingerprint(), VPN: info.IsVPN}
	if info.GatewayIP != nil {
		net.GatewayIP = info.GatewayIP.String()
	}
	if s.registry != nil {
		if hop := s.registry.GetISPHop(); hop != nil {
			net.ISPHopIP = hop.Address
		}
	}

	var buf bytes.Buffer
	err := report.Generate(&buf, s.storeReader, report.Options{
		Period:       period,
		Location:     time.Local,
		Version:      s.version,
		Network:      net,
		IncludeNotes: r.URL.Query().Get("notes") == "1",
	})
	if err != nil {
		http.Error(w, "Could not build the report", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"netscan-report-%s.html\"", period))
	}
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleExportEventsCSV(w http.ResponseWriter, _ *http.Request) {
	now := time.Now().UTC()
	fromMS := now.AddDate(0, 0, -7).UnixMilli()

	events, _ := s.storeReader.QueryEvents(store.EventFilter{FromMS: fromMS, ToMS: now.UnixMilli(), Limit: 5000})
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"netscan-events-7d.csv\"")
	profiles, _ := s.storeReader.QueryProfiles(fromMS, now.UnixMilli())
	_ = export.ExportEventsCSV(w, events, profiles)
}

func (s *Server) handleExportSamplesCSV(w http.ResponseWriter, _ *http.Request) {
	now := time.Now().UTC()
	fromMS := now.Add(-6 * time.Hour).UnixMilli()

	samples, _ := s.storeReader.QuerySamplesRange(fromMS, now.UnixMilli(), 0, false, 5000)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"netscan-samples-6h.csv\"")
	_ = export.ExportSamplesCSV(w, samples)
}

func (s *Server) handleExportRollupsCSV(w http.ResponseWriter, _ *http.Request) {
	now := time.Now().UTC()
	fromMS := now.AddDate(0, 0, -7).UnixMilli()

	rollups, _ := s.storeReader.QueryRollups(fromMS, now.UnixMilli(), 0, "")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"netscan-rollups-7d.csv\"")
	_ = export.ExportRollupsCSV(w, rollups)
}

func (s *Server) handleExportRollupsJSON(w http.ResponseWriter, _ *http.Request) {
	now := time.Now().UTC()
	fromMS := now.AddDate(0, 0, -7).UnixMilli()

	rollups, _ := s.storeReader.QueryRollups(fromMS, now.UnixMilli(), 0, "")
	meta := export.ExportMeta{
		FromMS:      fromMS,
		ToMS:        now.UnixMilli(),
		GeneratedAt: time.Now().Local().Format(time.RFC3339),
		AppVersion:  s.version,
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=\"netscan-rollups-7d.json\"")
	_ = export.ExportJSON(w, meta, rollups)
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	s.lock.Lock()
	mgr := s.updaterMgr
	s.lock.Unlock()

	if mgr == nil {
		_ = json.NewEncoder(w).Encode(updater.StatusResponse{
			State:          updater.StateIdle,
			CurrentVersion: s.version,
		})
		return
	}

	_ = json.NewEncoder(w).Encode(mgr.Status())
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.lock.Lock()
	mgr := s.updaterMgr
	s.lock.Unlock()

	if mgr == nil {
		http.Error(w, "Updater not initialized", http.StatusBadRequest)
		return
	}

	_, _ = mgr.Check(r.Context())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(mgr.Status())
}

func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.lock.Lock()
	mgr := s.updaterMgr
	s.lock.Unlock()

	if mgr == nil {
		http.Error(w, "Updater not initialized", http.StatusBadRequest)
		return
	}

	go func() {
		_ = mgr.Apply(context.Background())
	}()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(mgr.Status())
}

func (s *Server) handleUpdateRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	s.lock.Lock()
	mgr := s.updaterMgr
	s.lock.Unlock()

	if mgr == nil {
		http.Error(w, "Updater not initialized", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "restarting"})

	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = mgr.Restart()
	}()
}
