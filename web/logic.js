// Everything the page works out without touching the DOM; logic.test.js tests it.

const units = (list, base, digits) => n => {
  if (n == null || !isFinite(n)) return '–';
  let i = 0;
  while (Math.abs(n) >= base && i < list.length - 1) { n /= base; i++; }
  const round = i === 0 || n >= 99.95 ? Math.round(n) : +n.toFixed(digits);
  return round >= base && i < list.length - 1 ? `1 ${list[i + 1]}` : `${round} ${list[i]}`;
};
export const bytes = units(['B', 'kB', 'MB', 'GB', 'TB', 'PB'], 1000, 1);
// Memory is sold in powers of two, whatever the label says.
export const memory = units(['B', 'KB', 'MB', 'GB', 'TB'], 1024, 0);
export const bits = units(['bit/s', 'kbit/s', 'Mbit/s', 'Gbit/s'], 1000, 1);
export const percent = n => n == null ? '–' : `${n < 10 ? +n.toFixed(1) : Math.round(n)} %`;
export const ms = n => n == null ? '–' : `${Math.round(n)} ms`;
export const degrees = n => n == null ? '–' : `${Math.round(n)} °C`;
export const plain = n => n == null ? '–' : `${+n.toFixed(2)}`;

export function duration(millis) {
  const s = Math.max(0, Math.round(millis / 1000));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  if (s < 86400) { const m = Math.floor(s % 3600 / 60); return `${Math.floor(s / 3600)} h${m ? ` ${m} min` : ''}`; }
  const h = Math.floor(s % 86400 / 3600);
  return `${Math.floor(s / 86400)} d${h ? ` ${h} h` : ''}`;
}
export const ago = (t, now) => now - t < 10_000 ? 'just now' : `${duration(now - t)} ago`;

export const data = (agent, module) => agent?.modules?.[module]?.data;

const isBad = l => l.status === 'online' && l.degraded;

// The devices of an agent, each with the link its traffic takes and why.
export function devices(agent, jobs = []) {
  const links = data(agent, 'links');
  const online = new Set((links?.links ?? []).filter(l => l.status === 'online').map(l => l.name));
  const here = data(agent, 'devices')?.devices ?? [];
  const away = Object.keys(links?.routes ?? {}).filter(ip => !here.some(d => d.ip === ip)).map(ip => ({ ip, away: true }));
  return [...here, ...away].map(d => {
    const route = links?.routes?.[d.ip], prefer = links?.prefer?.[d.ip];
    let via = links?.active ?? '', why = '';
    if (route) {
      if (route.active) { via = route.link; why = 'chosen'; } else why = `chosen ${route.link} is ${online.has(route.link) ? 'bad' : 'down'}`;
    } else if (prefer && online.has(prefer)) { via = prefer; why = 'its usual link'; }
    const back = route && jobs.find(j => j.enabled && isReturn(j) && j.agent === agent.name && j.args.device === d.ip);
    return { ...d, via, why, chosen: route?.link ?? 'auto', until: back?.next };
  });
}

// Whether a job is the end of a timed route.
export const isReturn = j => j.name === 'route' && !j.cron && j.args.link === 'auto';

// Agents and the machines that can be woken are often the same thing; this is each of them once.
export function machines(agents) {
  const out = new Map(agents.map(a => [a.name, { name: a.name, agent: a, power: a.online ? 'on' : { suspend: 'asleep', shutdown: 'off', reboot: 'restarting', stop: 'stopped', never: 'new' }[a.reason] ?? 'lost', since: a.seen }]));
  for (const waker of agents) {
    for (const m of data(waker, 'wake')?.machines ?? []) {
      const known = out.get(m.name);
      const state = { waker: waker.online ? waker.name : undefined };
      if (!known) out.set(m.name, { name: m.name, power: waker.online && m.power || 'unknown', since: m.since, ...state });
      else Object.assign(known, state, !known.agent.online && m.power === 'waking' && { power: 'waking', since: m.since });
    }
  }
  return [...out.values()].sort((a, b) => a.name.localeCompare(b.name));
}

const list = names => names.length < 2 ? names.join('') : `${names.slice(0, -1).join(', ')} and ${names.at(-1)}`;

// The one sentence at the top, from what is true now; alerts only come minutes later. Muted problems don't count.
export function headline({ live, agents, alerts }) {
  if (!live) return { tone: 'off', text: 'No connection to the control plane' };
  if (!agents.length) return { tone: 'off', text: 'No agents yet' };
  const open = alerts.filter(a => !a.closed), muted = new Set(open.filter(a => a.muted).map(a => a.key));
  const rank = { good: 0, off: 1, warn: 2, bad: 3 };
  let tone = 'good';
  const said = [], worse = t => { if (rank[t] > rank[tone]) tone = t; };
  for (const a of agents) {
    const links = data(a, 'links');
    if (!links) continue;
    if (!a.online) {
      worse(a.reason === 'lost' ? 'bad' : 'off');
      said.push(`${a.name} ${{ shutdown: 'is off', reboot: 'is restarting', stop: 'has its agent stopped', suspend: 'is asleep' }[a.reason] ?? 'is not answering'}`);
      continue;
    }
    if (!links.active) { worse('bad'); said.push('No internet'); continue; }
    const down = links.links.filter(l => l.status !== 'online' && !muted.has(`${a.name}/link:${l.name}`)).map(l => l.name);
    const bad = links.links.filter(l => isBad(l) && !muted.has(`${a.name}/degraded:${l.name}`)).map(l => l.name);
    const poor = bad.includes(links.active);
    if (down.length || bad.length) worse('warn');
    said.push(`Internet is ${poor ? 'poor' : 'fine'} on ${links.active}`);
    const others = bad.filter(n => n !== links.active);
    if (others.length) said.push(`${list(others)} ${others.length > 1 ? 'are' : 'is'} bad`);
    if (down.length) said.push(`${list(down)} ${down.length > 1 ? 'are' : 'is'} down`);
  }
  // Problems the sentence above doesn't name are listed under it.
  const rest = open.filter(a => !a.muted);
  for (const a of rest) worse(a.severity === 'critical' ? 'bad' : 'warn');
  if (!said.length) {
    if (agents.every(a => a.reason === 'never')) return { tone: 'off', text: 'Waiting for the first agent to connect' };
    said.push(rest.length ? rest.length > 1 ? `${rest.length} problems` : rest[0].text : 'Everything is fine');
  }
  return { tone, text: said.join('. ') };
}

// The day the billing month began and the day it ends.
export function cycle(link, now = new Date()) {
  const day = Math.max(link.cycle_day || 1, 1);
  let start = new Date(now.getFullYear(), now.getMonth(), day);
  if (start > now) start = new Date(now.getFullYear(), now.getMonth() - 1, day);
  return { start, end: new Date(start.getFullYear(), start.getMonth() + 1, day) };
}

// Where a link's data allowance stands, and by how much it will be passed at the pace so far.
export function allowance(link, used, now = new Date()) {
  const { start, end } = cycle(link, now);
  if (!link.cap_bytes) return { start, end };
  const gone = (now - start) / (end - start);
  // A day or two says nothing about a month.
  const pace = gone > 0.1 ? used / gone : null;
  return { start, end, pct: used / link.cap_bytes * 100, over: pace > link.cap_bytes ? pace - link.cap_bytes : 0 };
}

// How a link did over time, in n equal parts: ok, bad, down, or '' where nothing is known.
export function health(series, name, from, to, n) {
  const at = kind => series?.[`${kind}:${name}`] ?? [];
  const out = Array(n).fill(''), rank = { '': 0, ok: 1, bad: 2, down: 3 };
  const mark = (t, s) => { const i = Math.min(n - 1, Math.max(0, Math.floor((t - from) / (to - from) * n))); if (rank[s] > rank[out[i]]) out[i] = s; };
  for (const [t, v] of at('up')) mark(t, v < 0.95 ? 'down' : 'ok');
  for (const [t, v] of at('loss')) if (v >= 5) mark(t, 'bad');
  for (const [t, v] of at('latency')) if (v >= 300) mark(t, 'bad');
  return out;
}

// The same in words.
export function healthText(parts, hours) {
  const each = hours / parts.length * 3600e3, count = s => parts.filter(p => p === s).length;
  if (!count('ok') && !count('bad') && !count('down')) return 'nothing measured yet';
  const said = [count('down') && `down for up to ${duration(count('down') * each)}`, count('bad') && `bad for up to ${duration(count('bad') * each)}`].filter(Boolean);
  return said.length ? said.join(', ') : 'no trouble';
}

const link = d => d.link ?? 'a link', dev = d => d.name || d.ip || 'a device';
const events = {
  agent_online: d => ['good', `came online${d.after_s ? ` after ${duration(d.after_s * 1000)}` : ''}`],
  agent_offline: d => d.reason === 'lost' ? ['bad', 'stopped answering'] : ['off', { suspend: 'went to sleep', shutdown: 'shut down', reboot: 'is restarting' }[d.reason] ?? 'agent stopped'],
  agent_token_created: d => ['info', `got a new token from ${d.by}`],
  agent_removed: d => ['info', `was removed by ${d.by}`],
  link_up: d => ['good', `${link(d)} is back`],
  link_down: d => ['bad', `${link(d)} went down`],
  link_degraded: d => ['warn', `${link(d)} is up but bad${d.loss_pct ? `, ${percent(d.loss_pct)} loss` : ''}${d.latency_ms ? `, ${ms(d.latency_ms)}` : ''}`],
  link_recovered: d => ['good', `${link(d)} is good again`],
  device_joined: d => ['info', `${dev(d)} joined`],
  device_left: d => ['off', `${dev(d)} left`],
  machine_on: d => ['good', `${d.machine} is on${d.after_s ? `, ${duration(d.after_s * 1000)} after being woken` : ''}`],
  machine_off: d => ['off', `${d.machine} is off`],
  wake_failed: d => ['bad', `${d.machine} did not wake up`],
  power_failed: d => ['bad', `${d.action} failed: ${d.error}`],
  ups_battery: d => ['warn', `on battery${d.charge_pct != null ? ` at ${percent(d.charge_pct)}` : ''}`],
  ups_low: () => ['bad', 'battery nearly empty'],
  ups_mains: () => ['good', 'back on mains power'],
  job_failed: d => ['bad', `scheduled ${d.command} ${d.result}`],
};
// An event as [tone, text]. One this page doesn't know still shows, as it came.
export const describe = e => events[e.kind]?.(e.data) ?? ['info', `${e.kind.replaceAll('_', ' ')} ${Object.values(e.data).join(' ')}`];

export function commandText(name, args, agent) {
  const device = agent && devices(agent).find(d => d.ip === args.device);
  switch (name) {
    case 'route': return args.link === 'auto' ? `${device?.name || args.device} back to automatic` : `${device?.name || args.device} over ${args.link}`;
    case 'wake': return `wake ${args.machine}`;
    default: return [name, ...Object.values(args)].join(' ');
  }
}

const two = n => String(n).padStart(2, '0');
export function cron(repeat, time) {
  const [h, m] = time.split(':').map(Number);
  return `${m} ${h} * * ${{ daily: '*', weekdays: '1-5', weekends: '0,6' }[repeat]}`;
}
export function cronText(c) {
  const m = /^(\d+) (\d+) \* \* (\*|1-5|0,6)$/.exec(c);
  return m ? `${{ '*': 'Every day', '1-5': 'Weekdays', '0,6': 'Weekends' }[m[3]]} at ${two(m[2])}:${two(m[1])}` : c;
}

// Round steps for a value axis from 0 to at least max.
export function ticks(max, want = 4) {
  if (!(max > 0)) max = 1;
  const raw = max / want, mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map(m => m * mag).find(s => s >= raw * 0.999);
  const n = Math.ceil(max / step - 1e-9);
  return Array.from({ length: n + 1 }, (_, i) => +(i * step).toPrecision(12));
}

const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR;
// Round local times between two times.
export function timeTicks(from, to, want) {
  const step = [5 * MIN, 10 * MIN, 30 * MIN, HOUR, 2 * HOUR, 3 * HOUR, 6 * HOUR, 12 * HOUR, DAY, 2 * DAY, 5 * DAY, 7 * DAY, 14 * DAY, 30 * DAY].find(s => (to - from) / s <= want) ?? 60 * DAY;
  const out = [], day = new Date(from);
  day.setHours(0, 0, 0, 0);
  for (; day <= to; day.setDate(day.getDate() + Math.max(1, step / DAY))) {
    // Counted from each midnight by the clock on the wall, so a clock change doesn't shift the rest.
    for (let m = 0; m < DAY; m += step) {
      const t = +new Date(day.getFullYear(), day.getMonth(), day.getDate(), 0, m / MIN);
      if (t >= from && t <= to && t !== out.at(-1)) out.push(t);
    }
  }
  return { step, list: out };
}

// Splits points where one or more steps are missing, so a gap in the data is a gap in the line.
export function runs(points, step) {
  const out = [];
  let last = -Infinity;
  for (const p of points) {
    if (p[0] - last > step * 2.5) out.push([]);
    out.at(-1).push(p);
    last = p[0];
  }
  return out;
}

// The index of the point nearest to t, or -1 if none is within reach.
export function nearest(points, t, reach) {
  let low = 0, high = points.length;
  while (low < high) { const mid = (low + high) >> 1; if (points[mid][0] < t) low = mid + 1; else high = mid; }
  const best = low > 0 && (low === points.length || t - points[low - 1][0] < points[low][0] - t) ? low - 1 : low;
  return points[best] && Math.abs(points[best][0] - t) <= reach ? best : -1;
}

// Daily usage rows as one entry per day with every link, days without traffic included.
export function perDay(rows, links, days, now = new Date()) {
  const by = new Map(rows.map(r => [`${r.day} ${r.link}`, r.rx + r.tx]));
  return Array.from({ length: days }, (_, i) => {
    const d = new Date(now.getFullYear(), now.getMonth(), now.getDate() - (days - 1 - i));
    const day = `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;
    return { date: d, values: links.map(l => by.get(`${day} ${l}`) ?? 0) };
  });
}
