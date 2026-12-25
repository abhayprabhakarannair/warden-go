import { beforeEach, expect, test, vi } from 'vitest';
import { Home } from './home.svelte';
import type { Hello, Said } from './types';

let streams: FakeStream[] = [];
class FakeStream extends EventTarget {
  static CLOSED = 2;
  readyState = 1;
  onerror?: () => void;
  constructor() { super(); streams.push(this); }
  close() { this.readyState = 2; }
  say<K extends keyof Said>(kind: K, data: Said[K]) { this.dispatchEvent(new MessageEvent(kind, { data: JSON.stringify(data) })); }
}

const answer = vi.fn<(url: string, init: RequestInit) => Response>();
const hello = (more: Partial<Hello> = {}): Hello => ({
  user: { name: 'ann', role: 'admin' }, version: '1', now: Date.now() + 60_000, zone: 'UTC', offset: 0,
  agents: [{ name: 'router', online: true, seen: 1, commands: [], modules: { ups: { data: { status: 'mains' }, at: 1 } } }],
  events: [{ id: 1, agent: 'router', at: 5, kind: 'x', data: {} }], commands: [], jobs: [], alerts: [], ...more,
});

let home: Home;
beforeEach(() => {
  vi.useFakeTimers({ now: 1e12 });
  streams = [];
  vi.stubGlobal('EventSource', FakeStream);
  vi.stubGlobal('document', { hidden: false });
  vi.stubGlobal('fetch', async (url: string, init: RequestInit) => answer(url, init));
  const kept = new Map<string, string>();
  vi.stubGlobal('localStorage', { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => kept.set(k, v) });
  home = new Home();
  home.start();
  streams[0]!.say('hello', hello());
});

test('takes what the server says', () => {
  const s = streams[0]!;
  expect([home.live, home.admin, home.now - Date.now()]).toEqual([true, true, 60_000]);
  s.say('module', { agent: 'router', name: 'ups', module: { data: { status: 'low' } as never, at: 2 } });
  expect(home.agents[0]?.modules.ups?.data?.status).toBe('low');
  s.say('event', { id: 2, agent: 'router', at: 9, kind: 'y', data: {} });
  s.say('event', { id: 2, agent: 'router', at: 9, kind: 'y', data: {} }); // the same again is still one
  expect(home.events.map(e => e.id)).toEqual([2, 1]);
  s.say('removed', 'router');
  expect(home.agents).toEqual([]);
});

test('notices a connection that died without a word', () => {
  for (let i = 0; i < 20; i++) { vi.advanceTimersByTime(15_000); streams[0]!.say('beat', null); }
  expect([home.live, streams.length]).toEqual([true, 1]);
  vi.advanceTimersByTime(50_000);
  expect([home.live, streams.length, streams[0]!.readyState]).toEqual([false, 2, 2]);
  streams[1]!.say('hello', hello());
  expect([home.live, home.checking]).toEqual([true, false]);
  // A phone that slept: no alarm until it is clear that nobody answers.
  vi.setSystemTime(Date.now() + 60_000);
  home.tick();
  expect([home.live, home.checking]).toEqual([false, true]);
  streams[2]!.onerror!();
  expect([home.live, home.checking]).toEqual([false, false]);
  streams[2]!.say('hello', hello());
  vi.setSystemTime(Date.now() + 60_000);
  home.tick();
  vi.setSystemTime(Date.now() + 4000); // not a word, not even an error
  home.tick();
  expect([home.live, home.checking]).toEqual([false, false]);
});

test('keeps the older rows someone loaded over a reconnect, unless there is a gap', () => {
  const rows = (from: number, to: number) => Array.from({ length: from - to }, (_, i) => ({ id: from - i, at: from - i, agent: 'router', kind: 'x', data: {} }));
  const s = streams[0]!;
  s.say('hello', hello({ events: rows(300, 200) }));
  home.events = [...home.events, ...rows(200, 0)];
  home.moreEvents = false;
  s.say('hello', hello({ events: rows(350, 250) }));
  expect([home.events.length, home.events[0]!.id, home.moreEvents]).toEqual([350, 350, false]);
  s.say('hello', hello({ events: rows(900, 800) }));
  expect([home.events.length, home.moreEvents]).toEqual([100, true]);
});

test('stops when the session has ended', async () => {
  answer.mockReturnValue(Response.json({ error: 'log in first' }, { status: 401 }));
  streams[0]!.readyState = 2;
  streams[0]!.onerror!();
  home.call('GET', 'api/series').catch(() => {}); // charts ask at the same time
  await vi.waitFor(() => expect(home.loggedOut).toBe(true));
  await vi.advanceTimersByTimeAsync(10);
  expect(home.why).toContain('ended');
  vi.advanceTimersByTime(120_000);
  expect(streams).toHaveLength(1);
});

test('asks once, and says what came of it', async () => {
  let done!: (r: Response) => void;
  vi.stubGlobal('fetch', vi.fn(() => new Promise<Response>(r => { done = r; })));
  const first = home.command('router', 'wake', { machine: 'pc' });
  home.command('router', 'wake', { machine: 'pc' });
  expect(fetch).toHaveBeenCalledTimes(1);
  expect(home.waits('router', 'wake', 'pc')).toBe(true);
  done(Response.json({ status: 'failed', output: 'no such machine' }));
  await first;
  expect(home.waits('router', 'wake', 'pc')).toBe(false);
  expect(home.toast).toMatchObject({ text: 'Wake pc: no such machine', bad: true });
});

test('does not claim to know what it cannot', async () => {
  vi.stubGlobal('fetch', async () => { throw new TypeError('Failed to fetch'); });
  await home.command('router', 'wake', { machine: 'pc' });
  expect(home.toast?.text).toBe('Wake pc: no answer. It may have happened.');
  answer.mockReturnValue(Response.json({ error: 'agent is offline' }, { status: 409 }));
  vi.stubGlobal('fetch', async (url: string, init: RequestInit) => answer(url, init));
  await home.command('router', 'wake', { machine: 'pc' });
  expect(home.toast?.text).toBe('Not done: wake pc. Agent is offline.');
  for (const between of [new Response('<h1>Bad gateway', { status: 502 }), new Response('<h1>Log in')]) { // a proxy's
    answer.mockReturnValue(between);
    await home.command('router', 'wake', { machine: 'pc' });
    expect(home.toast?.text).toBe('Wake pc: no answer. It may have happened.');
  }
});

test('says when a device moved to a link that is down', async () => {
  streams[0]!.say('module', { agent: 'router', name: 'links', module: { data: { active: 'one', links: [{ name: 'one', status: 'online' }, { name: 'two', status: 'offline' }] } as never, at: 2 } });
  answer.mockImplementation(() => Response.json({ status: 'ok' }));
  vi.stubGlobal('localStorage', { setItem: () => { throw new Error('full'); } }); // only a shortcut is lost
  await home.move('router', { ip: '192.0.2.5', name: 'tv', via: 'one', why: '', chosen: 'auto' }, 'two', 120);
  expect(home.toast?.text).toBe('192.0.2.5 over two for 2 h, but two is down now');
});

test('a new version waits for a token that is shown only once', () => {
  const reload = vi.fn();
  vi.stubGlobal('location', { reload });
  home.token = { agent: 'pi', token: 'x' };
  streams[0]!.say('hello', hello({ version: '2' }));
  expect(reload).not.toHaveBeenCalled();
  home.token = undefined;
  streams[0]!.say('hello', hello({ version: '3' }));
  expect(reload).toHaveBeenCalled();
});

test('undoing a move restores what was there, with the time it had left', async () => {
  const asked: unknown[] = [];
  answer.mockImplementation((_, init) => { asked.push(JSON.parse(`${init.body}`)); return Response.json({ status: 'ok' }); });
  const tv = { ip: '192.0.2.5', via: 'two', why: 'chosen', chosen: 'two', until: home.now + 30 * 60_000 };
  await home.move('router', tv, 'one', 60);
  home.toast!.undo!();
  await vi.waitFor(() => expect(asked).toEqual([
    { name: 'route', args: { device: '192.0.2.5', link: 'one' }, minutes: 60 },
    { name: 'route', args: { device: '192.0.2.5', link: 'two' }, minutes: 30 },
  ]));
  expect(new Home().recent).toEqual([{ agent: 'router', ip: '192.0.2.5', link: 'one', minutes: 60 }]);
});

test('gets past more events of one moment than fit on a page', async () => {
  const row = (id: number, at: number) => ({ id, agent: 'router', at, kind: 'x', data: {} });
  const all = [...Array.from({ length: 250 }, (_, i) => row(1000 - i, 50)), row(2, 40)];
  answer.mockImplementation(url => {
    const before = Number(new URL(url, 'http://x').searchParams.get('before'));
    return Response.json(all.filter(e => e.at < before).slice(0, 100));
  });
  streams[0]!.say('hello', hello({ events: all.slice(0, 100) }));
  await home.older();
  expect(home.events.at(-1)?.id).toBe(2);
  expect(home.moreEvents).toBe(false);
});
