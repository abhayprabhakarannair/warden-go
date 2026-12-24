import test from 'node:test';
import assert from 'node:assert/strict';
import * as L from './logic.js';

const agent = { name: 'router', online: true, seen: 1, modules: {
  links: { data: { active: 'one', links: [{ name: 'one', status: 'online' }, { name: 'two', status: 'online' }], prefer: { '192.0.2.7': 'two' },
    routes: { '192.0.2.5': { link: 'two', active: true }, '192.0.2.6': { link: 'two', active: false }, '192.0.2.9': { link: 'two', active: true } } } },
  devices: { data: { devices: ['192.0.2.4', '192.0.2.5', '192.0.2.6', '192.0.2.7'].map(ip => ({ ip })) } },
} };

test('each device shows the link it really uses', () => {
  const jobs = [{ agent: 'router', name: 'route', cron: '', args: { device: '192.0.2.5' }, next: 99 }];
  assert.deepEqual(L.devices(agent, jobs).map(d => [d.ip.at(-1), d.via, d.why, d.chosen, d.until, d.away]), [
    ['4', 'one', 'automatic', 'auto', undefined, undefined],
    ['5', 'two', 'chosen', 'two', 99, undefined],
    ['6', 'one', 'two is bad', 'two', undefined, undefined],
    ['7', 'two', 'by default', 'auto', undefined, undefined],
    ['9', 'two', 'chosen', 'two', undefined, true],
  ]);
});

test('an agent and the machine it can wake are one', () => {
  const wake = power => ({ name: 'router', online: true, modules: { wake: { data: { machines: [{ name: 'pc', power, since: 5 }, { name: 'nas', power: 'off', since: 6 }] } } } });
  const pc = { name: 'pc', online: false, reason: 'suspend', seen: 3, modules: {} };
  const show = list => L.machines(list).map(m => `${m.name} ${m.power} ${m.waker ?? ''}`.trim());
  assert.deepEqual(show([wake('off'), pc]), ['nas off router', 'pc asleep router', 'router on']);
  assert.deepEqual(show([wake('waking'), pc]), ['nas off router', 'pc waking router', 'router on']);
  assert.deepEqual(show([wake('on'), { ...pc, online: true }]), ['nas off router', 'pc on router', 'router on']);
  assert.deepEqual(show([{ ...wake('off'), online: false, reason: 'lost' }]), ['nas off', 'pc off', 'router lost']);
});

test('data allowance', () => {
  const at = (used, date) => L.allowance({ cap_bytes: 1000, cycle_day: 21 }, used, new Date(date));
  const mid = at(400, '2030-02-04T12:00:00');
  assert.equal(mid.pct, 40);
  assert.equal(mid.end.getMonth() + 1, 2);
  assert.ok(mid.pace > 800 && mid.pace < 900, `${mid.pace}`);
  assert.equal(at(400, '2030-01-21T12:00:00').pace, null);
  assert.equal(L.allowance({}, 5), null);
});

test('numbers for people', () => {
  assert.deepEqual([0, 999, 1500, 24_060_000, 123_456_789].map(L.bits), ['0 bit/s', '999 bit/s', '1.5 kbit/s', '24.1 Mbit/s', '123 Mbit/s']);
  assert.equal(L.bytes(null), '–');
  assert.deepEqual([5e3, 90e3, 3600e3, 5400e3, 90000e3].map(L.duration), ['5 s', '1 min', '1 h', '1 h 30 min', '1 d 1 h']);
  assert.equal(L.percent(0.04), '0 %');
});

test('every event has words, also one from a newer agent', () => {
  assert.deepEqual(L.describe({ kind: 'link_down', data: { link: 'two' } }), ['bad', 'two went down']);
  assert.deepEqual(L.describe({ kind: 'door_open', data: { door: 'front' } }), ['info', 'door open front']);
});

test('schedules read back as they were made', () => {
  assert.equal(L.cronText(L.cron('weekdays', '22:05')), 'Weekdays at 22:05');
  assert.equal(L.cronText(L.cron('daily', '07:30')), 'Every day at 07:30');
  assert.equal(L.cronText('*/5 * * * *'), '*/5 * * * *');
});

test('axis steps are round and reach the top', () => {
  for (const max of [0, 0.3, 1, 7, 99, 100, 101, 36e6]) {
    const t = L.ticks(max);
    assert.ok(t[0] === 0 && t.at(-1) >= max && t.length <= 6, `${max}: ${t}`);
  }
  assert.deepEqual(L.ticks(100), [0, 25, 50, 75, 100]);
});

test('time axis starts days at local midnight', () => {
  const from = +new Date('2030-01-01T10:00:00'), { list } = L.timeTicks(from, from + 7 * 864e5, 8);
  assert.equal(list.length, 7);
  assert.ok(list.every(t => new Date(t).getHours() === 0));
});

test('gaps stay gaps', () => {
  assert.deepEqual(L.runs([[0, 1], [10, 1], [50, 1], [60, 1]], 10).map(r => r.length), [2, 2]);
  assert.deepEqual(L.runs([], 10), []);
});

test('nearest point', () => {
  const p = [[0, 1], [10, 1], [20, 1]];
  assert.deepEqual([-5, 4, 6, 14, 99].map(t => L.nearest(p, t, 1000)), [0, 0, 1, 1, 2]);
  assert.equal(L.nearest(p, 99, 5), -1);
  assert.equal(L.nearest([], 5, 5), -1);
});

test('days without traffic are there', () => {
  const d = L.perDay([{ day: '2030-03-01', link: 'two', rx: 3, tx: 4 }], ['one', 'two'], 3, new Date('2030-03-02T01:00:00'));
  assert.deepEqual(d.map(x => x.values), [[0, 0], [0, 7], [0, 0]]);
});
