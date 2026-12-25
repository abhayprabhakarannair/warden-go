// The page's side of wardend: what it last said, and what can be asked of it.

import { SvelteMap, SvelteSet } from 'svelte/reactivity';
import { MIN, duration, upper } from './format';
import { commandText, data, linkWord, type Placed } from './logic';
import type { Agent, Alert, Command, Job, LogEvent, Said, User } from './types';

const SILENCE = 40_000; // the server says something at least every 15 s
const EVENTS = 100, COMMANDS = 50; // how many hello brings

interface Toast { text: string; bad?: boolean; undo?: () => void }
interface Move { agent: string; ip: string; link: string; minutes: number }

export const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

// Adds rows to a list, newest first; a row that is already there is replaced.
const merge = <T extends { id: string | number; at: number }>(old: T[], more: T[]) =>
  [...new Map([...old, ...more].map(x => [x.id, x])).values()].sort((a, b) => b.at - a.at);

// Nobody knows then whether what was asked has happened: moving the very device in one's hand cuts its connection.
class NoAnswer extends Error {}

// The same for a new start of a list. If it doesn't reach the old one, something in between is missing, and the old goes.
function renew<T extends { id: string | number; at: number }>(old: T[], start: T[], had: boolean, full: number): [T[], boolean] {
  const known = new Set(old.map(x => x.id));
  return start.length >= full && start.some(x => known.has(x.id)) ? [merge(old, start), had] : [start, start.length >= full];
}

function stored(): Move[] {
  try {
    const list: unknown = JSON.parse(localStorage.getItem('moves') ?? '[]');
    return Array.isArray(list) ? list : [];
  } catch { return []; }
}

export class Home {
  user = $state.raw<User>();
  events = $state.raw<LogEvent[]>([]);
  commands = $state.raw<Command[]>([]);
  jobs = $state.raw<Job[]>([]);
  alerts = $state.raw<Alert[]>([]);
  zone = $state('');
  offset = $state(0);
  moreEvents = $state(false);
  moreCommands = $state(false);
  live = $state(false);
  loggedOut = $state(false);
  why = $state(''); // why someone was logged out
  now = $state(Date.now()); // the server's clock, as of the last tick
  checking = $state(false); // not live, but only just noticed, as when a phone is unlocked
  seen = $state(0); // when the server last said something, by its clock
  toast = $state.raw<Toast>();
  token = $state.raw<{ agent: string; token: string }>(); // shown once, whatever page is open
  recent = $state.raw(stored()); // the last moves made in this browser, offered again with one tap
  readonly busy = new SvelteSet<string>(); // what was asked and not answered yet, so that nobody asks twice

  #agents = new SvelteMap<string, Agent>();
  agents = $derived([...this.#agents.values()].sort((a, b) => a.name.localeCompare(b.name)));
  open = $derived(this.alerts.filter(a => !a.closed));
  admin = $derived(this.user?.role === 'admin');
  // The server's time zone, if it isn't the one of whoever looks.
  otherZone = $derived(this.offset === -new Date(this.now).getTimezoneOffset() ? '' : this.zone);

  #source?: EventSource;
  #version = '';
  #skew = 0; // how far the server's clock is ahead
  #heard = 0; // when the connection was tried or last said something, by our clock
  #tried = 0;
  #hush?: ReturnType<typeof setTimeout>;

  start() {
    this.checking = true;
    this.#connect();
    setInterval(this.tick, 5000);
  }

  // Makes "3 min ago" go on. A connection can also die without a word, and so can the browser's own retrying.
  tick = () => {
    if (document.hidden) return;
    this.now = Date.now() + this.#skew;
    if (Date.now() - this.#tried > 3000) this.checking = false;
    const dead = this.#source?.readyState === EventSource.CLOSED || Date.now() - this.#heard > SILENCE;
    if (this.loggedOut || !dead || Date.now() - this.#tried < 5000) return;
    this.checking = this.live;
    this.live = false;
    this.#connect();
  };

  agent = (name: string) => this.#agents.get(name);
  // Whether what an agent last said is how things are now.
  fresh = (a: Agent | undefined) => this.live && !!a?.online;

  #connect() {
    this.#source?.close();
    const source = (this.#source = new EventSource('api/stream'));
    this.#tried = this.#heard = Date.now();
    const on = <K extends keyof Said>(kind: K, take: (said: Said[K]) => void) =>
      source.addEventListener(kind, e => {
        this.#heard = Date.now();
        take(JSON.parse(e.data));
        this.now = this.seen = Date.now() + this.#skew;
      });
    on('hello', d => {
      if ((this.#version ||= d.version) !== d.version && !this.token) return location.reload(); // a token would be lost
      this.#skew = d.now - Date.now();
      this.#agents.clear();
      for (const a of d.agents) this.#agents.set(a.name, a);
      ({ user: this.user, zone: this.zone, offset: this.offset, jobs: this.jobs, alerts: this.alerts } = d);
      [this.events, this.moreEvents] = renew(this.events, d.events, this.moreEvents, EVENTS);
      [this.commands, this.moreCommands] = renew(this.commands, d.commands, this.moreCommands, COMMANDS);
      this.live = true;
      this.checking = false;
      this.loggedOut = false;
    });
    on('beat', () => {});
    on('agent', a => this.#agents.set(a.name, a));
    on('module', ({ agent, name, module }) => {
      const a = this.#agents.get(agent);
      if (a) this.#agents.set(agent, { ...a, modules: { ...a.modules, [name]: module } });
    });
    on('removed', name => this.#agents.delete(name));
    on('event', e => { this.events = merge(this.events, [e]); });
    on('command', c => { this.commands = merge(this.commands, [c]); });
    on('jobs', j => { this.jobs = j; });
    on('alerts', a => { this.alerts = a; });
    source.onerror = () => {
      if (source !== this.#source) return;
      this.live = this.checking = false;
      // Refused, not just cut off: this finds out whether we are logged out. If not, tick tries again.
      if (source.readyState === EventSource.CLOSED) this.call('GET', 'api/usage?agent=-').catch(() => {});
    };
  }

  async call<T>(method: string, path: string, body?: object): Promise<T> {
    let r: Response;
    try {
      r = await fetch(path, {
        method, signal: AbortSignal.timeout(25_000),
        ...(body && { body: JSON.stringify(body), headers: { 'Content-Type': 'application/json' } }),
      });
    } catch (cause) { throw new NoAnswer('the server is not answering', { cause }); }
    const out = await r.json().catch(() => undefined);
    if (r.status === 401 && path !== 'api/login' && !this.loggedOut) this.#leave(this.user ? 'Your session has ended. Log in again.' : '');
    // Something in between, a proxy for one, answers in the server's place.
    if (r.ok ? out === undefined : r.status >= 502 && r.status <= 504) throw new NoAnswer('the server is not answering');
    if (!r.ok) throw new Error(out?.error ?? `HTTP ${r.status}`);
    return out;
  }

  // A call whose failure is only worth a message.
  attempt = <T>(method: string, path: string, body?: object) =>
    this.call<T>(method, path, body).catch((e: unknown) => this.say(`${upper(message(e))}.`, true));

  async login(name: string, password: string) {
    this.user = await this.call<User>('POST', 'api/login', { name, password });
    this.checking = true;
    this.#connect();
  }

  async logout() {
    await this.call('POST', 'api/logout');
    this.#leave('');
  }

  #leave(why: string) {
    this.#source?.close();
    this.user = undefined;
    this.live = false;
    this.loggedOut = true;
    this.why = why;
  }

  say(text: string, bad = false, undo?: () => void) {
    this.toast = { text, bad, undo };
    clearTimeout(this.#hush);
    this.#hush = setTimeout(() => { this.toast = undefined; }, bad || undo ? 8000 : 4000);
  }

  waits = (agent: string | undefined, name: string, on = '') => this.busy.has(`${agent} ${name} ${on}`);

  async command(agent: string, name: string, args: Record<string, string> = {}, minutes = 0, undo?: () => void) {
    const key = `${agent} ${name} ${args.device ?? args.machine ?? ''}`, text = commandText(name, args, this.agent(agent));
    if (this.busy.has(key)) return;
    this.busy.add(key);
    try {
      const c = await this.call<Command>('POST', `api/agents/${agent}/commands`, { name, args, ...(minutes && { minutes }) });
      if (c.status === 'failed') this.say(`${upper(text)}: ${c.output}`, true);
      else if (c.status !== 'ok') this.say(`${upper(text)}: no answer yet. It may still happen.`, true);
      else {
        const link = name === 'route' && data(this.agent(agent), 'links')?.links.find(l => l.name === args.link), not = link && linkWord(link);
        this.say(`${upper(text)}${minutes ? ` for ${duration(minutes * MIN)}` : ''}${not ? `, but ${args.link} is ${not} now` : ''}`, false, undo);
      }
    } catch (e) {
      this.say(e instanceof NoAnswer ? `${upper(text)}: no answer. It may have happened.` : `Not done: ${text}. ${upper(message(e))}.`, true);
    } finally {
      this.busy.delete(key);
    }
  }

  // How long a device's timed route still lasts, in whole minutes; 0 if it has no end.
  left = (d: Placed) => (d.until ? Math.max(1, Math.round((d.until - this.now) / MIN)) : 0);

  move(agent: string, d: Placed, link: string, minutes = 0) {
    if (this.waits(agent, 'route', d.ip)) return;
    const back = d.chosen, left = this.left(d);
    if (link !== 'auto') {
      this.recent = [{ agent, ip: d.ip, link, minutes }, ...this.recent.filter(m => m.ip !== d.ip || m.agent !== agent)].slice(0, 3);
      try { localStorage.setItem('moves', JSON.stringify(this.recent)); } catch { /* only a shortcut */ }
    }
    return this.command(agent, 'route', { device: d.ip, link }, link === 'auto' ? 0 : minutes, () =>
      this.command(agent, 'route', { device: d.ip, link: back }, back === 'auto' ? 0 : left));
  }

  async older() {
    const get = async <T extends { id: unknown; at: number }>(what: string, have: T[]) => {
      const last = have.at(-1)!.at, ask = (before: number) => this.attempt<T[]>('GET', `api/${what}?limit=${EVENTS}&before=${before}`);
      const rows = await ask(last + 1); // others of the same millisecond may be missing
      // More of them than fit on a page: go on without the rest, or there would be no way past.
      return rows && rows.length >= EVENTS && rows.every(r => have.some(h => h.id === r.id)) ? ask(last) : rows;
    };
    const [events, commands] = await Promise.all([
      this.moreEvents && get<LogEvent>('events', this.events),
      this.moreCommands && get<Command>('commands', this.commands),
    ]);
    if (events) { this.events = merge(this.events, events); this.moreEvents = events.length >= EVENTS; }
    if (commands) { this.commands = merge(this.commands, commands); this.moreCommands = commands.length >= EVENTS; }
  }
}

export const home = new Home();
