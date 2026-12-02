package scheduler

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/aaronburt/netscan/internal/config"
	"github.com/aaronburt/netscan/internal/probe"
)

func TestDNSConfirmationChangesResolverAndQueryName(t *testing.T) {
	prof := config.Standard()
	questions := make(chan string, 4)
	startResolver := func(want string, accept bool) string {
		t.Helper()
		conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan struct{})
		srv := &dns.Server{
			PacketConn: conn,
			NotifyStartedFunc: func() {
				close(started)
			},
			Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
				question := req.Question[0].Name
				questions <- question
				msg := new(dns.Msg).SetReply(req)
				if question == want && accept {
					msg.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: question, Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.IPv4(192, 0, 2, 1)}}
				} else {
					msg.Rcode = dns.RcodeServerFailure
				}
				_ = w.WriteMsg(msg)
			}),
		}
		go func() { _ = srv.ActivateAndServe() }()
		<-started
		t.Cleanup(func() { _ = srv.Shutdown() })
		return conn.LocalAddr().String()
	}
	prof.Targets.DNS = []string{startResolver("www.google.com.", false), startResolver("microsoft.com.", true)}
	reg := probe.NewTargetRegistry(prof)
	out := make(chan probe.ProbeResult, 4)
	s := NewScheduler(prof, reg, out, "test", nil)
	planned := s.planTick(false, time.Second).dns
	s.run(t.Context(), planned[0], false, false)

	got := collect(out, 2, 3*time.Second)
	if len(got) != 2 || got[0].OK || !got[1].OK || got[0].TargetID == got[1].TargetID || got[1].Flags&probe.FlagConfirm == 0 {
		t.Fatalf("want one primary failure followed by a successful alternate lookup, got %+v", got)
	}
	if first, second := <-questions, <-questions; first != "www.google.com." || second != "microsoft.com." {
		t.Fatalf("got questions %q and %q", first, second)
	}
}

func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func TestFailedProbeIsConfirmedWithFlag(t *testing.T) {
	prof := config.Standard()
	prof.Targets.WANTCP = []string{closedPort(t), closedPort(t)}
	prof.TimeoutsMS.TCP = 300
	reg := probe.NewTargetRegistry(prof)
	out := make(chan probe.ProbeResult, 10)
	s := NewScheduler(prof, reg, out, "test", nil)

	targets := s.layerTargets(probe.LayerWANTCP)
	if len(targets) != 2 {
		t.Fatalf("want 2 tcp targets, got %d", len(targets))
	}
	s.run(context.Background(), targets[0], false, false)

	first := <-out
	if first.OK || first.Flags&probe.FlagConfirm != 0 {
		t.Fatalf("first probe should fail without the confirm flag: %+v", first)
	}
	select {
	case second := <-out:
		if second.TargetID != targets[1].ID || second.Flags&probe.FlagConfirm == 0 {
			t.Fatalf("follow-up should hit the other target with the confirm flag: %+v", second)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no follow-up probe")
	}
}
