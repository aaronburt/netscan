package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckHealth(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   int
	}{
		{"healthy", 200, `{"app":"netscan","status":"ok","checks":[]}`, 0},
		{"unhealthy", 503, `{"app":"netscan","status":"unhealthy","checks":[{"name":"probes","ok":false,"detail":"stale"}]}`, 1},
		{"old version", 200, `{"app":"netscan"}`, 1},
		{"not netscan", 200, `{"app":"other","status":"ok"}`, 1},
		{"garbage", 200, `nope`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			if got := checkHealth(srv.URL, io.Discard); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
	if got := checkHealth("http://127.0.0.1:1/healthz", io.Discard); got != 1 {
		t.Fatalf("unreachable, got %d", got)
	}
}
