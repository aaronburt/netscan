package detector_test

import (
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/detector"
	"github.com/aaronburt/netscan/internal/netenv"
	"github.com/aaronburt/netscan/internal/probe"
)

func TestIPFamilyChanges(t *testing.T) {
	clock := &MockClock{curr: time.Now()}
	d, _ := setupDetector(clock)
	ipv4Only := probe.IPFamilies{IPv4: probe.IPFamilyUp, IPv6: probe.IPFamilyUnavailable}
	dualStack := probe.IPFamilies{IPv4: probe.IPFamilyUp, IPv6: probe.IPFamilyUp}
	if events := d.ObserveIPFamilies("home", clock.Now(), ipv4Only); len(events) != 0 {
		t.Fatalf("initially unavailable family created an event: %v", events)
	}
	d.ObserveIPFamilies("home", clock.Now(), dualStack)
	clock.Advance(time.Second)
	events := d.ObserveIPFamilies("home", clock.Now(), ipv4Only)
	if len(events) != 1 || events[0].Kind != netenv.SysEventIPFamilyDown || events[0].Detail != "IPv6" {
		t.Fatalf("expected IPv6 route loss, got %v", events)
	}
	if snap := d.GetSnapshot(); snap.State != detector.StateDegraded || snap.IPFamilies.IPv6 != probe.IPFamilyDown {
		t.Fatalf("expected degraded with IPv6 down, got %s (%v)", snap.State, snap.IPFamilies)
	}
	if events := d.ObserveIPFamilies("home", clock.Now(), ipv4Only); len(events) != 0 {
		t.Fatalf("unchanged family status created another event: %v", events)
	}
	clock.Advance(time.Second)
	events = d.ObserveIPFamilies("home", clock.Now(), dualStack)
	if len(events) != 1 || events[0].Kind != netenv.SysEventIPFamilyRecovered || events[0].Detail != "IPv6" {
		t.Fatalf("expected IPv6 recovery, got %v", events)
	}
	d.ObserveIPFamilies("away", clock.Now(), ipv4Only)
	if got := d.GetSnapshot().IPFamilies; got != ipv4Only {
		t.Fatalf("carried family availability to another network: %v", got)
	}
	clock.Advance(2 * probe.IPFamilyInterval)
	if got := d.GetSnapshot().IPFamilies; got != (probe.IPFamilies{}) {
		t.Fatalf("stale family checks still displayed: %v", got)
	}
}

func TestWorkingIPFamilyPreventsFalseOutage(t *testing.T) {
	clock := &MockClock{curr: time.Now()}
	d, _ := setupDetector(clock)
	d.ObserveIPFamilies("home", clock.Now(), probe.IPFamilies{IPv4: probe.IPFamilyUp, IPv6: probe.IPFamilyUp})
	sendTick(d, clock, true, true, true)

	clock.Advance(time.Second)
	if event, _ := sendTick(d, clock, false, false, true); event != nil {
		t.Fatalf("created an outage before checking the available families: %v", event)
	}
	clock.Advance(time.Second)
	ipv6Only := probe.IPFamilies{IPv4: probe.IPFamilyDown, IPv6: probe.IPFamilyUp}
	d.ObserveIPFamilies("home", clock.Now(), ipv6Only)
	for i := 0; i < 4; i++ {
		clock.Advance(time.Second)
		if event, _ := sendTick(d, clock, false, false, true); event != nil {
			t.Fatalf("created an outage or blip while IPv6 was working: %v", event)
		}
	}
	if snap := d.GetSnapshot(); snap.State != detector.StateDegraded || snap.OpenEvent != nil {
		t.Fatalf("expected degraded without an outage, got %s", snap.State)
	}

	clock.Advance(time.Second)
	d.ObserveIPFamilies("home", clock.Now(), probe.IPFamilies{IPv4: probe.IPFamilyDown, IPv6: probe.IPFamilyDown})
	event, _ := sendTick(d, clock, false, false, true)
	if event == nil || event.Kind != detector.EventKindOutage {
		t.Fatalf("expected outage with both families down, got %v", event)
	}

	clock.Advance(time.Second)
	d.ObserveIPFamilies("home", clock.Now(), ipv6Only)
	var closed *detector.Event
	for i := 0; i < 3; i++ {
		clock.Advance(time.Second)
		_, closed = sendTick(d, clock, false, false, true)
	}
	if closed == nil || closed.ID != event.ID || d.GetSnapshot().State != detector.StateDegraded {
		t.Fatalf("expected the full outage to end when IPv6 recovered, got %v", closed)
	}
}
