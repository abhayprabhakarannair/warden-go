import { expect, test } from 'vitest';
import * as F from './format';
import * as L from './logic';
import type { Agent, Alert, Job, Link, Machine, Point, States } from './types';

const agent = (name: string, modules: { [M in keyof States]?: States[M] } = {}, more: Partial<Agent> = {}): Agent => ({
  name, online: true, seen: 3, commands: [], ...more,
  modules: Object.fromEntries(Object.entries(modules).map(([k, data]) => [k, { data, at: 1 }])),
});
const links = (...list: Partial<Link>[]): States['links'] => ({ active: 'one', links: list.map(l => ({ name: 'one', status: 'online', ...l })) });
const job = (more: Partial<Job>): Job => ({ id: 1, agent: 'router', name: 'route', args: { device: '192.0.2.5', link: 'auto' }, by: 'ann', cron: '', next: 99, enabled: true, note: '', last: 0, result: '', back: true, ...more });

const router = agent('router', {
  links: {
    ...links({}, { name: 'two' }, { name: 'dead', status: 'offline' }),
    prefer: { '192.0.2.7': 'two', '192.0.2.8': 'dead' },
    routes: { '192.0.2.5': { link: 'two', active: true }, '192.0.2.6': { link: 'two', active: false }, '192.0.2.9': { link: 'two', active: true }, '192.0.2.10': { link: 'dead', active: false } },
  },
  devices: { devices: [4, 5, 6, 7, 8, 10, 4].map(n => ({ ip: `192.0.2.${n}` })) },
});

test('each device shows the link it really uses, once', () => {
  const show = L.devices(router, [job({ agent: 'other', next: 1 }), job({ back: false, next: 2 }), job({ enabled: false, next: 3 }), job({})]);
  expect(Object.fromEntries(show.map(d => [d.ip.slice(8), [d.via, d.trouble ?? d.why, d.chosen, d.until, d.away]]))).toEqual({
    4: ['one', '', 'auto', undefined, undefined],
    5: ['two', 'chosen', 'two', 99, undefined],
    6: ['one', 'bad', 'two', undefined, undefined],
    7: ['two', 'its usual link', 'auto', undefined, undefined],
    8: ['one', '', 'auto', undefined, undefined],
    9: ['two', 'chosen', 'two', undefined, true],
    10: ['one', 'down', 'dead', undefined, undefined],
  });
  expect(show).toHaveLength(7);
});

test('says why a device is where it is', () => {
  const say = (more: Partial<L.Placed>) => L.reason({ ip: '1', via: 'one', chosen: 'two', why: 'chosen', ...more }, 1e12);
  const until = 1e12 + 60_000, clock = say({ until });
  expect(clock).toMatch(/^until .*\d/);
  expect(say({})).toBe('chosen');
  expect(say({ why: '', trouble: 'down' })).toBe('set to two, but it is down');
  expect(say({ why: '', trouble: 'bad', until })).toBe(`set to two ${clock}, but it is bad`);
});

test('an agent and the machine it can wake are one', () => {
  const waker = (power: string, more?: Partial<Agent>) => agent('router', { wake: { machines: [{ name: 'pc', power, since: 5 }, { name: 'nas', power: 'off', since: 6 }] as Machine[] } }, more);
  const pc = agent('pc', {}, { online: false, reason: 'suspend' });
  const show = (...list: Agent[]) => L.machines(list).map(m => [m.name, m.power, m.waker].filter(Boolean).join(' '));
  expect(show(waker('off'), pc)).toEqual(['nas off router', 'pc asleep router', 'router on']);
  expect(show(waker('waking'), pc)).toEqual(['nas off router', 'pc waking router', 'router on']);
  expect(show(waker('waking'), { ...pc, online: true })).toEqual(['nas off router', 'pc on router', 'router on']);
  expect(show(waker('off', { online: false, reason: 'lost' }))).toEqual(['nas unknown', 'pc unknown', 'router lost']);
  expect(show(waker('constructor'))).toEqual(['nas off router', 'pc unknown router', 'router on']);
});

test('the sentence at the top', () => {
  const say = (list: Agent[], alerts: Partial<Alert>[] = [], live = true) => {
    const { tone, text } = L.headline(live, list, alerts.map((a, id) => ({ id, key: '', agent: '', severity: 'warning', text: 'it is hot', opened: 1, closed: 0, muted: false, ...a })));
    return `${tone}: ${text}`;
  };
  const one = (...l: Partial<Link>[]) => [agent('router', { links: links(...l) })];
  expect(say(one({}), [], false)).toBe('off: No connection to the server');
  expect(say([])).toBe('off: No agents yet');
  expect(say([agent('pc', {}, { online: false, reason: 'never' })])).toBe('off: Waiting for the first agent to connect');
  expect(say([agent('pc')])).toBe('good: Everything is fine');
  expect(say(one({}, { name: 'two' }))).toBe('good: Internet is fine on one');
  expect(say(one({ degraded: true }, { name: 'two', degraded: true }, { name: 'three', status: 'offline' }))).toBe('warn: Internet is poor on one. two is bad. three is down');
  expect(say(one({}, { name: 'two', status: 'offline' }), [{ key: 'router/link:two', muted: true }])).toBe('good: Internet is fine on one');
  expect(say([agent('router', { links: { active: '', links: [] } })])).toBe('bad: No internet');
  expect(say([{ ...one({})[0]!, online: false, reason: 'lost' }])).toBe('bad: router is not answering');
  expect(say([{ ...one({})[0]!, online: false, reason: 'reboot' }])).toBe('off: router is restarting');
  expect(say(one({}), [{ severity: 'critical' }])).toBe('bad: Internet is fine on one. 1 other problem');
  expect(say(one({ degraded: true }), [{ key: 'router/degraded:one', muted: true }])).toBe('info: Internet is poor on one');
  expect(say([...one({}), agent('nas', {}, { online: false, reason: 'reboot' })], [{ key: 'nas/offline', severity: 'critical' }])).toBe('bad: Internet is fine on one. 1 other problem');
  const gone = (reason: string, more: Partial<Agent> = {}) => agent('pi', {}, { online: false, reason, ...more });
  expect(say([gone('lost')])).toBe('bad: pi is not answering');
  expect(say([...one({}), gone('stop')])).toBe('off: pi has stopped reporting. Internet is fine on one');
  expect(say([gone('lost'), agent('router', { links: { active: '', links: [] } }), ...one({})], [{ key: 'pi/offline' }, { key: 'router/internet' }, { key: 'pc/disk:/' }, { key: 'pc/temp' }]))
    .toBe('bad: pi is not answering. No internet. Internet is fine on one. 2 other problems');
  expect(say([gone('lost', { commands: [{ name: 'suspend' }] })])).toBe('good: Everything is fine'); // a PC that was turned off
  expect(say([gone('lost')], [{ key: 'pi/offline', muted: true }])).toBe('good: Nothing else is wrong');
  expect(say([agent('pc')], [{}])).toBe('warn: it is hot');
  expect(say([agent('pc')], [{}, {}, { closed: 5 }])).toBe('warn: 2 problems');
});

test('data allowance', () => {
  const at = (used: number, date: string) => L.allowance({ cap_bytes: 1000, cycle_day: 21 }, used, new Date(date));
  const mid = at(400, '2030-02-05T12:00:00'); // half way
  expect(mid).toMatchObject({ pct: 40, over: 0 });
  expect([mid.start.getMonth(), mid.end.getMonth(), mid.end.getDate()]).toEqual([0, 1, 21]);
  expect(at(600, '2030-02-05T12:00:00').over).toBeCloseTo(200, 0);
  expect(at(400, '2030-01-22T12:00:00').over).toBe(0); // too early to say
  expect(L.overText(at(1500, '2030-02-05T12:00:00'), 'May')).toBe('500 B over');
  expect(L.overText(at(600, '2030-02-05T12:00:00'), 'May')).toMatch(/^On pace to go 200 B over by May/);
  expect(L.overText(at(400, '2030-02-05T12:00:00'), 'May')).toBe('');
  expect(L.allowance({}, 5, new Date('2030-02-05')).pct).toBeUndefined();
});

test('health over the day', () => {
  const p = (...v: number[]): Point[] => v.map((x, i) => [i * 10, x]);
  const parts = L.health({ 'up:a': p(1, 1, 1, 0.5), 'loss:a': p(0, 5, 4, 0), 'latency:a': p(299, 0, 300, 900), 'loss:b': p(100) }, 'a', 0, 50, 5);
  expect(parts).toEqual(['ok', 'bad', 'bad', 'down', '']);
  expect(L.healthText(parts, 5)).toBe('down for up to 1 h, bad for up to 2 h');
  expect(L.healthText(['ok', ''], 5)).toBe('no trouble');
  expect(L.healthText(L.health(undefined, 'a', 0, 50, 5), 5)).toBe('nothing measured yet');
});

test('numbers for people', () => {
  expect([0, 999, 1500, 999_960, 24_060_000, 123_456_789].map(F.bits)).toEqual(['0 bit/s', '999 bit/s', '1.5 kbit/s', '1 Mbit/s', '24.1 Mbit/s', '123 Mbit/s']);
  expect([F.bytes(null), F.ms(undefined), F.memory(16 * 2 ** 30), F.percent(0.04), F.percent(4.26), F.percent(99.6)]).toEqual(['–', '–', '16 GB', '0 %', '4.3 %', '100 %']);
  expect([5e3, 90e3, 3600e3, 5400e3, 90000e3].map(F.duration)).toEqual(['5 s', '1 min', '1 h', '1 h 30 min', '1 d 1 h']);
  expect([F.list([]), F.list(['a']), F.list(['a', 'b', 'c'])]).toEqual(['', 'a', 'a, b and c']);
  const now = +new Date('2030-03-05T10:00:00');
  expect([-1, 0, 1].map(d => F.day(now + d * F.DAY, now))).toEqual(['Yesterday', 'Today', 'Tomorrow']);
});

test('every event has words, also one from a newer agent or with nonsense in it', () => {
  expect(L.describe({ kind: 'link_down', data: { link: 'two' } })).toEqual(['bad', 'two went down']);
  expect(L.describe({ kind: 'agent_offline', data: { reason: 'lost' } })[0]).toBe('bad');
  expect(L.describe({ kind: 'door_open', data: { door: 'front' } })).toEqual(['info', 'door open front']);
  for (const kind of ['constructor', '__proto__', 'toString', 'agent_offline', 'link_degraded', 'ups_battery', 'machine_on']) {
    for (const data of [{}, { link: {}, after_s: 'x', charge_pct: [], reason: 'constructor' }]) expect(typeof L.describe({ kind, data })[1]).toBe('string');
  }
});

test('commands in words', () => {
  const named = agent('router', { devices: { devices: [{ ip: '192.0.2.5', name: 'tv' }] } });
  expect(L.commandText('route', { device: '192.0.2.5', link: 'two' }, named)).toBe('tv over two');
  expect(L.commandText('route', { device: '192.0.2.6', link: 'auto' }, named)).toBe('192.0.2.6 back to automatic');
  expect(L.commandText('wake', { machine: 'pc' })).toBe('wake pc');
  expect(L.commandText('suspend', {}, named)).toBe('put router to sleep');
  expect(L.commandText('constructor', {}, named)).toBe('constructor');
});

test('schedules read back as they were made', () => {
  expect(L.cron('weekdays', '22:05')).toBe('5 22 * * 1-5');
  expect(L.cron('weekends', '07:30')).toBe('30 7 * * 0,6');
  expect(L.cronText('5 22 * * 1-5')).toBe(`Weekdays at ${F.clock(+new Date(2000, 0, 1, 22, 5))}`);
  expect(L.cronText('*/5 * * * *')).toBe('*/5 * * * *');
});

test('axis steps are round and reach the top', () => {
  for (const max of [0, 0.3, 1, 7, 99, 100, 101, 36e6]) {
    const t = L.ticks(max);
    expect(t[0]).toBe(0);
    expect(t.at(-1)).toBeGreaterThanOrEqual(max);
    expect(t.length).toBeLessThanOrEqual(6);
  }
  expect(L.ticks(100)).toEqual([0, 25, 50, 75, 100]);
});

test('time axis starts days at local midnight', () => {
  const from = +new Date('2030-01-01T10:00:00'), { list } = L.timeTicks(from, from + 7 * F.DAY, 8);
  expect(list).toHaveLength(7);
  expect(list.every(t => new Date(t).getHours() === 0)).toBe(true);
});

test('gaps stay gaps', () => {
  expect(L.runs([[0, 1], [10, 1], [30, 1], [60, 1], [70, 1]], 10).map(r => r.length)).toEqual([3, 2]);
  expect(L.runs([], 10)).toEqual([]);
});

test('nearest point', () => {
  expect([-5, 4, 6, 14, 99].map(t => L.nearest([0, 10, 20], t, 1000))).toEqual([0, 0, 1, 1, 2]);
  expect(L.nearest([0, 10, 20], 99, 5)).toBe(-1);
  expect(L.nearest([], 5, 5)).toBe(-1);
});

test('days without traffic are there', () => {
  const d = L.perDay([{ day: '2030-03-01', link: 'two', rx: 3, tx: 4 }], ['one', 'two'], 3, new Date('2030-03-02T01:00:00'));
  expect(d.map(x => x.values)).toEqual([[0, 0], [0, 7], [0, 0]]);
});
