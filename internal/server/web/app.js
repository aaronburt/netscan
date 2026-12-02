const csrfToken = document.querySelector('meta[name="csrf-token"]')?.getAttribute('content') || '';

const SER = [
  { id: 'gw', name: 'Gateway', short: 'GW', targetId: 1, target: 'detecting...' },
  { id: 'icmp', name: 'WAN ICMP', short: 'ICMP', targetId: 10, target: '1.1.1.1' },
  { id: 'tcp', name: 'WAN TCP', short: 'TCP', targetId: 20, target: '1.1.1.1:443', slow: true },
  { id: 'dns', name: 'DNS', short: 'DNS', targetId: 30, target: '1.1.1.1:53', slow: true },
  { id: 'http', name: 'HTTP 204', short: 'HTTP', targetId: 50, target: 'connectivitycheck.gstatic.com', slow: true }
];

// Which chart series each backend layer belongs to. The ISP hop isn't charted.
const LAYER_SER = { gateway: 'gw', wan_icmp: 'icmp', wan_tcp: 'tcp', dns: 'dns', http: 'http' };

// Target id -> series id, filled from /api/targets. Until that loads, fall
// back to the default id ranges.
let TARGET_SER = {};

// When each series was last probed (ms), from the snapshot. TCP, DNS and HTTP
// are only checked every few seconds in normal mode, so their tiles show
// how fresh the result is instead of a per-second history.
let lastProbeMS = {};

function serForTargetId(id) {
  id = +id;
  if (TARGET_SER[id]) return TARGET_SER[id];
  if (id === 1) return 'gw';
  if (id >= 10 && id < 20) return 'icmp';
  if (id >= 20 && id < 30) return 'tcp';
  if (id >= 30 && id < 50) return 'dns';
  if (id >= 50 && id < 60) return 'http';
  return null;
}

function serForSample(sm) {
  return LAYER_SER[sm.layer] || serForTargetId(sm.target_id);
}

// esc makes text from the backend (error strings, labels, addresses) safe to
// put inside innerHTML.
function esc(v) {
  return String(v == null ? '' : v).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

// Bits of an event's layers_down, matching detector.LayerMask*.
const LAYER_MASK_SER = [[1 << 1, 'gw'], [1 << 3, 'icmp'], [1 << 4, 'tcp'], [1 << 5, 'dns'], [1 << 6, 'http']];

function failedLayers(mask) {
  return LAYER_MASK_SER.filter(([bit]) => (mask & bit) !== 0).map(([, sid]) => sid);
}

const FLAG_LATENCY = 1 << 1;
const FLAG_SPIKE = 1 << 2;
const LAYER_STATUS_DEGRADED = 4;

// The built-in profile that sends extra traffic and never switches back by itself.
const EXTRA_TRAFFIC_PROFILE = 'aggressive';

const BYID = {};
SER.forEach(s => { BYID[s.id] = s; });

const CLS = {
  wan: { label: 'ISP / WAN drop', sev: 'bad', fail: ['icmp', 'tcp', 'dns', 'http'], gw: true },
  dns: { label: 'DNS timeout', sev: 'bad', fail: ['dns'], gw: true },
  local: { label: 'Local Wi-Fi / gateway', sev: 'bad', fail: ['gw', 'icmp', 'tcp', 'dns', 'http'], gw: false },
  http: { label: 'HTTP timeout', sev: 'warn', fail: ['http'], gw: true },
  lat: { label: 'High latency', sev: 'warn', fail: [], gw: true },
  blip: { label: 'Brief probe failure', sev: 'warn', fail: [], gw: true }
};

const MON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const DOW = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const RANGE = { '15m': 9e5, '1h': 36e5, '24h': 864e5, '7d': 6048e5 };

const ICO = {
  check: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M3 8.5l3.2 3.2L13 4.8" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>',
  x: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M4 4l8 8M12 4l-8 8" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>',
  warn: '<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M8 2l6.5 11.5h-13z" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round"/><path d="M8 6.5v3M8 11.3v.4" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>'
};

const BADGE = {
  healthy: ['HEALTHY', 'check'],
  degraded: ['DEGRADED', 'warn'],
  recovering: ['RECOVERING', 'warn'],
  outage: ['OUTAGE', 'x'],
  paused: ['PAUSED', 'warn'],
  suspended: ['SUSPENDED', 'warn']
};

let live = [];
let backendState = '';
let dnsDegraded = false;
let ipFamilies = {};
let ipFamilyEvents = null;
let ipFamilyRequest = 0;
let events = [];
let failedSamples = [];
let hover = null;
let paused = false;
let currentGatewayIP = '';
let currentInterface = 'Ethernet';

// Profiles as /api/profiles lists them, the profile records in the selected log
// range by id, and how much of that range each profile covered.
let profileList = [];
let profileNames = {};
let profileUsage = [];

const F = { mode: 'out', proto: 'all', cls: 'all', range: '7d', limit: 10 };

function $(id) {
  return document.getElementById(id);
}

function pad(n) {
  return String(n).padStart(2, '0');
}

function fmtT(ts, ms) {
  const d = new Date(ts);
  return pad(d.getHours()) + ':' + pad(d.getMinutes()) + ':' + pad(d.getSeconds()) + (ms ? '.' + String(d.getMilliseconds()).padStart(3, '0') : '');
}

function fmtD(ts) {
  const d = new Date(ts);
  return MON[d.getMonth()] + ' ' + d.getDate();
}

function fmtDur(ms) {
  return (ms / 1000).toFixed(1) + ' s';
}

function fmtAgo(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return s + ' s';
  const m = Math.floor(s / 60);
  if (m < 60) return m + ' min';
  const h = Math.floor(m / 60);
  if (h < 48) return h + ' h ' + (m % 60) + ' min';
  return Math.floor(h / 24) + ' d';
}

function mapClassification(raw) {
  const c = String(raw || '').toUpperCase();
  if (c.includes('GATEWAY') || c.includes('LINK_DOWN')) return 'local';
  if (c.includes('DNS')) return 'dns';
  if (c.includes('HTTP') || c.includes('CAPTIVE')) return 'http';
  if (c.includes('LATENCY')) return 'lat';
  return 'wan';
}

function normalizeEvent(e) {
  const cls = e.kind === 'blip' ? 'blip' : mapClassification(e.classification);
  const dur = e.duration_ms != null ? e.duration_ms : (e.end_ms ? e.end_ms - e.start_ms : 0);
  return {
    id: e.id,
    start: e.start_ms,
    dur: e.kind === 'blip' ? Math.max(0, dur) : Math.max(100, dur),
    cls: cls,
    fail: failedLayers(e.layers_down || 0),
    gwPct: e.gateway_ok_pct != null ? e.gateway_ok_pct : null,
    gwRtt: null,
    raw: e
  };
}

function calcState() {
  if (paused) return 'paused';
  if (backendState && backendState !== 'suspended') return backendState;
  if (!live.length) return 'healthy';
  const last = live[live.length - 1];
  const upstreamDown = v => [v.tcp, v.dns, v.http].filter(x => x === null).length >= 2;
  const gwDown = last.v.gw === null;
  if (upstreamDown(last.v) || gwDown) {
    const prev = live.length > 1 ? live[live.length - 2] : null;
    if (prev && (upstreamDown(prev.v) || prev.v.gw === null)) {
      return 'outage';
    }
    return 'degraded';
  }
  const anyBad = SER.some(s => last.v[s.id] === null);
  if (anyBad) return 'degraded';
  return 'healthy';
}

function computeStats(win) {
  const now = Date.now();
  const ev = events.filter(e => e.start > (now - win) && e.cls !== 'lat' && e.raw.kind !== 'blip');
  const down = ev.reduce((a, e) => a + e.dur, 0) / 1000;
  const totalSec = win / 1000;
  const up = Math.max(0, Math.min(100, 100 * (1 - (down / totalSec))));
  const max = ev.reduce((a, e) => Math.max(a, e.dur), 0) / 1000;
  return { n: ev.length, down: down, up: up, max: max };
}

// bannerLayerNames lists the checks an event recorded as failed, in words.
function bannerLayerNames(n) {
  return n.fail.map(id => BYID[id] ? BYID[id].name : id).join(', ');
}

// lastEventText says what the newest drop measured and nothing more. A drop
// only blames the ISP when the router kept answering. Blips never reach here:
// they stay in the timeline and are counted separately.
function lastEventText(n) {
  const ago = '<strong>' + fmtAgo(Date.now() - (n.start + n.dur)) + ' ago</strong>';
  const gwKnown = n.gwPct != null;
  const c = CLS[n.cls] || CLS.wan;
  const head = 'Connected. Last drop ' + ago + ', lasted ' + fmtDur(n.dur) + ' (' + c.label + '). ';
  if (n.cls === 'local' || n.fail.includes('gw')) return head + 'Your router stopped answering too.';
  if (gwKnown && n.gwPct < 90) return head + 'Your router missed some replies too, so this may not be the ISP.';
  if (n.cls === 'lat') return head;
  return head + (gwKnown ? 'Your router kept answering, so the problem was upstream.' : 'NetScan has no router replies on record for it, so it can\'t tell where the fault was.');
}

function renderStatus() {
  const st = calcState();
  const b = $('badge');
  if (!b) return;

  const conf = BADGE[st] || BADGE.healthy;
  b.dataset.state = st;
  b.innerHTML = ICO[conf[1]] + '<span>' + conf[0] + '</span>';

  ['ipv4', 'ipv6'].forEach(key => {
    const status = paused ? 'paused' : ipFamilies[key];
    const label = { up: 'Working', down: 'Failing', unavailable: 'Unavailable', paused: 'Paused' }[status] || 'Checking';
    const pill = $('status-' + key);
    const text = key.replace('ipv', 'IPv') + ' · ' + label;
    if (pill.textContent !== text) pill.textContent = text;
    pill.classList.toggle('good', status === 'up');
    pill.classList.toggle('bad', status === 'down');
  });

  const lastClosed = events.filter(e => e.cls !== 'lat' && e.cls !== 'blip')[0];
  const blips24 = events.filter(e => e.cls === 'blip' && e.start > Date.now() - 864e5).length;
  let txt = '';
  if (st === 'outage') {
    txt = 'Nothing is answering from the internet. NetScan is probing every <strong>' + activeFastMS() + ' ms</strong> to time the drop.';
  } else if (st === 'degraded') {
    if (ipFamilies.ipv4 === 'up' && ipFamilies.ipv6 === 'down') {
      txt = 'The internet is reachable over IPv4. IPv6 checks are failing.';
    } else if (ipFamilies.ipv6 === 'up' && ipFamilies.ipv4 === 'down') {
      txt = 'The internet is reachable over IPv6. IPv4 checks are failing.';
    } else {
      txt = 'Some checks are failing. NetScan is checking whether the connection is down.';
    }
  } else if (st === 'recovering') {
    txt = 'Answers are coming back. The drop is closed after <strong>3 good probes</strong> in a row.';
  } else if (st === 'suspended') {
    txt = 'System sleep or gap detected. Re-evaluating connection stability.';
  } else if (st === 'paused') {
    txt = 'Monitoring paused. Background probing is temporarily halted.';
  } else if (lastClosed) {
    txt = lastEventText(lastClosed);
    if (blips24) txt += ' ' + blips24 + ' brief probe failure' + (blips24 === 1 ? '' : 's') + ' in the last 24 h, not counted as drops.';
  } else {
    txt = 'Connected and monitoring all network layers. No drops recorded.';
    if (blips24) txt += ' ' + blips24 + ' brief probe failure' + (blips24 === 1 ? '' : 's') + ' in the last 24 h, not counted as drops.';
  }
  $('status-text').innerHTML = txt;

  const a = computeStats(864e5);
  const w = computeStats(6048e5);
  $('stats').innerHTML =
    '<div class="stat"><dt>Uptime</dt><dd class="big">' + a.up.toFixed(2) + '%</dd><dd class="sub">24 h &middot; <b>' + w.up.toFixed(2) + '%</b> over 7 d</dd></div>' +
    '<div class="stat"><dt>Drops</dt><dd class="big">' + a.n + '</dd><dd class="sub">24 h &middot; <b>' + w.n + '</b> over 7 d</dd></div>' +
    '<div class="stat"><dt>Time offline</dt><dd class="big">' + Math.round(a.down) + ' s</dd><dd class="sub">24 h &middot; <b>' + Math.round(w.down) + ' s</b> over 7 d</dd></div>' +
    '<div class="stat"><dt>Longest drop</dt><dd class="big">' + a.max.toFixed(1) + ' s</dd><dd class="sub">24 h &middot; <b>' + w.max.toFixed(1) + ' s</b> over 7 d</dd></div>';
}

function pathD(vals, x, y) {
  let d = '';
  let pen = false;
  vals.forEach((v, i) => {
    if (v == null) {
      pen = false;
      return;
    }
    d += (pen ? 'L' : 'M') + x(i).toFixed(1) + ' ' + y(v).toFixed(1);
    pen = true;
  });
  return d;
}

function renderTiles() {
  const container = $('tiles');
  if (!container) return;
  const parallel = activeProfile()?.mode === 'parallel';

  container.innerHTML = SER.map(s => {
    const vals = live.map(p => p.v[s.id]);
    const last = vals.length ? vals[vals.length - 1] : null;
    const ok = vals.filter(v => v != null);
    const avg = ok.length ? ok.reduce((a, b) => a + b, 0) / ok.length : 0;
    const seen = vals.filter(v => v !== undefined);
    const loss = seen.length ? 100 * (seen.length - ok.length) / seen.length : 0;
    const mx = Math.max.apply(null, ok.concat([10]));
    const W = 200;
    const H = 32;
    const x = i => 2 + i * (W - 8) / Math.max(1, vals.length - 1);
    const y = v => H - 3 - (v / mx) * (H - 8);
    const d = pathD(vals, x, y);
    const fails = vals.map((v, i) => v === null ? '<line class="fail-tick" x1="' + x(i).toFixed(1) + '" x2="' + x(i).toFixed(1) + '" y1="' + (H - 8) + '" y2="' + (H - 1) + '"/>' : '').join('');
    const lastOk = last != null;
    const noData = last === undefined;
    const degraded = s.id === 'dns' && dnsDegraded;
    const ex = x(vals.length - 1);
    const spark = '<svg viewBox="0 0 ' + W + ' ' + H + '" preserveAspectRatio="none" aria-hidden="true"><path class="ln" style="stroke-width:1.6" d="' + d + '" vector-effect="non-scaling-stroke"/>' + fails + (lastOk ? '<circle class="dot" cx="' + ex.toFixed(1) + '" cy="' + y(last).toFixed(1) + '" r="3"/>' : '') + '</svg>';

    return '<div class="tile card c-' + s.id + '"><div class="tile-h"><span class="tile-n"><i class="sw"></i>' + s.name + '</span>' +
      (degraded ? '<span class="pill warn" title="Some DNS lookups failed, but another lookup succeeded">' + ICO.warn + 'Degraded</span>' : lastOk ? '<span class="pill good">' + ICO.check + 'OK</span>' : noData ? '<span class="pill">Waiting</span>' : '<span class="pill bad">' + ICO.x + 'Timeout</span>') + '</div>' +
      '<div class="tile-t">' + esc(s.target) + '</div>' +
      '<div class="tile-v">' + (lastOk ? '<b>' + last.toFixed(1) + '</b><span>ms</span>' : degraded ? '<b>working</b>' : noData ? '<b>waiting</b>' : '<b class="bad">no answer</b>') + '</div>' + spark +
      (s.slow
        ? '<div class="tile-f"><span>checked <b>' + (lastProbeMS[s.id] ? fmtAgo(Date.now() - lastProbeMS[s.id]) + ' ago' : 'n/a') + '</b></span><span>' + (parallel ? 'probes every host' : 'rotates targets') + '</span></div></div>'
        : '<div class="tile-f"><span>60 s avg <b>' + avg.toFixed(1) + ' ms</b></span><span>loss <b>' + loss.toFixed(1) + '%</b></span></div></div>');
  }).join('');
}

const CW = 960;
const CH = 300;
const CL = 44;
const CR = 16;
const CT = 12;
const CB = 28;
const YMAX = 120;

function cx(i) {
  return CL + i * (CW - CL - CR) / Math.max(1, live.length - 1);
}

function cy(v) {
  return CT + (1 - Math.min(v, YMAX) / YMAX) * (CH - CT - CB);
}

function renderChart() {
  const chartEl = $('chart');
  if (!chartEl) return;
  const n = live.length;
  if (!n) return;
  const step = (CW - CL - CR) / Math.max(1, n - 1);
  let g = '';

  [0, 30, 60, 90, 120].forEach(t => {
    g += '<line class="grid" x1="' + CL + '" x2="' + (CW - CR) + '" y1="' + cy(t) + '" y2="' + cy(t) + '"/><text x="' + (CL - 8) + '" y="' + (cy(t) + 4) + '" text-anchor="end">' + t + '</text>';
  });
  [0, 15, 30, 45, 59].forEach((k, j) => {
    g += '<text x="' + cx(k) + '" y="' + (CH - 8) + '" text-anchor="' + (k === 0 ? 'start' : k === 59 ? 'end' : 'middle') + '">' + ['-60 s', '-45 s', '-30 s', '-15 s', 'now'][j] + '</text>';
  });
  g += '<text x="' + (CL - 8) + '" y="' + (CH - 8) + '" text-anchor="end" style="font-size:10px">ms</text>';

  const wan = live.map(p => p.v.icmp === null && p.v.tcp === null);
  let bands = '';
  const inWan = new Array(n);
  for (let i = 0; i < n; i++) {
    if (wan[i]) {
      let j = i;
      while (j + 1 < n && wan[j + 1]) j++;
      for (let q = i; q <= j; q++) inWan[q] = true;
      const x0 = Math.max(CL, cx(i) - step / 2);
      const x1 = Math.min(CW - CR, cx(j) + step / 2);
      bands += '<rect class="band-bad" x="' + x0.toFixed(1) + '" y="' + CT + '" width="' + (x1 - x0).toFixed(1) + '" height="' + (CH - CT - CB) + '"/>' + (x1 - x0 > 46 ? '<text class="band-lbl" x="' + ((x0 + x1) / 2).toFixed(1) + '" y="' + (CT + 14) + '" text-anchor="middle">timeout</text>' : '');
      i = j;
    }
  }

  let lines = '';
  const order = ['icmp', 'tcp', 'dns', 'http', 'gw'];
  order.forEach(id => {
    const vals = live.map(p => p.v[id]);
    lines += '<g class="c-' + id + '"><path class="ln" d="' + pathD(vals, cx, cy) + '"/>' +
      '<circle class="dot" cx="' + cx(n - 1) + '" cy="' + (vals[n - 1] != null ? cy(vals[n - 1]) : CH - CB) + '" r="4" style="' + (vals[n - 1] == null ? 'display:none' : '') + '"/></g>';
  });

  let ticks = '';
  for (let i = 0; i < n; i++) {
    if (!inWan[i]) {
      SER.forEach((s, k) => {
        if (live[i].v[s.id] === null) {
          ticks += '<line class="fail-tick" x1="' + (cx(i) + (k - 2) * 2.5).toFixed(1) + '" x2="' + (cx(i) + (k - 2) * 2.5).toFixed(1) + '" y1="' + (CH - CB - 9) + '" y2="' + (CH - CB - 1) + '"/>';
        }
      });
    }
  }

  const xh = hover != null ? '<line class="xhair" x1="' + cx(hover) + '" x2="' + cx(hover) + '" y1="' + CT + '" y2="' + (CH - CB) + '"/>' : '';
  chartEl.innerHTML = '<svg class="plot" id="plot" viewBox="0 0 ' + CW + ' ' + CH + '" role="img" aria-label="Round-trip time for each probe over the last 60 seconds">' + g + bands + '<line class="axis" x1="' + CL + '" x2="' + (CW - CR) + '" y1="' + (CH - CB) + '" y2="' + (CH - CB) + '"/>' + lines + ticks + xh + '</svg>';

  const p = live[hover != null ? hover : n - 1];
  $('legend').innerHTML = SER.map(s => {
    const v = p.v[s.id];
    return '<span class="c-' + s.id + '"><i></i>' + s.name + ' <b>' + (v === undefined ? 'waiting' : v === null ? 'timeout' : v.toFixed(1) + ' ms') + '</b></span>';
  }).join('') + '<span class="at">' + (hover != null ? fmtT(p.ts, true) : 'live') + '</span>';
}

const HW = 960;
const HL = 84;
const HT = 22;
const HR = 8;
const ROWH = 22;
const ROWG = 4;
const NB = 96;
const CELL = (HW - HL - HR) / NB;
const HH = HT + 7 * (ROWH + ROWG);
let BUCKET = [];

function buildHeatmapBuckets() {
  const now = Date.now();
  const d0 = new Date(now);
  d0.setHours(0, 0, 0, 0);
  const mid = d0.getTime();
  BUCKET = [];

  for (let row = 0; row < 7; row++) {
    const ds = mid - (6 - row) * 864e5;
    BUCKET.push([]);
    for (let b = 0; b < NB; b++) {
      const a = ds + b * 9e5;
      const z = a + 9e5;
      if (a > now) {
        BUCKET[row].push(null);
        continue;
      }
      const evs = [];
      let loss = 0;
      events.forEach(e => {
        if (e.cls === 'lat') return;
        const o = Math.min(z, e.start + e.dur) - Math.max(a, e.start);
        if (o > 0) {
          loss += o / 9e3;
          evs.push(e);
        }
      });
      BUCKET[row].push({ a: a, z: z, loss: Math.min(100, loss), evs: evs });
    }
  }
}

function lvl(l) {
  return l <= 0 ? 0 : l < 0.2 ? 1 : l < 0.5 ? 2 : l < 1 ? 3 : 4;
}

function renderHeat() {
  buildHeatmapBuckets();
  const heatEl = $('heat');
  if (!heatEl) return;
  const d0 = new Date(Date.now());
  d0.setHours(0, 0, 0, 0);
  const mid = d0.getTime();
  let s = '';

  [0, 6, 12, 18, 24].forEach(h => {
    const x = HL + h * 4 * CELL;
    s += '<text x="' + x.toFixed(1) + '" y="12" text-anchor="' + (h === 0 ? 'start' : h === 24 ? 'end' : 'middle') + '">' + pad(h % 24) + ':00</text>';
  });

  for (let row = 0; row < 7; row++) {
    const ds = mid - (6 - row) * 864e5;
    const d = new Date(ds);
    const y = HT + row * (ROWH + ROWG);
    s += '<text x="' + (HL - 10) + '" y="' + (y + 15) + '" text-anchor="' + 'end' + '">' + (row === 6 ? 'Today' : DOW[d.getDay()] + ' ' + MON[d.getMonth()] + ' ' + d.getDate()) + '</text>';
    for (let b = 0; b < NB; b++) {
      const c = BUCKET[row][b];
      const x = HL + b * CELL;
      if (!c) {
        s += '<rect x="' + (x + 0.5).toFixed(2) + '" y="' + y + '" width="' + (CELL - 1).toFixed(2) + '" height="' + ROWH + '" fill="none" stroke="var(--line-2)" stroke-width="1"/>';
        continue;
      }
      s += '<rect x="' + (x + 0.5).toFixed(2) + '" y="' + y + '" width="' + (CELL - 1).toFixed(2) + '" height="' + ROWH + '" fill="var(--seq' + lvl(c.loss) + ')"/>';
    }
  }

  events.forEach(e => {
    if (e.cls === 'lat') return;
    const row = Math.floor((e.start - (mid - 6 * 864e5)) / 864e5);
    if (row < 0 || row > 6) return;
    const x = HL + ((e.start - (mid - (6 - row) * 864e5)) / 864e5) * (NB * CELL);
    const y = HT + row * (ROWH + ROWG);
    s += '<rect x="' + (x - 1).toFixed(1) + '" y="' + (y - 3) + '" width="2.5" height="' + (ROWH + 6) + '" fill="var(--bad)" rx="1"/>';
  });

  s += '<rect id="hl" x="0" y="0" width="0" height="0" fill="none" stroke="var(--ink)" stroke-width="1.5" pointer-events="none"/>';
  heatEl.innerHTML = '<svg class="plot" id="hsvg" viewBox="0 0 ' + HW + ' ' + HH + '" role="img" aria-label="Packet loss for each 15 minute block over the last 7 days">' + s + '</svg>';
}

function heatAt(e) {
  const hsvg = $('hsvg');
  if (!hsvg) return null;
  const b = hsvg.getBoundingClientRect();
  const vx = (e.clientX - b.left) / b.width * HW;
  const vy = (e.clientY - b.top) / b.height * HH;
  const col = Math.floor((vx - HL) / CELL);
  const row = Math.floor((vy - HT) / (ROWH + ROWG));
  if (col < 0 || col >= NB || row < 0 || row > 6 || ((vy - HT) % (ROWH + ROWG)) > ROWH) return null;
  return { row: row, col: col, c: BUCKET[row][col] };
}

function filteredEvents() {
  const now = Date.now();
  const w = RANGE[F.range] || RANGE['7d'];
  return events.filter(e => {
    if (now - e.start > w) return false;
    if (F.proto !== 'all' && !e.fail.includes(F.proto)) return false;
    if (F.cls !== 'all' && e.cls !== F.cls) return false;
    return true;
  });
}

function filteredFailedProbes() {
  const now = Date.now();
  const w = RANGE[F.range] || RANGE['7d'];
  return failedSamples.filter(p => {
    if (now - p.ts > w) return false;
    if (F.proto !== 'all' && p.proto !== F.proto) return false;
    if (F.cls !== 'all' && p.cls !== F.cls) return false;
    return true;
  });
}

function chip(id) {
  const item = BYID[id] || { short: id.toUpperCase() };
  return '<span class="chip c-' + id + '"><i></i>' + item.short + '</span>';
}

function renderLog() {
  const ip = F.mode === 'ip';
  $('log').dataset.view = F.mode;
  $('f-proto').closest('.fld').hidden = ip;
  $('f-cls').closest('.fld').hidden = ip;
  const out = F.mode === 'out';
  const rows = ip ? ipFamilyEvents || [] : out ? filteredEvents() : filteredFailedProbes();
  const shown = rows.slice(0, F.limit);

  $('log-count').textContent = ip && !Array.isArray(ipFamilyEvents) ? '' :
    rows.length + (ip ? ' IP family changes' : out ? ' outage events' : ' failed probes') + ' in selected range';
  $('thead').innerHTML = ip ? '<tr><th>Time</th><th>IP family</th><th>Change</th></tr>' : out
    ? '<tr><th>Time</th><th>Length</th><th>Cause</th><th>Router</th><th>Failed probes</th><th>Profile</th></tr>'
    : '<tr><th>Time</th><th>Probe</th><th>Target</th><th>Error</th><th>Cause</th></tr>';

  if (!shown.length) {
    const empty = ip ? 'No IP family changes in this time range.' : 'No drops match these filters. Try a longer time range.';
    const message = !ip ? empty : ipFamilyEvents === null ? 'Loading IP family changes…' :
      ipFamilyEvents === false ? 'Could not load IP family changes. Retrying…' : empty;
    $('tbody').innerHTML = '<tr><td colspan="' + (ip ? 3 : out ? 6 : 5) + '" class="empty">' + message + '</td></tr>';
  } else if (ip) {
    $('tbody').innerHTML = shown.map(event => {
      const down = event.kind === 'IP_FAMILY_DOWN';
      return '<tr><td class="mono">' + fmtD(event.ts_ms) + ' ' + fmtT(event.ts_ms) + '</td><td>' + esc(event.detail) +
        '</td><td><span class="pill ' + (down ? 'bad">' + ICO.x + 'Failed' : 'good">' + ICO.check + 'Recovered') + '</span></td></tr>';
    }).join('');
  } else {
    $('tbody').innerHTML = shown.map(e => {
      if (out) {
        const c = CLS[e.cls] || CLS.wan;
        const maintenance = e.raw.maintenance ? '<span class="tag maintenance-tag">Maintenance</span>' : '';
        return '<tr data-id="' + e.id + '"><td><button class="rowbtn" type="button" data-id="' + e.id + '">' + fmtD(e.start) + ' ' + fmtT(e.start) + '</button>' + maintenance + '</td><td class="mono">' + fmtDur(e.dur) + '</td>' +
          '<td><span class="pill ' + c.sev + '">' + (c.sev === 'bad' ? ICO.x : ICO.warn) + c.label + '</span></td>' +
          '<td>' + (e.gwPct > 0 ? '<span class="gwc ok">' + ICO.check + '<span class="mono">' + Math.round(e.gwPct) + '% answered</span></span>' : '<span class="gwc no">' + ICO.x + 'No reply</span>') + '</td>' +
          '<td>' + (e.fail.length ? '<div class="chips">' + e.fail.map(chip).join('') + '</div>' : '<span class="muted">' + (e.cls === 'lat' ? 'All answered, RTT above 400 ms' : 'Short drop, no layer fully down') + '</span>') + '</td>' +
          '<td><span class="tag">' + esc(profileLabel(e.raw.profile_id)) + '</span></td></tr>';
      }
      const c2 = CLS[e.cls] || CLS.wan;
      return '<tr data-id="' + (e.oid || '') + '"><td><button class="rowbtn" type="button" data-id="' + (e.oid || '') + '">' + fmtD(e.ts) + ' ' + fmtT(e.ts, true) + '</button></td><td>' + chip(e.proto) + '</td><td class="mono">' + esc(e.target || BYID[e.proto]?.target || '') + '</td><td class="mono">' + esc(e.err) + '</td><td><span class="pill ' + c2.sev + '">' + c2.label + '</span></td></tr>';
    }).join('');
  }

  const left = rows.length - shown.length;
  $('tbl-note').textContent = rows.length ? 'Showing ' + shown.length + ' of ' + rows.length + (ip ? '.' : '. Select a row to see the seconds around it.') : '';
  const moreBtn = $('more');
  if (moreBtn) {
    moreBtn.hidden = left <= 0;
    moreBtn.classList.toggle('hidden', left <= 0);
    moreBtn.textContent = 'Show ' + Math.min(10, left) + ' more';
  }
  renderProfileBanner();
}

function showOutageNote(body, id, note) {
  const form = $('outage-note-template').content.firstElementChild.cloneNode(true);
  const input = form.querySelector('textarea');
  const button = form.querySelector('button');
  const status = form.querySelector('[role="status"]');
  input.value = note || '';
  input.addEventListener('input', () => { status.textContent = ''; });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (button.disabled) return;
    button.disabled = true;
    input.readOnly = true;
    status.textContent = 'Saving…';
    try {
      const res = await fetch('/api/events/' + id, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json', 'X-NetScan-Token': csrfToken },
        body: JSON.stringify({ note: input.value })
      });
      if (!res.ok) throw new Error(await res.text());
      const saved = await res.json();
      input.value = saved.note;
      status.textContent = saved.note ? 'Note saved.' : 'Note cleared.';
    } catch (err) {
      status.textContent = 'Could not save. ' + err.message;
    } finally {
      button.disabled = false;
      input.readOnly = false;
    }
  });
  body.append(form);
}

let drawerRequest = 0;
async function openDrawer(id) {
  if (!id) return;
  const dlg = $('drawer');
  if (!dlg) return;
  const request = ++drawerRequest;
  const body = $('dr-body');

  $('dr-title').textContent = 'Loading event telemetry...';
  $('dr-sub').textContent = 'Fetching details...';
  body.innerHTML = '<div class="empty">Loading...</div>';
  if (!dlg.open) dlg.showModal();

  try {
    const res = await fetch('/api/events/' + id);
    if (!res.ok) throw new Error(await res.text());
    const detail = await res.json();
    if (request !== drawerRequest) return;
    const ev = detail.event;
    const samples = detail.samples || [];

    const norm = normalizeEvent(ev);
    const gwSample = samples.find(sm => serForSample(sm) === 'gw' && sm.ok);
    if (gwSample && gwSample.rtt_us > 0) {
      norm.gwRtt = +(gwSample.rtt_us / 1000).toFixed(1);
    }
    const c = CLS[norm.cls] || CLS.wan;
    const end = norm.start + norm.dur;

    $('dr-title').textContent = norm.cls === 'blip'
      ? 'Brief probe failure at ' + fmtT(norm.start)
      : fmtDur(norm.dur) + ' drop at ' + fmtT(norm.start);
    $('dr-sub').textContent = fmtD(norm.start) + ' · ' + c.label + (ev.maintenance ? ' · Overlaps planned maintenance' : '');

    const proof = norm.cls === 'blip'
      ? ['warn', ICO.warn, (norm.fail.length ? bannerLayerNames(norm) + ' failed' : 'A probe failed') + ' briefly and recovered without meeting the outage rule, so it is not counted as a drop and not attributed to your ISP.']
      : norm.cls === 'local'
      ? ['bad', ICO.x, 'The router stopped answering too, so the drop started inside your network: Wi-Fi, cable or the router itself.']
      : norm.cls === 'dns'
      ? ['good', ICO.check, 'Pings and web requests kept working. Only DNS lookups failed, so try a different resolver.']
      : norm.cls === 'lat'
      ? ['warn', ICO.warn, 'Every probe got an answer, but round trips stayed above 400 ms.']
      : norm.cls === 'http'
      ? ['good', ICO.check, 'The network and DNS stayed up. Only the HTTP check failed, which points to a stalled web connection or captive portal.']
      : norm.gwRtt != null || norm.gwPct > 0
      ? ['good', ICO.check, 'Your router kept answering' + (norm.gwRtt != null ? ' (' + norm.gwRtt.toFixed(1) + ' ms)' : '') + ' while the internet did not, so the fault sat upstream, at the modem or your ISP.']
      : ['warn', ICO.warn, 'Internet probes failed, but there are no router replies on record for this drop, so NetScan can\'t tell whether the fault was inside your network or upstream.'];

    const routerText = norm.gwRtt != null
      ? norm.gwRtt.toFixed(1) + ' ms'
      : norm.gwPct > 0 ? Math.round(norm.gwPct) + '% answered' : 'no reply';
    const kv = '<dl class="kv"><div><dt>Length</dt><dd>' + fmtDur(norm.dur) + '</dd></div><div><dt>Router</dt><dd>' + routerText + '</dd></div><div><dt>Samples</dt><dd>' + samples.length + '</dd></div></dl>';
    const proofHTML = '<div class="proof ' + proof[0] + '">' + proof[1].replace('<svg', '<svg width="16" height="16"') + '<span>' + proof[2] + '</span></div>';

    body.innerHTML = proofHTML + kv;
    if (ev.kind === 'outage') showOutageNote(body, id, detail.note);
    if (!samples.length) {
      // Raw samples age out after a while. Say so rather than drawing a
      // made-up timeline.
      body.insertAdjacentHTML('beforeend', '<div class="empty">No probe samples are stored for this drop any more, so there is no per-probe timeline to show.</div>');
      return;
    }

    const W = 640;
    const L = 86;
    const R = 14;
    const T = 8;
    const LH = 30;
    const H = T + SER.length * LH + 26;
    const t0 = norm.start - 15000;
    const t1 = end + 15000;
    const x = t => L + (t - t0) / (t1 - t0) * (W - L - R);

    let s = '<rect x="' + x(norm.start).toFixed(1) + '" y="' + T + '" width="' + Math.max(2, x(end) - x(norm.start)).toFixed(1) + '" height="' + (SER.length * LH) + '" fill="var(--bad-soft)"/>';

    for (let rel = -15; rel <= norm.dur / 1000 + 15; rel += 5) {
      const tx = x(norm.start + rel * 1000);
      s += '<line class="grid" x1="' + tx.toFixed(1) + '" x2="' + tx.toFixed(1) + '" y1="' + T + '" y2="' + (T + SER.length * LH) + '"/><text x="' + tx.toFixed(1) + '" y="' + (H - 8) + '" text-anchor="middle">' + (rel === 0 ? 'drop' : (rel > 0 ? '+' : '−') + Math.abs(rel) + ' s') + '</text>';
    }

    SER.forEach((sr, k) => {
      const cy0 = T + k * LH + LH / 2;
      s += '<text x="' + (L - 10) + '" y="' + (cy0 + 4) + '" text-anchor="end" style="fill:var(--ink-2)">' + sr.name + '</text><g class="c-' + sr.id + '">';

      samples.forEach(sm => {
        if (serForSample(sm) !== sr.id || sm.ts_ms < t0 || sm.ts_ms > t1) return;
        const px = x(sm.ts_ms).toFixed(1);
        if (!sm.ok) {
          s += '<path d="M' + (px - 3) + ' ' + (cy0 - 3) + 'l6 6M' + (+px + 3) + ' ' + (cy0 - 3) + 'l-6 6" stroke="var(--bad)" stroke-width="1.8" stroke-linecap="round"/>';
        } else if (sm.flags & (FLAG_LATENCY | FLAG_SPIKE)) {
          s += '<path d="M' + px + ' ' + (cy0 - 4) + 'l4 4-4 4-4-4z" fill="var(--warn)"/>';
        } else {
          s += '<circle cx="' + px + '" cy="' + cy0 + '" r="2.6" fill="var(--c)"/>';
        }
      });
      s += '</g>';
    });

    s += '<rect x="' + x(norm.start).toFixed(1) + '" y="' + T + '" width="' + Math.max(2, x(end) - x(norm.start)).toFixed(1) + '" height="' + (SER.length * LH) + '" fill="none" stroke="var(--bad)" stroke-width="1" stroke-dasharray="4 3"/>';

    const logLines = samples
      .filter(sm => sm.ts_ms >= norm.start - 5000 && sm.ts_ms <= end + 5000)
      .sort((a, b) => a.ts_ms - b.ts_ms)
      .slice(0, 60)
      .map(sm => {
        const rtt = (sm.rtt_us / 1000).toFixed(1) + ' ms';
        const label = (sm.target_label || sm.layer || 'probe').padEnd(24);
        const result = sm.ok ? 'ok ' + rtt : (sm.err_text || 'failed');
        return '<span class="' + (sm.ok ? 'o' : 'f') + '">' + fmtT(sm.ts_ms, true) + '  ' + esc(label) + ' ' + esc(result) + '</span>';
      });
    if (!logLines.length) {
      logLines.push('<span class="muted">No samples in the 5 s around the drop.</span>');
    }

    body.insertAdjacentHTML('beforeend',
      '<div><h4>15 s before, during and 15 s after</h4><div class="scroll-x"><svg class="plot" style="min-width:560px" viewBox="0 0 ' + W + ' ' + H + '" role="img" aria-label="Each probe result around the drop">' + s + '</svg></div></div>' +
      '<div><h4>Probe log</h4><pre class="log">' + logLines.join('\n') + '</pre></div>');
  } catch (err) {
    if (request === drawerRequest) body.innerHTML = '<div class="empty">Failed to load event details: ' + esc(err.message) + '</div>';
  }
}

function setupDialogBackdropDismiss(dialog) {
  if (!('closedBy' in HTMLDialogElement.prototype)) {
    dialog.addEventListener('click', event => {
      if (event.target !== dialog) return;
      const rect = dialog.getBoundingClientRect();
      const isContent = (
        rect.top <= event.clientY &&
        event.clientY <= rect.top + rect.height &&
        rect.left <= event.clientX &&
        event.clientX <= rect.left + rect.width
      );
      if (!isContent) {
        dialog.close();
      }
    });
  }
}

// fetchTargets loads the configured targets so the dashboard shows the real
// addresses and maps every target id, not just the defaults, to its series.
async function fetchTargets() {
  try {
    const res = await fetch('/api/targets');
    const data = await res.json();
    if (!Array.isArray(data)) return;
    const map = {};
    data.sort((a, b) => a.id - b.id).forEach(t => {
      const sid = LAYER_SER[t.layer];
      if (!sid) return;
      map[t.id] = sid;
      const sr = BYID[sid];
      if (sr && !sr.fromConfig && sid !== 'gw') {
        sr.targetId = t.id;
        sr.target = sid === 'http' ? t.address.replace(/^https?:\/\//, '').split('/')[0] : t.address;
        sr.fromConfig = true;
      }
    });
    TARGET_SER = map;
    renderTiles();
  } catch (_) {}
}

const HEALTH_NAMES = {
  probes: 'Probing has stalled',
  database: 'The database is not answering',
  writes: 'Saving results is failing',
  dropped_samples: 'Results are being dropped',
  disk: 'Disk space is low',
  database_size: 'The database is over its size limit',
};

async function fetchHealth() {
  const el = $('health-text');
  if (!el) return;
  try {
    const res = await fetch('/healthz', { cache: 'no-store' });
    const data = await res.json();
    const bad = (data.checks || []).filter(c => !c.ok);
    if (!bad.length) {
      el.hidden = true;
      el.textContent = '';
      return;
    }
    el.textContent = 'NetScan itself has a problem: ' + bad.map(c => (HEALTH_NAMES[c.name] || c.name) + (c.detail ? ' (' + c.detail + ')' : '')).join('; ') + '.';
    el.hidden = false;
  } catch (_) {}
}

async function fetchStatus() {
  try {
    const res = await fetch('/api/status');
    const data = await res.json();
    if (data.network) {
      if (data.network.gateway_ip) currentGatewayIP = data.network.gateway_ip;
      if (data.network.interface) currentInterface = data.network.interface;
      $('net-label').textContent = currentInterface + (data.network.is_vpn ? ' (VPN)' : '');
      if (currentGatewayIP) SER[0].target = currentGatewayIP;
    }
    if (data.version) {
      $('ver-label').textContent = 'v' + data.version.replace(/^v/, '');
    }
    if (data.snapshot) {
      if (data.snapshot.state_string) {
        backendState = data.snapshot.state_string.toLowerCase();
      }
      ingestSnapshot(data.snapshot);
    }
  } catch (_) {}
}

async function fetchEvents() {
  try {
    const res = await fetch('/api/events?limit=500');
    const data = await res.json();
    if (Array.isArray(data)) {
      events = data.map(normalizeEvent);
      events.sort((a, b) => b.start - a.start);
      renderStatus();
      renderHeat();
      renderLog();
    }
  } catch (_) {}
}

async function fetchIPFamilyEvents() {
  if (F.mode !== 'ip') return;
  const request = ++ipFamilyRequest;
  const from = Date.now() - RANGE[F.range];
  try {
    const res = await fetch('/api/ip-family-events?from=' + from);
    if (!res.ok) throw new Error();
    const data = await res.json();
    if (request !== ipFamilyRequest) return;
    ipFamilyEvents = data;
    if (F.mode === 'ip') renderLog();
  } catch (_) {
    if (request !== ipFamilyRequest || F.mode !== 'ip') return;
    if (ipFamilyEvents === null) ipFamilyEvents = false;
    renderLog();
  }
}

async function fetchFailedSamples() {
  try {
    const res = await fetch('/api/samples?failed_only=true&limit=200');
    const data = await res.json();
    if (Array.isArray(data)) {
      failedSamples = data.filter(sm => serForSample(sm)).map(sm => ({
        ts: sm.ts_ms,
        proto: serForSample(sm),
        target: sm.target_label || '',
        cls: 'wan',
        oid: null,
        err: sm.err_text || 'request timed out'
      }));
      failedSamples.sort((a, b) => b.ts - a.ts);
      if (F.mode === 'fail') {
        renderLog();
      }
    }
  } catch (_) {}
}

function ingestSnapshot(snap) {
  if (!snap) return;
  if (snap.state_string) {
    backendState = snap.state_string.toLowerCase();
  }
  ipFamilies = snap.ip_families || {};
  const rtts = snap.latest_rtt_us || {};
  const v = {};

  SER.forEach(s => {
    let raw = rtts[s.targetId];
    if (raw == null) {
      const match = Object.keys(rtts).find(k => serForTargetId(k) === s.id);
      if (match != null) raw = rtts[match];
    }
    v[s.id] = (raw != null && raw > 0) ? Math.max(0.4, +(raw / 1000).toFixed(1)) : null;
  });

  // A layer the detector has confirmed down is a timeout even if another
  // target of that layer answered a while ago. A slow layer that hasn't
  // been probed yet has no data, which isn't the same as a failure.
  const statuses = snap.layer_statuses || {};
  dnsDegraded = statuses.dns === LAYER_STATUS_DEGRADED;
  SER.forEach(sr => {
    if (!sr.slow || v[sr.id] !== null) return;
    const layer = Object.keys(LAYER_SER).find(l => LAYER_SER[l] === sr.id);
    if (!statuses[layer]) v[sr.id] = undefined;
  });
  Object.keys(statuses).forEach(layer => {
    const sid = LAYER_SER[layer];
    if (sid && statuses[layer] === 3) v[sid] = null;
  });
  const probed = snap.last_probe_ms || {};
  Object.keys(probed).forEach(layer => {
    const sid = LAYER_SER[layer];
    if (sid) lastProbeMS[sid] = probed[layer];
  });

  const now = snap.ts_ms || Date.now();
  const last = live.length ? live[live.length - 1] : null;
  if (!last || (now - last.ts) >= 950) {
    live.push({ ts: now, v: v });
    if (live.length > 60) {
      live.shift();
    }
  } else {
    live[live.length - 1] = { ts: now, v: v };
  }

  renderStatus();
  renderTiles();
  renderChart();
}

async function fetchRecentSamples() {
  const toMS = Date.now();
  const fromMS = toMS - 60000;
  try {
    const res = await fetch('/api/samples?from=' + fromMS + '&to=' + toMS + '&limit=500');
    const data = await res.json();
    if (Array.isArray(data) && data.length) {
      data.forEach(sm => {
        const ts = sm.ts_ms;
        const bucketIdx = Math.floor((ts - fromMS) / 1000);
        if (bucketIdx >= 0 && bucketIdx < live.length) {
          const sid = serForSample(sm);
          const s = sid ? BYID[sid] : null;
          if (s) {
            live[bucketIdx].v[s.id] = sm.ok && sm.rtt_us > 0 ? +(sm.rtt_us / 1000).toFixed(1) : null;
          }
        }
      });
      // Slow layers are only probed every few seconds; carry the last good
      // value across the gap so it doesn't look like missing data.
      SER.filter(sr => sr.slow).forEach(sr => {
        for (let i = 1; i < live.length; i++) {
          if (live[i].v[sr.id] === undefined && typeof live[i - 1].v[sr.id] === 'number') {
            live[i].v[sr.id] = live[i - 1].v[sr.id];
          }
        }
      });
      renderStatus();
      renderTiles();
      renderChart();
    }
  } catch (_) {}
}

function connectSSE() {
  const sse = new EventSource('/api/stream');
  sse.onmessage = evt => {
    try {
      const msg = JSON.parse(evt.data);
      if (msg.kind === 'snapshot' && msg.snapshot) {
        ingestSnapshot(msg.snapshot);
      } else if (msg.kind === 'event' && msg.event) {
        const norm = normalizeEvent(msg.event);
        events = events.filter(e => e.id !== norm.id);
        events.unshift(norm);
        renderStatus();
        renderHeat();
        renderLog();
      }
    } catch (_) {}
  };
  sse.onerror = () => {
    sse.close();
    setTimeout(connectSSE, 3000);
  };
}

async function togglePause() {
  const endpoint = paused ? '/api/resume' : '/api/pause';
  try {
    const res = await fetch(endpoint, {
      method: 'POST',
      headers: {
        'X-NetScan-Token': csrfToken,
        'Sec-Fetch-Site': 'same-origin'
      }
    });
    if (res.ok) {
      paused = !paused;
      const btn = $('pause');
      btn.setAttribute('aria-pressed', String(paused));
      btn.querySelector('span').textContent = paused ? 'Resume' : 'Pause';
      btn.querySelector('svg').innerHTML = paused
        ? '<path d="M3 2l9 5-9 5z" fill="currentColor"/>'
        : '<rect x="3" y="2" width="3" height="10" fill="currentColor"/><rect x="8" y="2" width="3" height="10" fill="currentColor"/>';
      renderStatus();
    }
  } catch (_) {}
}

function renderNotify(on) {
  const btn = $('notify');
  btn.hidden = false;
  btn.setAttribute('aria-pressed', String(on));
  btn.querySelector('span').textContent = on ? 'Alerts on' : 'Alerts off';
  btn.title = on ? 'Outage alerts are on. Click to turn them off.' : 'Outage alerts are off. Click to turn them on.';
}

async function fetchNotify() {
  try {
    const res = await fetch('/api/notify');
    if (res.ok) renderNotify((await res.json()).enabled);
  } catch (_) {}
}

async function toggleNotify() {
  const on = $('notify').getAttribute('aria-pressed') !== 'true';
  try {
    const res = await fetch('/api/notify', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-NetScan-Token': csrfToken, 'Sec-Fetch-Site': 'same-origin' },
      body: JSON.stringify({ enabled: on })
    });
    if (res.ok) renderNotify((await res.json()).enabled);
  } catch (_) {}
}

function setupMaintenance() {
  const dlg = $('maintenance');
  const form = $('ma-form');
  const list = $('ma-list');
  const feedback = $('ma-feedback');
  const mode = $('ma-mode');
  const dateFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' });
  let windows = [];
  let clockOffset = 0;
  let editing = null;
  let busy = false;
  let loaded = false;
  let loadID = 0;
  let lastList = '';

  function inputDate(ms) {
    const offset = new Date(ms).getTimezoneOffset() * 60000;
    return new Date(ms - offset).toISOString().slice(0, 16);
  }

  function syncForm() {
    const scheduled = mode.value === 'schedule';
    const custom = $('ma-duration').value === 'custom';
    $('ma-schedule').hidden = $('ma-schedule').disabled = !scheduled;
    $('ma-now').hidden = $('ma-now').disabled = scheduled;
    $('ma-custom-field').hidden = $('ma-custom').disabled = !custom;
    $('ma-reset').hidden = editing === null;
    $('ma-save').textContent = editing !== null ? 'Save changes' : scheduled ? 'Schedule mute' : 'Mute outage alerts';
  }

  function resetForm() {
    editing = null;
    form.reset();
    mode.disabled = false;
    const start = (Math.floor((Date.now() + clockOffset) / 900000) + 1) * 900000;
    $('ma-start').value = inputDate(start);
    $('ma-end').value = inputDate(start + 3600000);
    syncForm();
  }

  function render() {
    const now = Date.now() + clockOffset;
    const visible = windows.filter(window => window.end_ms > now);
    let mutedUntil = now;
    for (const window of visible) {
      if (window.start_ms > mutedUntil) break;
      mutedUntil = Math.max(mutedUntil, window.end_ms);
    }
    const status = $('maintenance-status');
    const message = mutedUntil > now ? 'Outage alerts muted until ' + dateFormat.format(mutedUntil) : '';
    status.hidden = !message;
    if (status.textContent !== message) status.textContent = message;

    if (!dlg.open || !loaded) return;
    const html = visible.map(window => {
      const active = window.start_ms <= now;
      const label = window.label || 'Outage mute';
      const times = dateFormat.formatRange(window.start_ms, window.end_ms);
      return '<li data-id="' + window.id + '"><div><strong>' + esc(label) + '</strong>' +
        '<p>' + (active ? 'Active · ' : '') + esc(times) + '</p></div>' +
        '<div class="dlg-f">' + (active ? '<button class="btn" data-action="cancel" type="button">End mute now</button>' :
          '<button class="btn" data-action="edit" type="button">Edit</button>' +
          '<button class="btn" data-action="cancel" type="button">Cancel mute</button>') + '</div></li>';
    }).join('');
    $('ma-empty').textContent = 'No active or upcoming mutes.';
    $('ma-empty').hidden = !!html;
    if (lastList !== html) {
      list.innerHTML = html;
      lastList = html;
    }
  }

  async function load() {
    const id = ++loadID;
    try {
      const res = await fetch('/api/maintenance');
      if (!res.ok) throw new Error();
      const data = await res.json();
      if (id !== loadID) return;
      loaded = true;
      windows = data.windows;
      clockOffset = data.now_ms - Date.now();
      render();
    } catch (_) {
      if (id === loadID && !loaded) $('ma-empty').textContent = 'Could not load maintenance windows.';
    }
  }

  async function change(method, id, data, message) {
    if (busy) return;
    busy = true;
    form.inert = list.inert = true;
    loadID++;
    feedback.textContent = 'Saving…';
    try {
      const res = await fetch('/api/maintenance' + (id === null ? '' : '/' + id), {
        method,
        headers: { 'Content-Type': 'application/json', 'X-NetScan-Token': csrfToken },
        body: data ? JSON.stringify(data) : undefined
      });
      if (!res.ok) throw new Error((await res.text()).trim());
      if (method !== 'DELETE' || editing === id) resetForm();
      feedback.textContent = message;
    } catch (err) {
      feedback.textContent = 'Could not save the change. ' + err.message;
    } finally {
      await load();
      form.inert = list.inert = false;
      busy = false;
    }
  }

  $('maintenance-open').addEventListener('click', () => {
    feedback.textContent = '';
    resetForm();
    dlg.showModal();
    render();
    if (!busy) load();
  });
  $('ma-close').addEventListener('click', () => dlg.close());
  $('ma-reset').addEventListener('click', resetForm);
  mode.addEventListener('change', syncForm);
  $('ma-duration').addEventListener('change', syncForm);
  form.addEventListener('submit', event => {
    event.preventDefault();
    const data = { label: $('ma-label').value };
    if (mode.value === 'now') {
      const duration = $('ma-duration').value;
      data.duration_minutes = Number(duration === 'custom' ? $('ma-custom').value : duration);
    } else {
      const start = $('ma-start').value;
      const end = $('ma-end').value;
      data.start_ms = new Date(start).getTime();
      data.end_ms = new Date(end).getTime();
      if (!Number.isFinite(data.start_ms) || !Number.isFinite(data.end_ms) || inputDate(data.start_ms) !== start || inputDate(data.end_ms) !== end) {
        feedback.textContent = 'Choose valid start and end times in this device’s time zone.';
        return;
      }
    }
    const message = mode.value === 'now' ? 'Outage alerts muted.' : editing === null ? 'Mute scheduled.' : 'Schedule updated.';
    change(editing === null ? 'POST' : 'PUT', editing, data, message);
  });
  list.addEventListener('click', event => {
    const button = event.target.closest('button[data-action]');
    if (!button || busy) return;
    const id = Number(button.closest('li').dataset.id);
    const window = windows.find(window => window.id === id);
    if (!window) return;
    if (button.dataset.action === 'cancel') {
      change('DELETE', id, null, window.start_ms <= Date.now() + clockOffset ? 'Mute ended.' : 'Scheduled mute cancelled.');
      return;
    }
    feedback.textContent = '';
    editing = id;
    mode.value = 'schedule';
    mode.disabled = true;
    $('ma-start').value = inputDate(window.start_ms);
    $('ma-end').value = inputDate(window.end_ms);
    $('ma-label').value = window.label;
    syncForm();
    $('ma-start').focus();
  });
  load();
  setInterval(() => { if (!busy) load(); }, 15000);
  setInterval(render, 1000);
}

function setupTheme() {
  const root = document.documentElement;
  const saved = localStorage.getItem('netscan-theme');
  if (saved) {
    root.setAttribute('data-theme', saved);
  }
  $('theme').addEventListener('click', () => {
    const cur = root.getAttribute('data-theme') || (window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
    const next = cur === 'dark' ? 'light' : 'dark';
    root.setAttribute('data-theme', next);
    localStorage.setItem('netscan-theme', next);
  });
}

function setupExport() {
  const dlg = $('export');
  $('export-open').addEventListener('click', () => {
    const count = filteredEvents().length;
    $('ex-n').textContent = count + ' outage events in current view';
    $('ex-all').textContent = events.length + ' total recorded events across 7 days';
    $('ex-note').hidden = true;
    if (!dlg.open) dlg.showModal();
  });

  // The report has its own period choice; the other formats use the scope.
  const syncFormat = () => {
    const fmt = document.querySelector('input[name="fmt"]:checked')?.value || 'report';
    const isReport = fmt === 'report';
    $('ex-period').hidden = !isReport;
    $('ex-scope').hidden = isReport;
    $('ex-notes-option').hidden = !isReport && fmt !== 'isp';
    $('ex-go').textContent = isReport ? 'Open report' : 'Download';
  };
  document.querySelectorAll('input[name="fmt"]').forEach(el => el.addEventListener('change', syncFormat));
  syncFormat();

  $('ex-close').addEventListener('click', () => dlg.close());
  $('ex-cancel').addEventListener('click', () => dlg.close());

  $('ex-go').addEventListener('click', () => {
    const fmt = document.querySelector('input[name="fmt"]:checked')?.value || 'report';
    let url = '/api/export/isp-report.txt';
    if (fmt === 'report') {
      const period = document.querySelector('input[name="period"]:checked')?.value || '7d';
      url = '/api/export/report.html?period=' + encodeURIComponent(period);
    } else if (fmt === 'csv_events') url = '/api/export/events.csv';
    else if (fmt === 'csv_samples') url = '/api/export/samples.csv';
    else if (fmt === 'json') url = '/api/export/rollups.json';

    if ((fmt === 'report' || fmt === 'isp') && $('ex-notes').checked) {
      url += (fmt === 'report' ? '&' : '?') + 'notes=1';
    }
    window.open(url, '_blank');
    dlg.close();
  });
}

function setupUpdateManager() {
  const dlg = $('update-modal');
  $('btn-update-menu').addEventListener('click', () => {
    if (!dlg.open) dlg.showModal();
    checkUpdateStatus();
  });
  $('up-close').addEventListener('click', () => dlg.close());

  $('btn-check-up').addEventListener('click', async () => {
    $('up-status').textContent = 'Checking GitHub releases...';
    $('btn-check-up').disabled = true;
    try {
      const res = await fetch('/api/update/check', {
        method: 'POST',
        headers: { 'X-NetScan-Token': csrfToken, 'Sec-Fetch-Site': 'same-origin' }
      });
      const data = await res.json();
      renderUpdateModal(data);
    } catch (_) {
      $('up-status').textContent = 'Failed to connect to update check.';
    } finally {
      $('btn-check-up').disabled = false;
    }
  });

  $('btn-install-up').addEventListener('click', async () => {
    $('btn-install-up').classList.add('hidden');
    $('up-prog-box').classList.remove('hidden');
    $('up-status').textContent = 'Downloading update package...';

    try {
      await fetch('/api/update/apply', {
        method: 'POST',
        headers: { 'X-NetScan-Token': csrfToken, 'Sec-Fetch-Site': 'same-origin' }
      });

      const poll = setInterval(async () => {
        try {
          const res = await fetch('/api/update/status');
          const data = await res.json();
          renderUpdateModal(data);
          if (data.state === 'error' || data.state === 'ready_to_restart') {
            clearInterval(poll);
            if (data.state === 'ready_to_restart') {
              waitForRestart();
            }
          }
        } catch (_) {
          clearInterval(poll);
          waitForRestart();
        }
      }, 400);
    } catch (_) {
      $('up-status').textContent = 'Error triggering installation.';
    }
  });

  $('btn-restart-up').addEventListener('click', async () => {
    $('btn-restart-up').disabled = true;
    $('up-status').textContent = 'Restarting NetScan service...';
    try {
      await fetch('/api/update/restart', {
        method: 'POST',
        headers: { 'X-NetScan-Token': csrfToken, 'Sec-Fetch-Site': 'same-origin' }
      });
    } catch (_) {}
    waitForRestart();
  });
}

async function checkUpdateStatus() {
  try {
    const res = await fetch('/api/update/status');
    const data = await res.json();
    renderUpdateModal(data);
  } catch (_) {}
}

function renderUpdateModal(data) {
  if (!data) return;
  $('up-current').textContent = data.current_version || '--';
  $('up-latest').textContent = data.latest_version || '--';

  if (data.update_available) {
    $('update-dot').classList.remove('hidden');
    $('btn-update-text').textContent = 'Update: v' + data.latest_version;
  } else {
    $('update-dot').classList.add('hidden');
    $('btn-update-text').textContent = 'Updates';
  }

  if (data.release && data.release.body) {
    $('up-notes').textContent = data.release.body;
    $('up-notes').classList.remove('hidden');
  } else {
    $('up-notes').classList.add('hidden');
  }

  if (data.state === 'checking') {
    $('up-status').textContent = 'Checking for updates...';
    $('btn-install-up').classList.add('hidden');
    $('btn-restart-up').classList.add('hidden');
    $('up-prog-box').classList.add('hidden');
  } else if (data.state === 'downloading') {
    $('up-status').textContent = 'Downloading release binary...';
    $('btn-install-up').classList.add('hidden');
    $('btn-restart-up').classList.add('hidden');
    $('up-prog-box').classList.remove('hidden');
    $('up-prog-fill').style.width = (data.progress_pct || 0) + '%';
    $('up-prog-lbl').textContent = 'Downloading: ' + (data.progress_pct || 0) + '%';
  } else if (data.state === 'ready_to_restart') {
    $('up-status').textContent = 'Update installed! Restarting NetScan...';
    $('btn-install-up').classList.add('hidden');
    $('btn-restart-up').classList.remove('hidden');
    $('up-prog-box').classList.add('hidden');
  } else if (data.state === 'available') {
    if (data.can_apply === false) {
      $('up-status').textContent = 'A new release is available, but NetScan cannot update itself here (install directory is read-only). Download it from the release page.';
      $('btn-install-up').classList.add('hidden');
    } else {
      $('up-status').textContent = 'A new release is available.';
      $('btn-install-up').classList.remove('hidden');
    }
    $('btn-restart-up').classList.add('hidden');
    $('up-prog-box').classList.add('hidden');
  } else if (data.state === 'up_to_date') {
    $('up-status').textContent = 'NetScan is up to date.';
    $('btn-install-up').classList.add('hidden');
    $('btn-restart-up').classList.add('hidden');
    $('up-prog-box').classList.add('hidden');
  } else if (data.state === 'error') {
    $('up-status').textContent = 'Update error: ' + (data.error || 'Failed');
    $('btn-install-up').classList.add('hidden');
    $('btn-restart-up').classList.add('hidden');
    $('up-prog-box').classList.add('hidden');
  }
}

function waitForRestart() {
  $('btn-restart-up').disabled = true;
  $('up-prog-box').classList.add('hidden');
  $('up-status').textContent = 'Relaunching NetScan...';

  let attempts = 0;
  const poll = setInterval(async () => {
    attempts++;
    if (attempts > 35) {
      clearInterval(poll);
      window.location.reload();
      return;
    }
    if (attempts < 2) return;
    try {
      const ping = await fetch('/healthz');
      if (ping.ok) {
        clearInterval(poll);
        window.location.reload();
      }
    } catch (_) {}
  }, 1000);
}

function setupResetManager() {
  const rstModal = $('reset-modal');
  const rstOpen = $('btn-reset-open');
  const rstClose = $('rst-close');
  const rstCancel = $('rst-cancel');
  const rstConfirm = $('rst-confirm');

  if (!rstModal) return;

  rstOpen?.addEventListener('click', () => {
    if (!rstModal.open) rstModal.showModal();
  });
  rstClose?.addEventListener('click', () => rstModal.close());
  rstCancel?.addEventListener('click', () => rstModal.close());

  rstConfirm?.addEventListener('click', async () => {
    rstConfirm.disabled = true;
    rstConfirm.textContent = 'Resetting...';
    try {
      const res = await fetch('/api/history/reset', {
        method: 'POST',
        headers: { 'X-NetScan-Token': csrfToken }
      });
      if (res.ok) {
        events = [];
        failedSamples = [];
        ipFamilyEvents = [];
        ipFamilyRequest++;
        const now = Date.now();
        live = [];
        for (let i = 0; i < 60; i++) {
          const ts = now - (59 - i) * 1000;
          const v = {};
          SER.forEach(s => { v[s.id] = undefined; }); // no data yet (null means a failed probe)
          live.push({ ts: ts, v: v });
        }
        renderStatus();
        renderHeat();
        renderLog();
        renderTiles();
        renderChart();
        rstModal.close();
        fetchStatus();
      }
    } catch (_) {
    } finally {
      rstConfirm.disabled = false;
      rstConfirm.textContent = 'Reset All Data';
    }
  });
}

// profileFetch sends a change to the profiles API and returns its answer. A
// refused change throws, with the server's reason as the message.
async function profileFetch(url, method, body) {
  const res = await fetch(url, {
    method: method,
    headers: { 'Content-Type': 'application/json', 'X-NetScan-Token': csrfToken, 'Sec-Fetch-Site': 'same-origin' },
    body: body ? JSON.stringify(body) : undefined
  });
  const text = await res.text();
  if (!res.ok) {
    let msg = text.trim();
    try {
      const problem = JSON.parse(text);
      if (problem.error) {
        msg = [problem.error].concat((problem.errors || []).map(i => i.field + ' ' + i.message)).join('; ');
      }
    } catch (_) {}
    throw new Error(msg || res.statusText);
  }
  return text ? JSON.parse(text) : null;
}

// activeProfile is the profile the monitor runs, as the profiles API last said.
function activeProfile() {
  return profileList.find(p => p.active) || null;
}

// activeFastMS is the interval outages are timed at under the running profile.
function activeFastMS() {
  const p = activeProfile();
  return p ? p.intervals.fast_ms : 500;
}

// profileLabel names the profile an event ran under. An event with no profile
// recorded predates profile history, so it ran under Standard.
function profileLabel(id) {
  if (!id) return 'Standard';
  return profileNames[id] || 'Unknown';
}

async function fetchProfiles() {
  try {
    const res = await fetch('/api/profiles');
    renderProfiles(await res.json());
  } catch (_) {
    $('profile-select').innerHTML = '<option>Unavailable</option>';
    $('profile-select').disabled = true;
  }
}

// fetchProfileHistory loads which profiles ran in the selected log range, for the
// event tags and the banner.
async function fetchProfileHistory() {
  const toMS = Date.now();
  const fromMS = toMS - (RANGE[F.range] || RANGE['7d']);
  try {
    const res = await fetch('/api/profiles/history?from=' + fromMS + '&to=' + toMS);
    const data = await res.json();
    profileNames = {};
    (data.profiles || []).forEach(r => { profileNames[r.id] = r.profile_name; });
    profileUsage = data.usage || [];
    renderLog();
  } catch (_) {}
}

// renderProfiles draws the header switcher, its extra-traffic warning and the
// profile cards from the profiles API's answer.
function renderProfiles(data) {
  profileList = data.profiles || [];
  const sel = $('profile-select');
  sel.disabled = false;
  sel.innerHTML = profileList.map(p =>
    '<option value="' + esc(p.id) + '"' + (p.active ? ' selected' : '') + '>' + esc(p.name) + '</option>'
  ).join('');
  $('profile-warn').hidden = activeProfile()?.id !== EXTRA_TRAFFIC_PROFILE;
  $('profile-grid').innerHTML = profileList.map(p => profileCard(p)).join('');
  renderStatus();
  renderTiles();
}

// profileCard is one profile in the panel: its load figures, any warnings and
// the actions it offers. Only built-in profiles can be duplicated for now.
function profileCard(p) {
  const est = p.estimate;
  const notes = p.id === EXTRA_TRAFFIC_PROFILE
    ? ['Extra traffic. Every host is probed each period, which sends many more requests to public hosts. It stays on until you switch back and does not revert on its own.']
    : [];
  p.warnings.forEach(w => notes.push(w.message));

  const acts = [];
  if (!p.active) acts.push('<button class="btn" type="button" data-act="use" data-id="' + esc(p.id) + '">Use this profile</button>');
  if (p.built_in) acts.push('<button class="btn" type="button" data-act="duplicate" data-id="' + esc(p.id) + '">Duplicate</button>');

  return '<article class="card profile-card' + (p.active ? ' active' : '') + '" aria-labelledby="pf-' + esc(p.id) + '">' +
    '<div class="profile-h"><h3 id="pf-' + esc(p.id) + '">' + esc(p.name) + '</h3>' +
    (p.active ? '<span class="pill good">' + ICO.check + 'Running</span>' : '') +
    '<span class="pill">' + (p.built_in ? 'Built-in' : 'Custom') + '</span></div>' +
    '<p class="profile-d">' + esc(p.description) + '</p>' +
    '<dl class="profile-stats">' +
    '<dt>Probes/s</dt><dt>Rows/day</dt><dt title="Rough figure: the shortest outage this profile should catch">Min. outage</dt>' +
    '<dd>' + est.probes_per_s.toFixed(1) + '</dd><dd>' + est.rows_per_day.toLocaleString() + '</dd><dd>' + fmtDur(est.min_detectable_outage_ms) + '</dd>' +
    '</dl>' +
    '<p class="profile-meta">' + est.remote_probes_per_s.toFixed(1) + ' probes/s go to public hosts.</p>' +
    notes.map(n => '<p class="note">' + esc(n) + '</p>').join('') +
    (acts.length ? '<div class="profile-acts">' + acts.join('') + '</div>' : '') +
    '</article>';
}

// renderProfileBanner says when the selected log range used more than one
// profile, since drop and blip counts depend on the settings they ran with.
function renderProfileBanner() {
  const el = $('profile-banner');
  if (!el) return;
  el.hidden = profileUsage.length < 2;
  if (el.hidden) return;
  el.innerHTML = '<strong>This range used ' + profileUsage.length + ' profiles.</strong> ' +
    profileUsage.map(u => esc(u.name) + ' ' + (u.share_pct < 1 ? '&lt;1%' : Math.round(u.share_pct) + '%')).join(', ') +
    '. Drop counts and brief probe failures depend on the profile, so compare ranges that used the same one.';
}

// setProfileMsg shows the outcome of the last profile change. tone is "warn",
// "bad" or "" for plain text.
function setProfileMsg(text, tone) {
  const el = $('profile-msg');
  el.textContent = text;
  el.className = 'profile-msg' + (tone ? ' ' + tone : '');
}

// scheduleProfileHistory reads the profile history after a switch. The server
// writes that history every two seconds, so a read sooner can miss the switch.
function scheduleProfileHistory() {
  setTimeout(fetchProfileHistory, 2500);
}

// activateProfile makes a profile the one that runs. The server saves the choice
// to config.json.
async function activateProfile(id) {
  setProfileMsg('Switching profile...');
  try {
    renderProfiles(await profileFetch('/api/profiles/' + encodeURIComponent(id) + '/activate', 'POST'));
    setProfileMsg('Now running ' + (activeProfile()?.name || id) + '.');
    scheduleProfileHistory();
  } catch (err) {
    setProfileMsg(err.message, 'bad');
    fetchProfiles();
  }
}

// duplicateProfile copies a built-in profile into a new custom one, which can
// then be switched to.
async function duplicateProfile(id) {
  const src = profileList.find(p => p.id === id);
  if (!src) return;
  let name = src.name + ' copy';
  for (let n = 2; profileList.some(p => p.name === name); n++) {
    name = src.name + ' copy ' + n;
  }
  setProfileMsg('Saving ' + name + '...');
  try {
    renderProfiles(await profileFetch('/api/profiles', 'POST', {
      name: name,
      description: 'Copy of ' + src.name + '.',
      mode: src.mode,
      intervals: src.intervals,
      timeouts_ms: src.timeouts_ms,
      targets: src.targets
    }));
    setProfileMsg('Saved ' + name + ' as a custom profile.');
  } catch (err) {
    setProfileMsg(err.message, 'bad');
    fetchProfiles();
  }
}

// reloadProfiles applies hand edits to config.json without a restart.
async function reloadProfiles() {
  try {
    const data = await profileFetch('/api/profiles/reload', 'POST');
    renderProfiles(data);
    const warnings = data.load_warnings || [];
    setProfileMsg(warnings.length ? warnings.join(' ') : 'config.json reloaded.', warnings.length ? 'warn' : '');
    scheduleProfileHistory();
  } catch (err) {
    setProfileMsg(err.message, 'bad');
  }
}

// setupProfiles wires the header switcher and the profiles panel. The panel's
// buttons are drawn by renderProfiles, so their clicks are caught on the grid.
function setupProfiles() {
  $('profile-select').addEventListener('change', e => activateProfile(e.target.value));
  $('profile-reload').addEventListener('click', reloadProfiles);
  $('profile-grid').addEventListener('click', e => {
    const btn = e.target.closest('button[data-act]');
    if (!btn) return;
    btn.disabled = true;
    if (btn.dataset.act === 'use') {
      activateProfile(btn.dataset.id);
    } else {
      duplicateProfile(btn.dataset.id);
    }
  });
  // The profile may have changed while this tab was hidden, so refresh on return.
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) {
      fetchProfiles();
      fetchProfileHistory();
    }
  });
  // Shares of the log range move as time passes, so the banner is refreshed too.
  setInterval(fetchProfileHistory, 30000);
}

function init() {
  setupTheme();
  setupExport();
  setupUpdateManager();
  setupResetManager();
  setupProfiles();
  setupMaintenance();

  ['drawer', 'export', 'update-modal', 'reset-modal', 'maintenance'].forEach(id => {
    const el = $(id);
    if (el) setupDialogBackdropDismiss(el);
  });

  $('pause').addEventListener('click', togglePause);
  $('notify').addEventListener('click', toggleNotify);
  fetchNotify();
  $('dr-close').addEventListener('click', () => $('drawer').close());

  const chartEl = $('chart');
  if (chartEl) {
    chartEl.addEventListener('pointermove', e => {
      const svg = $('plot');
      if (!svg) return;
      const b = svg.getBoundingClientRect();
      const x = (e.clientX - b.left) / b.width * CW;
      let i = Math.round((x - CL) / ((CW - CL - CR) / Math.max(1, live.length - 1)));
      i = Math.max(0, Math.min(live.length - 1, i));
      if (i !== hover) {
        hover = i;
        renderChart();
      }
    });
    chartEl.addEventListener('pointerleave', () => {
      hover = null;
      renderChart();
    });
  }

  const heatEl = $('heat');
  if (heatEl) {
    heatEl.addEventListener('pointermove', e => {
      const h = heatAt(e);
      const hl = $('hl');
      const ro = $('heat-readout');
      if (!h || !h.c) {
        if (hl) hl.setAttribute('width', 0);
        ro.textContent = h ? 'Later today. No data yet.' : 'Hover a block to read it.';
        return;
      }
      if (hl) {
        hl.setAttribute('x', (HL + h.col * CELL).toFixed(1));
        hl.setAttribute('y', HT + h.row * (ROWH + ROWG));
        hl.setAttribute('width', CELL.toFixed(1));
        hl.setAttribute('height', ROWH);
      }
      const c = h.c;
      const d = new Date(c.a);
      ro.textContent = DOW[d.getDay()] + ' ' + fmtD(c.a) + ', ' + fmtT(c.a).slice(0, 5) + ' to ' + fmtT(c.z).slice(0, 5) + ': ' + c.loss.toFixed(2) + '% loss' +
        (c.evs.length ? ', ' + c.evs.length + (c.evs.length > 1 ? ' drops' : ' drop') + ' (' + c.evs.map(v => fmtDur(v.dur)).join(', ') + ')' : ', no drops');
    });

    heatEl.addEventListener('pointerleave', () => {
      const hl = $('hl');
      if (hl) hl.setAttribute('width', 0);
    });

    heatEl.addEventListener('click', e => {
      const h = heatAt(e);
      if (h && h.c && h.c.evs.length) {
        openDrawer(h.c.evs[0].id);
      }
    });
  }

  document.querySelectorAll('.seg button').forEach(b => {
    b.addEventListener('click', () => {
      F.mode = b.dataset.mode;
      F.limit = 10;
      document.querySelectorAll('.seg button').forEach(x => {
        x.setAttribute('aria-pressed', String(x === b));
      });
      if (F.mode === 'fail') {
        fetchFailedSamples();
      } else if (F.mode === 'ip') {
        ipFamilyEvents = null;
        fetchIPFamilyEvents();
      }
      renderLog();
    });
  });

  [['f-range', 'range'], ['f-proto', 'proto'], ['f-cls', 'cls']].forEach(p => {
    $(p[0]).addEventListener('change', e => {
      F[p[1]] = e.target.value;
      F.limit = 10;
      if (p[1] === 'range' && F.mode === 'ip') {
        ipFamilyEvents = null;
        fetchIPFamilyEvents();
      }
      renderLog();
    });
  });

  $('f-range').addEventListener('change', fetchProfileHistory);

  $('more').addEventListener('click', () => {
    F.limit += 10;
    renderLog();
  });

  $('tbody').addEventListener('click', e => {
    const t = e.target.closest('tr[data-id]');
    if (t && t.dataset.id) {
      openDrawer(+t.dataset.id);
    }
  });

  const now = Date.now();
  for (let i = 0; i < 60; i++) {
    const ts = now - (59 - i) * 1000;
    const v = {};
    SER.forEach(s => { v[s.id] = undefined; }); // no data yet (null means a failed probe)
    live.push({ ts: ts, v: v });
  }

  renderStatus();
  renderTiles();
  renderChart();
  renderHeat();
  renderLog();

  fetchTargets();
  fetchStatus();
  fetchEvents();
  fetchProfiles();
  fetchProfileHistory();
  fetchRecentSamples();
  connectSSE();
  checkUpdateStatus();
  fetchHealth();
  setInterval(fetchHealth, 30000);
  setInterval(fetchIPFamilyEvents, 5000);

  setInterval(() => {
    if (!paused) {
      renderStatus();
      renderTiles();
      renderChart();
    }
  }, 1000);
}

document.addEventListener('DOMContentLoaded', init);
