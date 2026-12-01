package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aaronburt/netscan/internal/config"
	"github.com/aaronburt/netscan/internal/health"
)

func runHealthcheck(configPath string, out io.Writer) int {
	cfg, _ := config.LoadConfig(configPath)
	if !cfg.HTTP.Enabled {
		fmt.Fprintln(out, "dashboard is turned off, so there is no health endpoint to ask")
		return 0
	}
	port := cfg.HTTP.Port
	if data, err := os.ReadFile(config.PortPath()); err == nil {
		if p, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && p > 0 {
			port = p
		}
	}
	return checkHealth(fmt.Sprintf("http://127.0.0.1:%d/healthz", port), out)
}

func checkHealth(url string, out io.Writer) int {
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintf(out, "unhealthy: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	var rep health.Report
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&rep); err != nil || rep.App != "netscan" {
		fmt.Fprintf(out, "unhealthy: unexpected answer from %s (status %d)\n", url, resp.StatusCode)
		return 1
	}
	if resp.StatusCode != http.StatusOK || !rep.Healthy() {
		for _, c := range rep.Checks {
			if !c.OK {
				fmt.Fprintf(out, "unhealthy: %s: %s\n", c.Name, c.Detail)
			}
		}
		return 1
	}
	fmt.Fprintln(out, "ok")
	return 0
}
