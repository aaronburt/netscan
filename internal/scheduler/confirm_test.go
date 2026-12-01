package scheduler

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/config"
	"github.com/aaronburt/netscan/internal/probe"
)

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
