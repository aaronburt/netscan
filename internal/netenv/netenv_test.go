package netenv

import (
	"net"
	"testing"

	"github.com/aaronburt/netscan/internal/platform"
)

func TestHopReply(t *testing.T) {
	cases := []struct {
		name string
		res  platform.EchoResult
		want string
	}{
		{"ttl expired from a router", platform.EchoResult{TTLExpired: true, Reached: true, ReplyIP: net.ParseIP("81.2.69.1")}, "81.2.69.1"},
		{"echo reply", platform.EchoResult{OK: true, Reached: true, ReplyIP: net.ParseIP("1.1.1.1")}, "1.1.1.1"},
		{"timeout with zero address", platform.EchoResult{ReplyIP: net.IPv4zero, ErrorMessage: "timeout"}, ""},
		{"ttl expired but zero address", platform.EchoResult{TTLExpired: true, ReplyIP: net.IPv4(0, 0, 0, 0)}, ""},
		{"unreachable", platform.EchoResult{ReplyIP: net.ParseIP("81.2.69.1"), ErrorMessage: "unreachable"}, ""},
		{"no address", platform.EchoResult{TTLExpired: true}, ""},
		{"multicast", platform.EchoResult{TTLExpired: true, ReplyIP: net.ParseIP("224.0.0.1")}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ip, ok := hopReply(tc.res)
			if tc.want == "" {
				if ok {
					t.Fatalf("want no hop, got %v", ip)
				}
				return
			}
			if !ok || ip.String() != tc.want {
				t.Fatalf("want %s, got %v %v", tc.want, ip, ok)
			}
		})
	}
}
