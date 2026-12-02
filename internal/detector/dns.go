package detector

import (
	"github.com/aaronburt/netscan/internal/config"
	"github.com/aaronburt/netscan/internal/probe"
)

type dnsCheck struct {
	resolver int
	name     string
}

type dnsResult struct {
	sentMS int64
	seq    uint64
	ok     bool
}

func (d *Detector) recordDNSResult(res probe.ProbeResult) {
	primary := d.profile.Targets.DNSQueryName
	alternate := config.AlternateDNSQueryName(primary)
	if alternate == "" || (res.Target.DNSQueryName != primary && res.Target.DNSQueryName != alternate) {
		return
	}
	if d.dnsResults == nil {
		d.dnsResults = make(map[dnsCheck]dnsResult)
	}
	key := dnsCheck{resolver: res.TargetID, name: res.Target.DNSQueryName}
	if previous, ok := d.dnsResults[key]; !ok || res.Seq >= previous.seq {
		d.dnsResults[key] = dnsResult{sentMS: res.SendTimeUTC, seq: res.Seq, ok: res.OK}
	}
}

func (d *Detector) evalDNSResults(cutoffMS int64) LayerStatus {
	var hasSuccess, hasFailure, differentResolvers, differentNames bool
	var firstFailure dnsCheck
	for check, result := range d.dnsResults {
		if result.sentMS < cutoffMS {
			delete(d.dnsResults, check)
			continue
		}
		if result.ok {
			hasSuccess = true
			continue
		}
		if !hasFailure {
			firstFailure = check
			hasFailure = true
		}
		differentResolvers = differentResolvers || check.resolver != firstFailure.resolver
		differentNames = differentNames || check.name != firstFailure.name
	}
	switch {
	case hasSuccess && hasFailure:
		return LayerStatusDegraded
	case hasSuccess:
		return LayerStatusUp
	case differentResolvers && differentNames:
		return LayerStatusDown
	case hasFailure:
		return LayerStatusSuspect
	default:
		return LayerStatusUnknown
	}
}
