package detector

import (
	"time"

	"github.com/aaronburt/netscan/internal/netenv"
	"github.com/aaronburt/netscan/internal/probe"
)

type ipFamilyChecks struct {
	network string
	checked time.Time
	status  probe.IPFamilies
}

func (d *Detector) ObserveIPFamilies(network string, checked time.Time, status probe.IPFamilies) []netenv.SystemEvent {
	d.lock.Lock()
	defer d.lock.Unlock()

	f := &d.ipFamilies
	if network != "" && f.network != "" && network != f.network {
		f.status = probe.IPFamilies{}
	}
	if network != "" {
		f.network = network
	}
	f.checked = checked
	var events []netenv.SystemEvent
	for _, change := range []struct {
		name     string
		previous *probe.IPFamilyStatus
		next     probe.IPFamilyStatus
	}{
		{"IPv4", &f.status.IPv4, status.IPv4},
		{"IPv6", &f.status.IPv6, status.IPv6},
	} {
		next := change.next
		if next == probe.IPFamilyUnavailable && (*change.previous == probe.IPFamilyUp || *change.previous == probe.IPFamilyDown) {
			next = probe.IPFamilyDown
		}
		if next != *change.previous {
			switch {
			case next == probe.IPFamilyDown:
				events = append(events, netenv.SystemEvent{
					Kind: netenv.SysEventIPFamilyDown, Timestamp: checked.UnixMilli(), Detail: change.name,
				})
			case next == probe.IPFamilyUp && *change.previous == probe.IPFamilyDown:
				events = append(events, netenv.SystemEvent{
					Kind: netenv.SysEventIPFamilyRecovered, Timestamp: checked.UnixMilli(), Detail: change.name,
				})
			}
		}
		*change.previous = next
	}
	if d.openEvent == nil && d.hasWorkingAlternative(checked) {
		d.clearFailTracking()
	}
	return events
}

func (d *Detector) familyStatus(now time.Time) probe.IPFamilies {
	if now.Sub(d.ipFamilies.checked) >= 2*probe.IPFamilyInterval {
		return probe.IPFamilies{}
	}
	return d.ipFamilies.status
}

func (d *Detector) hasWorkingAlternative(now time.Time) bool {
	status := d.familyStatus(now)
	return (status.IPv4 == probe.IPFamilyUp && status.IPv6 == probe.IPFamilyDown) ||
		(status.IPv6 == probe.IPFamilyUp && status.IPv4 != probe.IPFamilyUp)
}

func (d *Detector) waitingForIPFamilies(now time.Time) bool {
	status := d.familyStatus(now)
	if (status.IPv6 != probe.IPFamilyUp && status.IPv4 != probe.IPFamilyUp) ||
		status.IPv6 == probe.IPFamilyUnavailable || d.firstFailInDegraded == nil {
		return false
	}
	firstFailure := time.UnixMilli(d.firstFailInDegraded.SendTimeUTC)
	return d.ipFamilies.checked.Before(firstFailure) && now.Sub(firstFailure) < probe.IPFamilyInterval
}

func (d *Detector) ipFamilyState(now time.Time) State {
	status := d.familyStatus(now)
	partial := (status.IPv4 == probe.IPFamilyDown && status.IPv6 == probe.IPFamilyUp) ||
		(status.IPv6 == probe.IPFamilyDown && status.IPv4 == probe.IPFamilyUp)
	if d.state == StateHealthy && partial {
		return StateDegraded
	}
	return d.state
}
