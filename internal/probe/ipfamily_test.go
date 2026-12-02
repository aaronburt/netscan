package probe

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
)

func TestCheckIPFamily(t *testing.T) {
	for _, tc := range []struct {
		name      string
		family    string
		noRoute   bool
		working   string
		want      IPFamilyStatus
		wantCalls []string
	}{
		{"no IPv6 route", "6", true, "", IPFamilyUnavailable, []string{"udp6 first", "udp6 second"}},
		{"IPv6 fallback target", "6", false, "second", IPFamilyUp, []string{"udp6 first", "tcp6 first", "udp6 second", "tcp6 second"}},
		{"IPv4 reachable", "4", false, "first", IPFamilyUp, []string{"udp4 first", "tcp4 first"}},
		{"both IPv4 targets fail", "4", false, "", IPFamilyDown, []string{"udp4 first", "tcp4 first", "udp4 second", "tcp4 second"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			dial := func(_ context.Context, network, addr string) (net.Conn, error) {
				calls = append(calls, network+" "+addr)
				if tc.noRoute || (network == "tcp"+tc.family && addr != tc.working) {
					return nil, errors.New("connection failed")
				}
				local, remote := net.Pipe()
				_ = remote.Close()
				return local, nil
			}
			got := checkIPFamily(context.Background(), dial, tc.family, "first", "second")
			if got != tc.want || !slices.Equal(calls, tc.wantCalls) {
				t.Fatalf("got %q via %v, want %q via %v", got, calls, tc.want, tc.wantCalls)
			}
		})
	}
}
