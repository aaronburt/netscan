package detector

import (
	"encoding/json"
	"math"
	"sync"
	"time"

	"github.com/aaronburt/netscan/internal/config"
	"github.com/aaronburt/netscan/internal/netenv"
	"github.com/aaronburt/netscan/internal/probe"
)

type Detector struct {
	lock           sync.Mutex
	cfg            config.Config
	profile        config.Profile
	clock          Clock
	latencyTracker *LatencyTracker
	ipFamilies     ipFamilyChecks

	state        State
	fastMode     bool
	fastHealthyS int
	outageS      int

	consecAllUP    int
	lastGoodSample map[probe.Layer]time.Time

	layerStatuses map[probe.Layer]LayerStatus
	latestResults map[int]probe.ProbeResult
	dnsResults    map[dnsCheck]dnsResult
	history120s   []probe.ProbeResult
	singleHist    map[int][]probe.ProbeResult

	openEvent    *Event
	openEventID  int64
	nextEventID  int64
	lastEvent    *Event
	activeLayers int

	firstFailInDegraded *probe.ProbeResult
	lastFailInDegraded  *probe.ProbeResult
	anyFailInDegraded   bool
	failedMask          int

	postResumeUntil time.Time
	isVPN           bool
	networkID       int64
	profileID       int64
	ssid            string
	gatewayIP       string
	ispHopIP        string

	// After a profile switch, layers have no results until the new plan has
	// probed them.
	settling    bool
	settleUntil time.Time

	onFastModeChange func(fast bool)
}

func NewDetector(cfg config.Config, profile config.Profile, clock Clock, onFastModeChange func(bool)) *Detector {
	if clock == nil {
		clock = RealClock{}
	}
	return &Detector{
		cfg:              cfg,
		profile:          profile,
		clock:            clock,
		latencyTracker:   NewLatencyTracker(cfg.Latency),
		state:            StateHealthy,
		layerStatuses:    make(map[probe.Layer]LayerStatus),
		latestResults:    make(map[int]probe.ProbeResult),
		singleHist:       make(map[int][]probe.ProbeResult),
		lastGoodSample:   make(map[probe.Layer]time.Time),
		nextEventID:      1,
		onFastModeChange: onFastModeChange,
	}
}

// Apply switches to a new polling profile while running. The windows that
// decide what counts as fresh come from the profile, so they change with it.
//
// Per-host history and the failure tracking belong to the old plan's hosts
// and rates, so they are cleared. State, fast mode and any open event are
// kept: a switch is not an outage ending. Layers have no results until the
// new plan probes them, so the detector holds its state while a switch
// settles rather than reading those empty layers as recovery.
//
// profileID is the profile_log row the new profile is recorded under. When it
// differs from the current one, an open event is flagged as spanning the switch;
// it keeps the profile it started under.
func (d *Detector) Apply(profile config.Profile, profileID int64) {
	d.lock.Lock()
	defer d.lock.Unlock()

	d.profile = profile
	if profileID != d.profileID {
		d.profileID = profileID
		if d.openEvent != nil {
			d.openEvent.Flags |= EventFlagProfileChanged
		}
	}
	d.latestResults = make(map[int]probe.ProbeResult)
	clear(d.dnsResults)
	d.singleHist = make(map[int][]probe.ProbeResult)
	d.layerStatuses = make(map[probe.Layer]LayerStatus)
	d.clearFailTracking()
	d.consecAllUP = 0

	if d.state != StateHealthy {
		d.settling = true
		d.settleUntil = d.clock.Now().Add(d.settleFor())
	}
}

// settleFor is how long after a switch to wait for every layer to be probed
// on the new plan before giving up and trusting what is there: the slowest
// layer's window.
func (d *Detector) settleFor() time.Duration {
	longest := time.Duration(0)
	for _, l := range []probe.Layer{probe.LayerWANTCP, probe.LayerDNS, probe.LayerHTTP} {
		if f := d.freshness(l); f > longest {
			longest = f
		}
	}
	return longest
}

// layerConfigured reports whether the profile probes a layer at all.
func (d *Detector) layerConfigured(l probe.Layer) bool {
	t := d.profile.Targets
	switch l {
	case probe.LayerWANTCP:
		return len(t.WANTCP) > 0
	case probe.LayerDNS:
		return len(t.DNS) > 0
	case probe.LayerHTTP:
		return len(t.HTTP) > 0
	}
	return true
}

// stillSettling reports whether a switch is waiting on the new plan to probe
// each layer once. It ends when every probed layer has a result or the wait
// runs out.
func (d *Detector) stillSettling(now time.Time) bool {
	if !d.settling {
		return false
	}
	if now.After(d.settleUntil) {
		d.settling = false
		return false
	}
	for _, l := range []probe.Layer{probe.LayerWANTCP, probe.LayerDNS, probe.LayerHTTP} {
		if d.layerConfigured(l) && d.layerStatuses[l] == LayerStatusUnknown {
			return true
		}
	}
	d.settling = false
	return false
}

func (d *Detector) SetNetworkContext(networkID int64, isVPN bool, gwIP, ispHop, ssid string) {
	d.lock.Lock()
	defer d.lock.Unlock()
	d.networkID = networkID
	d.isVPN = isVPN
	d.gatewayIP = gwIP
	d.ispHopIP = ispHop
	d.ssid = ssid
}

// SetNextEventID makes new events continue numbering after the ones already
// stored, so a restart doesn't overwrite earlier events that share an id.
func (d *Detector) SetNextEventID(next int64) {
	d.lock.Lock()
	defer d.lock.Unlock()
	if next > d.nextEventID {
		d.nextEventID = next
	}
}

// SetProfileID sets the profile_log row that new events are stamped with, for
// the profile the monitor starts on. Later switches set it through Apply.
func (d *Detector) SetProfileID(id int64) {
	d.lock.Lock()
	defer d.lock.Unlock()
	d.profileID = id
}

// CloseForShutdown ends any open event as interrupted, so it isn't left
// without an end time when the app exits. It returns the closed event.
func (d *Detector) CloseForShutdown() *Event {
	d.lock.Lock()
	defer d.lock.Unlock()
	return d.closeOpenEvent(d.clock.Now(), true).Clone()
}

func (d *Detector) Reset() {
	d.lock.Lock()
	defer d.lock.Unlock()

	d.state = StateHealthy
	d.fastMode = false
	d.consecAllUP = 0
	d.openEvent = nil
	d.lastEvent = nil
	d.history120s = nil
	clear(d.dnsResults)
	d.singleHist = make(map[int][]probe.ProbeResult)
	d.clearFailTracking()
	d.latencyTracker.Reset()
	if d.onFastModeChange != nil {
		d.onFastModeChange(false)
	}
}

func (d *Detector) ProcessSystemEvent(evt netenv.SystemEvent) (*Event, *Event) {
	d.lock.Lock()
	defer d.lock.Unlock()

	now := d.clock.Now()

	switch evt.Kind {
	case netenv.SysEventSuspend:
		d.state = StateSuspended
		d.ipFamilies.checked = time.Time{}
		clear(d.dnsResults)
		if d.openEvent != nil {
			closed := d.closeOpenEvent(now, true)
			return nil, closed.Clone()
		}
	case netenv.SysEventResume:
		d.state = StateHealthy
		d.clearFailTracking()
		d.postResumeUntil = now.Add(time.Duration(d.cfg.PostResumeGraceS) * time.Second)
		d.history120s = nil
	case netenv.SysEventNetworkChange, netenv.SysEventGatewayChange:
		d.latencyTracker.Reset()
		clear(d.dnsResults)
	}
	return nil, nil
}

func (d *Detector) ProcessProbe(res probe.ProbeResult) (probe.ProbeResult, *Event, *Event) {
	d.lock.Lock()
	defer d.lock.Unlock()

	now := d.clock.Now()

	isLatency, isSpike, rebaselined := false, false, false
	if res.Reached && res.OK {
		isLatency, isSpike, rebaselined = d.latencyTracker.Record(res.TargetID, res.RTTUS, now)
	}

	if isLatency {
		res.Flags |= probe.FlagLatency
	}
	if isSpike {
		res.Flags |= probe.FlagSpike
	}
	if now.Before(d.postResumeUntil) {
		res.Flags |= probe.FlagPostResume
	}
	if d.isVPN {
		res.Flags |= probe.FlagVPN
	}
	if d.fastMode {
		res.Flags |= probe.FlagFastMode
	}

	d.latestResults[res.TargetID] = res
	if res.Target.Layer == probe.LayerDNS && res.Target.DNSQueryName != "" {
		d.recordDNSResult(res)
	}
	d.singleHist[res.TargetID] = append(d.singleHist[res.TargetID], res)
	if len(d.singleHist[res.TargetID]) > 3 {
		d.singleHist[res.TargetID] = d.singleHist[res.TargetID][len(d.singleHist[res.TargetID])-3:]
	}

	cutoff120s := now.Add(-120 * time.Second)
	valid120s := d.history120s[:0]
	for _, h := range d.history120s {
		if time.UnixMilli(h.SendTimeUTC).After(cutoff120s) {
			valid120s = append(valid120s, h)
		}
	}
	d.history120s = append(valid120s, res)

	if res.OK {
		d.lastGoodSample[res.Target.Layer] = now
	} else if res.Target.Layer != probe.LayerISPHop {
		if d.firstFailInDegraded == nil {
			d.firstFailInDegraded = &res
		}
		d.lastFailInDegraded = &res
		d.anyFailInDegraded = true
		d.failedMask |= layerMask(res.Target.Layer)
	}

	d.evaluateLayers(now)
	created, closed := d.transitionOnProbe(now, isLatency || rebaselined)

	return res, created.Clone(), closed.Clone()
}

func (d *Detector) Tick(now time.Time) (*Event, *Event) {
	d.lock.Lock()
	defer d.lock.Unlock()

	d.evaluateLayers(now)
	created, closed := d.transitionOnTick(now)
	return created.Clone(), closed.Clone()
}

// freshness is how old a result can be and still count.
//
// The ping layers are probed every tick, so three ticks is plenty.
//
// TCP, DNS and HTTP are probed less often, on a period of their own, and a
// probe that fails by timing out is already as old as its timeout when it
// arrives (results are stamped with the time they were sent). The window
// covers a failed probe being confirmed by a second one: first probe, its
// timeout, the confirming probe, and its timeout. It also has to reach the
// next probe of the layer, or a slow layer would drop back to Unknown between
// probes and a slow profile could not hold an outage open. So it is the
// longer of the two. It stays that wide in fast mode too, so that going to
// fast mode on the first failure doesn't throw that failure away before the
// confirmation arrives.
func (d *Detector) freshness(layer probe.Layer) time.Duration {
	iv := d.profile.Intervals
	ms := time.Millisecond
	var periodMS, timeoutMS int
	switch layer {
	case probe.LayerWANTCP:
		periodMS, timeoutMS = iv.WANTCPMS, d.profile.TimeoutsMS.TCP
	case probe.LayerDNS:
		periodMS, timeoutMS = iv.DNSMS, d.profile.TimeoutsMS.DNS
	case probe.LayerHTTP:
		periodMS, timeoutMS = iv.HTTPMS, d.profile.TimeoutsMS.HTTP
	case probe.LayerISPHop:
		tick := max(iv.NormalMS, iv.ISPHopMS)
		if d.fastMode {
			tick = iv.FastMS
		}
		return 3 * time.Duration(tick) * ms
	default:
		tick := iv.NormalMS
		if d.fastMode {
			tick = iv.FastMS
		}
		return 3 * time.Duration(tick) * ms
	}
	window := 3*iv.NormalMS + 2*timeoutMS
	return time.Duration(max(window, periodMS+timeoutMS)) * ms
}

// minEvidence is how many fresh results a layer needs before it can be
// called down. Normal mode only probes one target of a slow layer at a time,
// so a single failure is never enough: it makes the layer suspect, and the
// scheduler's confirming probe settles it. A layer with only one configured
// target can't have a second opinion.
func (d *Detector) minEvidence(layer probe.Layer) int {
	var configured int
	switch layer {
	case probe.LayerWANICMP:
		configured = len(d.profile.Targets.WANICMP)
	case probe.LayerWANTCP:
		configured = len(d.profile.Targets.WANTCP)
	case probe.LayerDNS:
		configured = len(d.profile.Targets.DNS)
	case probe.LayerHTTP:
		configured = len(d.profile.Targets.HTTP)
	}
	return max(1, min(2, configured))
}

func (d *Detector) evaluateLayers(now time.Time) {
	d.layerStatuses[probe.LayerGateway] = d.evalSingleTargetLayer(probe.GatewayTargetID, d.freshness(probe.LayerGateway), now)
	d.layerStatuses[probe.LayerISPHop] = d.evalSingleTargetLayer(probe.ISPHopTargetID, d.freshness(probe.LayerISPHop), now)

	for _, layer := range []probe.Layer{probe.LayerWANICMP, probe.LayerWANTCP, probe.LayerDNS, probe.LayerHTTP} {
		d.layerStatuses[layer] = d.evalMultiTargetLayer(layer, d.freshness(layer), now)
	}
}

func (d *Detector) evalSingleTargetLayer(targetID int, maxAge time.Duration, now time.Time) LayerStatus {
	hist, ok := d.singleHist[targetID]
	if !ok || len(hist) == 0 {
		return LayerStatusUnknown
	}
	latest := hist[len(hist)-1]
	if now.Sub(time.UnixMilli(latest.SendTimeUTC)) > maxAge {
		return LayerStatusUnknown
	}

	if latest.OK {
		return LayerStatusUp
	}

	if len(hist) >= 2 && !hist[len(hist)-2].OK {
		return LayerStatusDown
	}

	return LayerStatusSuspect
}

// evalMultiTargetLayer looks at the latest result of every target in the
// layer, however many the config defines.
func (d *Detector) evalMultiTargetLayer(layer probe.Layer, maxAge time.Duration, now time.Time) LayerStatus {
	if layer == probe.LayerDNS && len(d.dnsResults) != 0 {
		if status := d.evalDNSResults(now.Add(-maxAge).UnixMilli()); status != LayerStatusUnknown {
			return status
		}
	}
	activeCount := 0
	failCount := 0

	for _, res := range d.latestResults {
		if res.Target.Layer != layer || res.Target.DNSQueryName != "" {
			continue
		}
		if now.Sub(time.UnixMilli(res.SendTimeUTC)) > maxAge {
			continue
		}
		activeCount++
		if !res.OK {
			failCount++
		}
	}

	if activeCount == 0 {
		return LayerStatusUnknown
	}
	if failCount == 0 {
		return LayerStatusUp
	}
	if activeCount >= d.minEvidence(layer) && failCount > activeCount/2 {
		return LayerStatusDown
	}
	return LayerStatusSuspect
}

const minDownVotes = 2

func (d *Detector) downVotes() int {
	votes := 0
	for _, l := range []probe.Layer{probe.LayerWANTCP, probe.LayerDNS, probe.LayerHTTP} {
		if d.layerStatuses[l] == LayerStatusDown {
			votes++
		}
	}
	return votes
}

func (d *Detector) isAnyLayerDown(now time.Time) bool {
	if d.hasWorkingAlternative(now) || d.waitingForIPFamilies(now) {
		return false
	}
	if d.layerStatuses[probe.LayerGateway] == LayerStatusDown {
		return true
	}
	return d.downVotes() >= minDownVotes
}

func (d *Detector) isAnyLayerSuspect() bool {
	for l, st := range d.layerStatuses {
		if l == probe.LayerISPHop {
			continue
		}
		if st == LayerStatusSuspect || st == LayerStatusDown {
			return true
		}
	}
	return false
}

func (d *Detector) isAllLayersUP() bool {
	for l, st := range d.layerStatuses {
		if l == probe.LayerISPHop {
			continue
		}
		if st != LayerStatusUp && st != LayerStatusUnknown && st != LayerStatusDegraded {
			return false
		}
	}
	return true
}

func (d *Detector) transitionOnProbe(now time.Time, hasLatency bool) (*Event, *Event) {
	anyDown := d.isAnyLayerDown(now)
	anySuspect := (d.isAnyLayerSuspect() && !d.hasWorkingAlternative(now)) || hasLatency

	switch d.state {
	case StateHealthy:
		if anyDown {
			d.switchFastMode(true)
			d.state = StateOutage
			d.consecAllUP = 0
			return d.openNewEvent(EventKindOutage, now), nil
		}
		if anySuspect {
			d.switchFastMode(true)
			d.state = StateDegraded
			d.consecAllUP = 0
			// Keep the failure that triggered this; the trackers were
			// cleared when we last became healthy.
		}
	case StateDegraded:
		if anyDown {
			d.state = StateOutage
			d.consecAllUP = 0
			return d.openNewEvent(EventKindOutage, now), nil
		}
	case StateOutage:
		d.updateActiveLayersBitmask()
		if !anyDown {
			d.state = StateRecovering
			d.consecAllUP = 0
		}
	case StateRecovering:
		d.updateActiveLayersBitmask()
		if anyDown {
			d.state = StateOutage
			d.consecAllUP = 0
		}
	case StateSuspended:
		if anyDown {
			d.switchFastMode(true)
			d.state = StateOutage
			d.consecAllUP = 0
			return d.openNewEvent(EventKindOutage, now), nil
		}
	}
	return nil, nil
}

func (d *Detector) transitionOnTick(now time.Time) (*Event, *Event) {
	// Right after a profile switch a layer with no result says nothing, so
	// hold the state until each probed layer has one.
	if d.stillSettling(now) {
		return nil, nil
	}

	alternative := d.hasWorkingAlternative(now)
	allUP := d.isAllLayersUP() || alternative
	anyDown := d.isAnyLayerDown(now)

	if allUP {
		d.consecAllUP++
	} else {
		d.consecAllUP = 0
	}

	switch d.state {
	case StateDegraded:
		if anyDown {
			d.state = StateOutage
			d.consecAllUP = 0
			return d.openNewEvent(EventKindOutage, now), nil
		}
		if d.consecAllUP >= 3 {
			d.state = StateHealthy
			d.switchFastMode(false)
			var created *Event
			if d.anyFailInDegraded && !alternative {
				created = d.createBlipEvent(now)
			}
			d.clearFailTracking()
			return created, nil
		}
	case StateOutage:
		d.updateActiveLayersBitmask()
		if !anyDown {
			d.state = StateRecovering
			d.consecAllUP = 0
		}
	case StateRecovering:
		d.updateActiveLayersBitmask()
		if anyDown {
			d.state = StateOutage
			d.consecAllUP = 0
		} else if d.consecAllUP >= 3 {
			d.state = StateHealthy
			d.switchFastMode(false)
			closed := d.closeOpenEvent(now, false)
			d.clearFailTracking()
			return nil, closed
		}
	case StateSuspended:
		if anyDown {
			d.switchFastMode(true)
			d.state = StateOutage
			d.consecAllUP = 0
			return d.openNewEvent(EventKindOutage, now), nil
		} else if d.consecAllUP >= 3 {
			d.state = StateHealthy
			d.switchFastMode(false)
			d.clearFailTracking()
		}
	}

	return nil, nil
}

// clearFailTracking forgets failures from the last episode so the next one
// starts fresh.
func (d *Detector) clearFailTracking() {
	d.firstFailInDegraded = nil
	d.lastFailInDegraded = nil
	d.anyFailInDegraded = false
	d.failedMask = 0
}

// layerMask is the event bitmask bit for a probe layer.
func layerMask(l probe.Layer) int {
	switch l {
	case probe.LayerGateway:
		return LayerMaskGateway
	case probe.LayerISPHop:
		return LayerMaskISPEdge
	case probe.LayerWANICMP:
		return LayerMaskWANICMP
	case probe.LayerWANTCP:
		return LayerMaskWANTCP
	case probe.LayerDNS:
		return LayerMaskDNS
	case probe.LayerHTTP:
		return LayerMaskHTTP
	}
	return 0
}

func (d *Detector) switchFastMode(fast bool) {
	if d.fastMode != fast {
		d.fastMode = fast
		if d.onFastModeChange != nil {
			d.onFastModeChange(fast)
		}
	}
}

func (d *Detector) updateActiveLayersBitmask() {
	if d.layerStatuses[probe.LayerGateway] == LayerStatusDown {
		d.activeLayers |= LayerMaskGateway
	}
	if d.layerStatuses[probe.LayerISPHop] == LayerStatusDown {
		d.activeLayers |= LayerMaskISPEdge
	}
	if d.layerStatuses[probe.LayerWANICMP] == LayerStatusDown {
		d.activeLayers |= LayerMaskWANICMP
	}
	if d.layerStatuses[probe.LayerWANTCP] == LayerStatusDown {
		d.activeLayers |= LayerMaskWANTCP
	}
	if d.layerStatuses[probe.LayerDNS] == LayerStatusDown {
		d.activeLayers |= LayerMaskDNS
	}
	if d.layerStatuses[probe.LayerHTTP] == LayerStatusDown {
		d.activeLayers |= LayerMaskHTTP
	}
}

func (d *Detector) classify() Classification {
	return classifyMask(d.activeLayers)
}

func classifyMask(layers int) Classification {
	if (layers & LayerMaskLink) != 0 {
		return ClassLinkDown
	}
	if (layers & LayerMaskGateway) != 0 {
		return ClassGateway
	}
	if (layers&LayerMaskWANICMP) != 0 && (layers&LayerMaskWANTCP) != 0 {
		if (layers & LayerMaskISPEdge) != 0 {
			return ClassISPEdge
		}
		return ClassWAN
	}
	if (layers&LayerMaskWANICMP) != 0 && (layers&LayerMaskWANTCP) == 0 {
		return ClassICMPFiltered
	}
	if (layers & LayerMaskDNS) != 0 {
		return ClassDNSAll
	}
	if (layers & LayerMaskHTTP) != 0 {
		return ClassHTTP
	}
	return ClassWAN
}

func (d *Detector) openNewEvent(kind EventKind, now time.Time) *Event {
	id := d.nextEventID
	d.nextEventID++
	d.activeLayers = 0
	d.updateActiveLayersBitmask()

	startMS := now.UnixMilli()
	startUncertMS := int64(1000)

	if d.firstFailInDegraded != nil {
		startMS = d.firstFailInDegraded.SendTimeUTC
		goodTime, ok := d.lastGoodSample[d.firstFailInDegraded.Target.Layer]
		if ok && !goodTime.IsZero() {
			diff := startMS - goodTime.UnixMilli()
			if diff > 0 {
				startUncertMS = diff
			}
		}
	}

	flags := 0
	if now.Before(d.postResumeUntil) {
		flags |= EventFlagPostResume
	}
	if d.isVPN {
		flags |= EventFlagVPN
	}

	ctxMap := map[string]string{
		"gateway": d.gatewayIP,
		"isp_hop": d.ispHopIP,
		"ssid":    d.ssid,
	}
	ctxBytes, _ := json.Marshal(ctxMap)

	evt := &Event{
		ID:             id,
		Kind:           kind,
		Classification: d.classify(),
		NetworkID:      d.networkID,
		StartMS:        startMS,
		StartUncertMS:  startUncertMS,
		LayersDown:     d.activeLayers,
		Flags:          flags,
		ContextJSON:    string(ctxBytes),
		ProfileID:      d.profileID,
	}

	d.openEvent = evt
	d.openEventID = id
	return evt
}

func (d *Detector) closeOpenEvent(now time.Time, interrupted bool) *Event {
	if d.openEvent == nil {
		return nil
	}

	evt := d.openEvent
	d.openEvent = nil

	endMS := now.UnixMilli()
	endUncertMS := int64(500)
	if d.lastFailInDegraded != nil {
		diff := endMS - d.lastFailInDegraded.SendTimeUTC
		if diff > 0 {
			endUncertMS = diff
		}
	}

	durationMS := endMS - evt.StartMS
	if durationMS < 0 {
		durationMS = 0
	}

	evt.EndMS = &endMS
	evt.EndUncertMS = &endUncertMS
	evt.DurationMS = &durationMS
	evt.Classification = d.classify()
	evt.LayersDown = d.activeLayers

	if interrupted {
		evt.Flags |= EventFlagInterrupted
	}

	d.computeEventReachability(evt)
	d.lastEvent = evt
	return evt
}

func (d *Detector) computeEventReachability(evt *Event) {
	gwTotal, gwOK := 0, 0
	ispTotal, ispOK := 0, 0

	for _, h := range d.history120s {
		if h.SendTimeUTC >= evt.StartMS && (evt.EndMS == nil || h.SendTimeUTC <= *evt.EndMS) {
			if h.Target.Layer == probe.LayerGateway {
				gwTotal++
				if h.OK {
					gwOK++
				}
			}
			if h.Target.Layer == probe.LayerISPHop {
				ispTotal++
				if h.OK {
					ispOK++
				}
			}
		}
	}

	if gwTotal > 0 {
		evt.GatewayOKPct = math.Round((float64(gwOK)/float64(gwTotal))*1000) / 10
	} else {
		evt.GatewayOKPct = 100.0
	}

	if ispTotal > 0 {
		evt.ISPHopOKPct = math.Round((float64(ispOK)/float64(ispTotal))*1000) / 10
	}
}

// createBlipEvent records a short failure that never met the outage rule.
//
// It ends at the last failed probe, not at the end of the recovery hold, so
// the duration is how long probes were failing and not how long it took
// three good ticks to confirm they stopped. The failed layers are recorded so
// the dashboard can say what actually failed.
func (d *Detector) createBlipEvent(now time.Time) *Event {
	id := d.nextEventID
	d.nextEventID++

	startMS := now.UnixMilli()
	if d.firstFailInDegraded != nil {
		startMS = d.firstFailInDegraded.SendTimeUTC
	}
	endMS := startMS
	if d.lastFailInDegraded != nil {
		endMS = d.lastFailInDegraded.SendTimeUTC
	}
	durationMS := endMS - startMS
	if durationMS < 0 {
		durationMS = 0
	}
	startUncert := int64(1000)
	endUncert := now.UnixMilli() - endMS
	if endUncert < 0 {
		endUncert = 0
	}

	flags := 0
	if now.Before(d.postResumeUntil) {
		flags |= EventFlagPostResume
	}
	if d.isVPN {
		flags |= EventFlagVPN
	}

	evt := &Event{
		ID:             id,
		Kind:           EventKindBlip,
		Classification: classifyMask(d.failedMask),
		NetworkID:      d.networkID,
		StartMS:        startMS,
		StartUncertMS:  startUncert,
		EndMS:          &endMS,
		EndUncertMS:    &endUncert,
		DurationMS:     &durationMS,
		LayersDown:     d.failedMask,
		Flags:          flags,
		ProfileID:      d.profileID,
	}
	d.computeEventReachability(evt)
	d.lastEvent = evt
	return evt
}

func (d *Detector) GetSnapshot() Snapshot {
	d.lock.Lock()
	defer d.lock.Unlock()

	layerStatusesCopy := make(map[probe.Layer]LayerStatus)
	for k, v := range d.layerStatuses {
		layerStatusesCopy[k] = v
	}

	rttCopy := make(map[int]int64)
	for k, v := range d.latestResults {
		if v.OK {
			rttCopy[k] = v.RTTUS
		}
	}

	lastProbe := make(map[probe.Layer]int64)
	for _, v := range d.latestResults {
		if v.SendTimeUTC > lastProbe[v.Target.Layer] {
			lastProbe[v.Target.Layer] = v.SendTimeUTC
		}
	}

	now := d.clock.Now()
	state := d.ipFamilyState(now)
	return Snapshot{
		TimestampMS:   now.UnixMilli(),
		State:         state,
		StateString:   state.String(),
		IPFamilies:    d.familyStatus(now),
		FastMode:      d.fastMode,
		LayerStatuses: layerStatusesCopy,
		LatestRTTUS:   rttCopy,
		LastProbeMS:   lastProbe,
		// Copies, so callers can marshal them while the detector keeps
		// updating its own.
		OpenEvent: d.openEvent.Clone(),
		LastEvent: d.lastEvent.Clone(),
	}
}
