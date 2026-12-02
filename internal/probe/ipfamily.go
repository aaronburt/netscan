package probe

import (
	"context"
	"net"
	"time"
)

const IPFamilyInterval = 5 * time.Second

type IPFamilyStatus string

const (
	IPFamilyUp          IPFamilyStatus = "up"
	IPFamilyDown        IPFamilyStatus = "down"
	IPFamilyUnavailable IPFamilyStatus = "unavailable"
)

type IPFamilies struct {
	IPv4 IPFamilyStatus `json:"ipv4,omitempty"`
	IPv6 IPFamilyStatus `json:"ipv6,omitempty"`
}

func CheckIPFamilies(ctx context.Context) IPFamilies {
	dialer := net.Dialer{Timeout: 1200 * time.Millisecond}
	ipv6 := make(chan IPFamilyStatus, 1)
	go func() {
		ipv6 <- checkIPFamily(ctx, dialer.DialContext, "6", "[2606:4700:4700::1111]:443", "[2001:4860:4860::8888]:443")
	}()
	ipv4 := checkIPFamily(ctx, dialer.DialContext, "4", "1.1.1.1:443", "8.8.8.8:443")
	return IPFamilies{IPv4: ipv4, IPv6: <-ipv6}
}

func checkIPFamily(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error), family string, targets ...string) IPFamilyStatus {
	status := IPFamilyUnavailable
	for _, addr := range targets {
		route, err := dial(ctx, "udp"+family, addr)
		if err != nil {
			continue
		}
		_ = route.Close()
		status = IPFamilyDown
		conn, err := dial(ctx, "tcp"+family, addr)
		if err == nil {
			_ = conn.Close()
			return IPFamilyUp
		}
	}
	return status
}
