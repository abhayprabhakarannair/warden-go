// Everything the page works out from what wardend sends; logic.test.ts tests it.

import { DAY, HOUR, MIN, at, bytes, clock, duration, list, ms, percent } from './format';
import type { Agent, Alert, CmdSpec, Device, Job, Link, LogEvent, Point, States, UsageRow } from './types';

// What a table has under a key that came from outside, and not what every object has, such as "constructor".
export const pick = <T>(from: Record<string, T>, key: string | undefined) => (key !== undefined && Object.hasOwn(from, key) ? from[key] : undefined);

export type Tone = 'good' | 'off' | 'info' | 'warn' | 'bad';

export const data = <M extends keyof States>(agent: Agent | undefined, module: M) => agent?.modules[module]?.data as States[M] | undefined;

export interface Placed extends Device { away?: boolean; via: string; why: string; chosen: string; until?: number; trouble?: string }

// The devices of an agent, each with the link its traffic takes and why.
export function devices(agent: Agent, jobs: Job[] = []): Placed[] {
  const links = data(agent, 'links');
  const online = new Set(links?.links.filter(l => l.status === 'online').map(l => l.name));
  const all = new Map<string, Device & { away?: boolean }>(Object.keys(links?.routes ?? {}).map(ip => [ip, { ip, away: true }]));
  for (const d of data(agent, 'devices')?.devices ?? []) all.set(d.ip, d);
  return [...all.values()].map(d => {
    const route = links?.routes?.[d.ip], prefer = links?.prefer?.[d.ip];
    let via = links?.active ?? '', why = '', trouble;
    if (route?.active) { via = route.link; why = 'chosen'; }
    else if (route) trouble = online.has(route.link) ? 'bad' : 'down';
    else if (prefer && online.has(prefer)) { via = prefer; why = 'its usual link'; }
    const back = route && jobs.find(j => j.back && j.enabled && j.agent === agent.name && j.args.device === d.ip);
    return { ...d, via, why, trouble, chosen: route?.link ?? 'auto', until: back?.next };
  });
}

const offline: Record<string, Power> = { suspend: 'asleep', shutdown: 'off', reboot: 'restarting', stop: 'stopped', never: 'new' };
export type Power = 'on' | 'asleep' | 'off' | 'restarting' | 'waking' | 'stopped' | 'new' | 'lost' | 'unknown';
export interface Box { name: string; power: Power; since: number; agent?: Agent; waker?: string }

// Why a device is on the link it is on. A choice that can't be followed right now is still what counts later.
export function reason(d: Placed, now: number) {
  const until = d.until ? `until ${at(d.until, now)}` : '';
  return d.trouble ? `set to ${d.chosen}${until && ` ${until}`}, but it is ${d.trouble}` : until || d.why;
}

// Agents and the machines that can be woken are often the same thing; this is each of them once.
export function machines(agents: Agent[]): Box[] {
  const out = new Map<string, Box>(agents.map(a => [a.name, { name: a.name, agent: a, power: a.online ? 'on' : (pick(offline, a.reason) ?? 'lost'), since: a.seen }]));
  for (const waker of agents) {
    for (const m of data(waker, 'wake')?.machines ?? []) {
      const power = waker.online && ['on', 'off', 'waking'].includes(m.power) ? (m.power as Power) : 'unknown';
      const box = out.get(m.name) ?? { name: m.name, power, since: m.since };
      out.set(m.name, {
        ...box, waker: waker.online ? waker.name : box.waker,
        ...(power === 'waking' && !box.agent?.online && { power, since: m.since }),
      });
    }
  }
  return [...out.values()].sort((a, b) => a.name.localeCompare(b.name));
}

export const linkTone = (l: Link): Tone => (l.status !== 'online' ? 'bad' : l.degraded ? 'warn' : 'good');
export const linkWord = (l: Link) => (l.status === 'offline' ? 'down' : l.status !== 'online' ? l.status : l.degraded ? 'bad' : '');

// Whoever uses it may turn it off or close its lid, so its silence is no alarm; wardend sees it the same way.
export const sleeps = (a: Agent | undefined) => offers(a, 'suspend');

const silent: Record<string, string> = { shutdown: 'is off', reboot: 'is restarting', stop: 'has stopped reporting', suspend: 'is asleep' };

// The one sentence at the top, from what is true now; alerts only come minutes later. Muting a problem takes its alarm
// away, not the fact that the link in use is poor.
export function headline(live: boolean, agents: Agent[], alerts: Alert[]): { tone: Tone; text: string } {
  if (!live) return { tone: 'off', text: 'No connection to the server' };
  if (!agents.length) return { tone: 'off', text: 'No agents yet' };
  const open = alerts.filter(a => !a.closed), muted = new Set(open.filter(a => a.muted).map(a => a.key));
  const rank: Tone[] = ['good', 'info', 'off', 'warn', 'bad'];
  const all: { tone: Tone; said: string[] }[] = [], gone = new Set<string>();
  for (const a of agents) {
    let tone: Tone = 'good';
    const said: string[] = [], worse = (t: Tone) => { if (rank.indexOf(t) > rank.indexOf(tone)) tone = t; };
    const links = data(a, 'links');
    if (!a.online) {
      if (!links && (sleeps(a) || !['lost', 'stop'].includes(a.reason ?? '') || muted.has(`${a.name}/offline`))) continue;
      worse(a.reason === 'lost' ? 'bad' : 'off');
      gone.add(`${a.name}/offline`);
      all.push({ tone, said: [`${a.name} ${pick(silent, a.reason) ?? 'is not answering'}`] });
      continue;
    }
    if (!links) continue;
    if (!links.active) { all.push({ tone: 'bad', said: ['No internet'] }); continue; }
    const down = links.links.filter(l => l.status !== 'online' && !muted.has(`${a.name}/link:${l.name}`)).map(l => l.name);
    const bad = links.links.filter(l => linkTone(l) === 'warn' && !muted.has(`${a.name}/degraded:${l.name}`)).map(l => l.name);
    if (down.length || bad.length) worse('warn');
    const poor = links.links.some(l => l.name === links.active && l.degraded);
    if (poor) worse('info');
    said.push(`Internet is ${poor ? 'poor' : 'fine'} on ${links.active}`);
    const others = bad.filter(n => n !== links.active);
    if (others.length) said.push(`${list(others)} ${others.length > 1 ? 'are' : 'is'} bad`);
    if (down.length) said.push(`${list(down)} ${down.length > 1 ? 'are' : 'is'} down`);
    all.push({ tone, said });
  }
  // The worst first. Problems it doesn't name are counted, and listed under it.
  const said = all.sort((a, b) => rank.indexOf(b.tone) - rank.indexOf(a.tone)).flatMap(x => x.said);
  const rest = open.filter(a => !a.muted), others = rest.filter(a => !gone.has(a.key) && !/\/(internet|(link|degraded):.*)$/.test(a.key)).length;
  const tones = [...all.map(x => x.tone), ...rest.map((a): Tone => (a.severity === 'critical' ? 'bad' : 'warn'))];
  const tone = rank[Math.max(0, ...tones.map(t => rank.indexOf(t)))]!;
  if (said.length && others) said.push(`${others} other problem${others > 1 ? 's' : ''}`);
  if (!said.length) {
    if (agents.every(a => a.reason === 'never')) return { tone: 'off', text: 'Waiting for the first agent to connect' };
    said.push(rest.length > 1 ? `${rest.length} problems` : (rest[0]?.text ?? (open.length ? 'Nothing else is wrong' : 'Everything is fine')));
  }
  return { tone, text: said.join('. ') };
}

// The day the billing month began and the day it ends.
export function cycle(link: Pick<Link, 'cycle_day'>, now: Date) {
  const day = Math.max(link.cycle_day || 1, 1);
  let start = new Date(now.getFullYear(), now.getMonth(), day);
  if (start > now) start = new Date(now.getFullYear(), now.getMonth() - 1, day);
  return { start, end: new Date(start.getFullYear(), start.getMonth() + 1, day) };
}

// Where a link's data allowance stands, and by how much it will be passed at the pace so far.
export function allowance(link: Pick<Link, 'cap_bytes' | 'cycle_day'>, used: number, now: Date) {
  const { start, end } = cycle(link, now);
  if (!link.cap_bytes) return { start, end, over: 0, past: 0 };
  const gone = (+now - +start) / (+end - +start);
  // A day or two says nothing about a month.
  const pace = gone > 0.1 ? used / gone : 0;
  return { start, end, pct: (used / link.cap_bytes) * 100, over: Math.max(0, pace - link.cap_bytes), past: Math.max(0, used - link.cap_bytes) };
}

export type Health = '' | 'ok' | 'bad' | 'down';

// How a link did over time, in n equal parts; '' where nothing is known.
export function health(series: Record<string, Point[]> | undefined, name: string, from: number, to: number, n: number): Health[] {
  const rank: Health[] = ['', 'ok', 'bad', 'down'], out: Health[] = Array(n).fill('');
  const mark = (kind: string, judge: (v: number) => Health) => {
    for (const [t, v] of series?.[`${kind}:${name}`] ?? []) {
      const i = Math.min(n - 1, Math.max(0, Math.floor(((t - from) / (to - from)) * n)));
      if (rank.indexOf(judge(v)) > rank.indexOf(out[i]!)) out[i] = judge(v);
    }
  };
  mark('up', v => (v < 0.95 ? 'down' : 'ok'));
  // 5 % and 300 ms are where the agent calls a link bad: internal/modules/links.go
  mark('loss', v => (v >= 5 ? 'bad' : ''));
  mark('latency', v => (v >= 300 ? 'bad' : ''));
  return out;
}

// The same in words.
export function healthText(parts: Health[], hours: number) {
  if (parts.every(p => !p)) return 'nothing measured yet';
  const lasted = (h: Health) => (parts.filter(p => p === h).length / parts.length) * hours * HOUR;
  const said = [lasted('down') && `down for up to ${duration(lasted('down'))}`, lasted('bad') && `bad for up to ${duration(lasted('bad'))}`];
  return said.filter(Boolean).join(', ') || 'no trouble';
}

// What an event carries comes from the agent, so it can be anything.
type Data = Record<string, unknown>;
const num = (v: unknown) => (typeof v === 'number' ? v : undefined);
const word = (v: unknown, or: string) => (v == null || v === '' || typeof v === 'object' ? or : `${v}`);
const link = (d: Data) => word(d.link, 'a link'), dev = (d: Data) => word(d.name || d.ip, 'a device'), machine = (d: Data) => word(d.machine, 'a machine');
const after = (d: Data) => (num(d.after_s) ? duration(num(d.after_s)! * 1000) : '');

const events: Record<string, (d: Data) => [Tone, string]> = {
  agent_online: d => ['good', `came online${after(d) && ` after ${after(d)}`}`],
  agent_offline: d => {
    if (d.reason === 'lost') return ['bad', 'stopped answering'];
    return ['off', pick({ suspend: 'went to sleep', shutdown: 'shut down', reboot: 'is restarting' }, word(d.reason, '')) ?? 'agent stopped'];
  },
  agent_token_created: d => ['info', `got a new token from ${word(d.by, 'someone')}`],
  agent_removed: d => ['info', `was removed by ${word(d.by, 'someone')}`],
  link_up: d => ['good', `${link(d)} is back`],
  link_down: d => ['bad', `${link(d)} went down`],
  link_degraded: d => ['warn', [`${link(d)} is up but bad`, num(d.loss_pct) && `${percent(num(d.loss_pct))} loss`, num(d.latency_ms) && ms(num(d.latency_ms))].filter(Boolean).join(', ')],
  link_recovered: d => ['good', `${link(d)} is good again`],
  device_joined: d => ['info', `${dev(d)} joined`],
  device_left: d => ['off', `${dev(d)} left`],
  machine_on: d => ['good', `${machine(d)} is on${after(d) && `, ${after(d)} after being woken`}`],
  machine_off: d => ['off', `${machine(d)} is off`],
  wake_failed: d => ['bad', `${machine(d)} did not wake up`],
  power_failed: d => ['bad', `${word(d.action, 'power command')} failed: ${word(d.error, 'no reason given')}`],
  ups_battery: d => ['warn', `on battery${num(d.charge_pct) == null ? '' : ` at ${percent(num(d.charge_pct))}`}`],
  ups_low: () => ['bad', 'battery nearly empty'],
  ups_mains: () => ['good', 'back on mains power'],
  job_failed: d => ['bad', `scheduled ${word(d.command, 'command')} ${word(d.result, 'failed')}`],
};
// What an agent can do, as people say it.
const actions: Record<string, string> = { suspend: 'Sleep', shutdown: 'Shut down', reboot: 'Restart', wake: 'Wake a machine', route: 'Move a device' };
export const action = (name: string) => pick(actions, name) ?? name;

// An event as tone and text. One this page doesn't know still shows, as it came.
export function describe(e: Pick<LogEvent, 'kind' | 'data'>): [Tone, string] {
  const d = e.data ?? {};
  return pick(events, e.kind)?.(d) ?? ['info', [e.kind.replaceAll('_', ' '), ...Object.values(d).map(v => word(v, '…'))].join(' ')];
}

export function commandText(name: string, args: Record<string, string>, agent?: Agent) {
  const box = agent?.name ?? 'a machine';
  const power = pick({ suspend: `put ${box} to sleep`, shutdown: `shut ${box} down`, reboot: `restart ${box}` }, name);
  if (power) return power;
  if (name === 'wake') return `wake ${args.machine}`;
  if (name !== 'route') return [name, ...Object.values(args)].join(' ');
  const device = (agent && data(agent, 'devices')?.devices.find(d => d.ip === args.device)?.name) || args.device;
  return args.link === 'auto' ? `${device} back to automatic` : `${device} over ${args.link}`;
}

export const offers = (agent: Agent | undefined, name: CmdSpec['name']) => !!agent?.commands.some(c => c.name === name);

const repeats = { daily: ['*', 'Every day'], weekdays: ['1-5', 'Weekdays'], weekends: ['0,6', 'Weekends'] } as const;
export type Repeat = keyof typeof repeats;
export function cron(repeat: Repeat, time: string) {
  const [h, m] = time.split(':').map(Number);
  return `${m} ${h} * * ${repeats[repeat][0]}`;
}
export function cronText(c: string) {
  const [, m, h, days] = /^(\d+) (\d+) \* \* (\S+)$/.exec(c) ?? [];
  const repeat = Object.values(repeats).find(r => r[0] === days);
  return repeat ? `${repeat[1]} at ${clock(+new Date(2000, 0, 1, Number(h), Number(m)))}` : c;
}

// How far over its allowance a link is or will go, in words.
export const overText = ({ past, over }: { past: number; over: number }, end: string) => (past > 0 ? `${bytes(past)} over` : over > 0 ? `On pace to go ${bytes(over)} over by ${end}` : '');

// Round steps for a value axis from 0 to at least max.
export function ticks(max: number, want = 4) {
  if (!(max > 0)) max = 1;
  const raw = max / want, mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map(m => m * mag).find(s => s >= raw * 0.999)!;
  const n = Math.ceil(max / step - 1e-9);
  return Array.from({ length: n + 1 }, (_, i) => +(i * step).toPrecision(12));
}

const steps = [5 * MIN, 10 * MIN, 30 * MIN, HOUR, 2 * HOUR, 3 * HOUR, 6 * HOUR, 12 * HOUR, DAY, 2 * DAY, 5 * DAY, 7 * DAY, 14 * DAY, 30 * DAY];
// Round local times between two times.
export function timeTicks(from: number, to: number, want: number) {
  const step = steps.find(s => (to - from) / s <= want) ?? 60 * DAY;
  const out: number[] = [], day = new Date(from);
  day.setHours(0, 0, 0, 0);
  for (; +day <= to; day.setDate(day.getDate() + Math.max(1, step / DAY))) {
    // Counted from each midnight by the clock on the wall, so a clock change doesn't shift the rest.
    for (let m = 0; m < DAY; m += step) {
      const t = +new Date(day.getFullYear(), day.getMonth(), day.getDate(), 0, m / MIN);
      if (t >= from && t <= to && t !== out.at(-1)) out.push(t);
    }
  }
  return { step, list: out };
}

// Splits points where one or more steps are missing, so a gap in the data is a gap in the line.
export function runs(points: Point[], step: number) {
  const out: Point[][] = [];
  let last = -Infinity;
  for (const p of points) {
    if (p[0] - last > step * 2.5) out.push([]);
    out.at(-1)!.push(p);
    last = p[0];
  }
  return out;
}

// The index of the time nearest to t, or -1 if none is within reach. The times are in order.
export function nearest(times: number[], t: number, reach: number) {
  let low = 0, high = times.length;
  while (low < high) { const mid = (low + high) >> 1; if (times[mid]! < t) low = mid + 1; else high = mid; }
  const best = low > 0 && (low === times.length || t - times[low - 1]! < times[low]! - t) ? low - 1 : low;
  return best < times.length && Math.abs(times[best]! - t) <= reach ? best : -1;
}

export interface Day { date: Date; values: number[] }
const two = (n: number) => `${n}`.padStart(2, '0');

// Daily usage rows as one entry per day with every link, days without traffic included.
export function perDay(rows: UsageRow[], links: string[], days: number, now: Date): Day[] {
  const by = new Map(rows.map(r => [`${r.day} ${r.link}`, r.rx + r.tx]));
  return Array.from({ length: days }, (_, i) => {
    const d = new Date(now.getFullYear(), now.getMonth(), now.getDate() - (days - 1 - i));
    const day = `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;
    return { date: d, values: links.map(l => by.get(`${day} ${l}`) ?? 0) };
  });
}
