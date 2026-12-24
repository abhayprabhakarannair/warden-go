import { h, s, morph } from './dom.js';
import './chart.js';
import * as L from './logic.js';

const app = document.getElementById('app'), dialog = document.getElementById('dialog'), toast = document.getElementById('toast');
const state = { user: null, agents: new Map(), events: [], commands: [], jobs: [], alerts: [], zone: '', live: false, seen: 0, skew: 0 };
const now = () => Date.now() + state.skew;
const agents = () => [...state.agents.values()].sort((a, b) => a.name.localeCompare(b.name));
const admin = () => state.user?.role === 'admin';

// ---- talking to wardend

async function call(method, path, body) {
  let r;
  try {
    r = await fetch(path, { method, body: body && JSON.stringify(body), headers: body && { 'Content-Type': 'application/json' } });
  } catch { throw new Error('The control plane is not answering'); }
  const out = await r.json().catch(() => null);
  if (r.status === 401 && path !== 'api/login') { signedOut(); }
  if (!r.ok) throw new Error(out?.error ?? `HTTP ${r.status}`);
  return out;
}

let source;
function connect() {
  source?.close();
  source = new EventSource('api/stream');
  const on = (kind, f) => source.addEventListener(kind, e => { state.seen = Date.now(); f(JSON.parse(e.data)); render(); });
  on('hello', d => {
    if (state.version && state.version !== d.version) return location.reload();
    Object.assign(state, { ...d, agents: new Map(d.agents.map(a => [a.name, a])), live: true, skew: d.now - Date.now(), out: false });
  });
  on('agent', a => state.agents.set(a.name, a));
  on('removed', name => state.agents.delete(name));
  on('event', e => { state.events = [e, ...state.events].sort((a, b) => b.at - a.at).slice(0, 300); });
  on('command', c => { state.commands = [c, ...state.commands.filter(o => o.id !== c.id)].sort((a, b) => b.at - a.at).slice(0, 200); });
  on('jobs', j => { state.jobs = j; });
  on('alerts', a => { state.alerts = a; });
  source.onerror = () => {
    state.live = false;
    render();
    if (source.readyState !== EventSource.CLOSED) return; // it tries again by itself
    // Refused, not just cut off: find out whether we are logged out.
    call('GET', 'api/usage?agent=-').then(() => setTimeout(connect, 3000), () => { if (!state.out) setTimeout(connect, 3000); });
  };
}

function signedOut() {
  source?.close();
  Object.assign(state, { user: null, out: true, live: false });
  if (dialog.open) dialog.close();
  render();
}

// Measurements by where they are shown. While new ones load, the old ones stay.
const cache = new Map();
function load(place, path) {
  let c = cache.get(place);
  if (!c) cache.set(place, c = {});
  if (c.path !== path || Date.now() - c.at > 60_000) {
    Object.assign(c, { path, at: Date.now() });
    call('GET', path).then(data => { if (c.path === path) { c.data = data; render(); } }, () => { c.at = 0; });
  }
  return c.data;
}

// Chart data is only made anew when what it came from changed, so a chart someone reads isn't redrawn all the time.
const made = new Map();
function chart(place, from, make) {
  const m = made.get(place);
  if (m && m.from.length === from.length && m.from.every((f, i) => f === from[i])) return m.data;
  const data = make();
  made.set(place, { from, data });
  return data;
}

function say(text, bad) {
  toast.textContent = text;
  toast.className = bad ? 'show bad' : 'show';
  clearTimeout(say.timer);
  say.timer = setTimeout(() => { toast.className = ''; }, bad ? 8000 : 4000);
}

async function command(agent, name, args = {}, minutes) {
  const text = L.commandText(name, args, state.agents.get(agent));
  try {
    const c = await call('POST', `api/agents/${agent}/commands`, { name, args, ...minutes && { minutes } });
    if (c.status === 'failed') say(`${text}: ${c.output}`, true);
    else say(c.status === 'sent' ? `${text}: sent, no answer yet` : `${text}: done${c.output ? `. ${c.output}` : ''}`);
  } catch (e) { say(`${text}: ${e.message}`, true); }
}

// ---- dialogs

function ask(title, content, action, run, danger) {
  const form = h('form', { onsubmit: async e => {
    e.preventDefault();
    const go = form.querySelector('.go');
    go.disabled = true;
    const problem = form.querySelector('.problem');
    problem.textContent = '';
    try { if (await run(new FormData(form)) !== true) dialog.close(); } catch (err) { problem.textContent = err.message; }
    go.disabled = false;
  } },
    h('h2', { id: 'dialog-title' }, title), content, h('p.problem', { role: 'alert' }),
    h('div.actions', h('button', { type: 'button', onclick: () => dialog.close() }, action ? 'Cancel' : 'Close'),
      h(`button.go${danger ? '.danger' : '.primary'}`, { type: 'submit', hidden: !action }, action || 'Close')));
  dialog.replaceChildren(form);
  if (!dialog.open) dialog.showModal();
}
dialog.addEventListener('click', e => { if (e.target === dialog) dialog.close(); });

const field = (label, control, hint) => h('label.field', h('span', label), control, hint && h('small', hint));
const select = (name, options, value, onchange) => {
  const el = h('select', { name, onchange }, options.map(o => { const [v, text] = Array.isArray(o) ? o : [o, o]; return h('option', { value: v, selected: v === value }, text); }));
  for (const [i, o] of options.entries()) el.options[i].value = Array.isArray(o) ? o[0] : o;
  if (value !== undefined) el.value = value;
  return el;
};

function askRoute(agent, d) {
  const links = L.data(agent, 'links').links;
  ask(`Internet link for ${d.name || d.ip}`, [
    field('Link', select('link', [['auto', 'Automatic'], ...links.map(l => [l.name, `${l.name}${l.status === 'online' ? '' : ' (down)'}`])], d.chosen)),
    field('For', select('minutes', [['0', 'Until changed'], ['60', '1 hour'], ['120', '2 hours'], ['240', '4 hours'], ['1440', 'A day']], '0'), 'Then it goes back to automatic. If the link goes down, the device uses the others until it is back.'),
  ], 'Switch', f => { command(agent.name, 'route', { device: d.ip, link: f.get('link') }, +f.get('minutes')); });
}

function askPower(agent, name) {
  const what = { suspend: 'Put to sleep', shutdown: 'Shut down', reboot: 'Restart' }[name];
  ask(`${what}: ${agent.name}`, h('p', name === 'suspend' ? 'Everything on it pauses until it wakes.' : 'Unsaved work on it is lost.'), what, () => { command(agent.name, name); }, name !== 'suspend');
}

function askJob() {
  const can = agents().filter(a => a.commands?.length);
  if (!can.length) return say('No agent offers commands yet', true);
  const body = h('div');
  const pick = { agent: can[0].name };
  const draw = () => {
    const a = state.agents.get(pick.agent);
    const spec = a.commands.find(c => c.name === pick.name) ?? a.commands[0];
    pick.name = spec.name;
    body.replaceChildren(
      field('On', select('agent', can.map(c => c.name), pick.agent, e => { pick.agent = e.target.value; draw(); })),
      field('Do', select('name', a.commands.map(c => c.name), spec.name, e => { pick.name = e.target.value; draw(); })),
      ...(spec.args ?? []).map(arg => {
        const options = arg.options ?? (arg.name === 'device' ? L.devices(a).filter(d => d.reserved).map(d => [d.ip, d.name || d.ip]) : null);
        return field(arg.name[0].toUpperCase() + arg.name.slice(1), options ? select(`arg ${arg.name}`, options) : h('input', { name: `arg ${arg.name}`, required: true }));
      }),
      field('When', select('repeat', [['once', 'Once'], ['daily', 'Every day'], ['weekdays', 'Weekdays'], ['weekends', 'Weekends'], ['cron', 'Cron expression']], pick.repeat ?? 'daily', e => { pick.repeat = e.target.value; draw(); })),
      { once: () => field('At', h('input', { type: 'datetime-local', name: 'at', required: true }), 'Your time'),
        cron: () => field('Expression', h('input', { name: 'cron', required: true, placeholder: '30 22 * * 1-5' }), `minute hour day month weekday, in the server's time (${state.zone})`),
      }[pick.repeat]?.() ?? field('At', h('input', { type: 'time', name: 'time', required: true, value: '22:30' }), `The server's time (${state.zone})`),
      field('Note', h('input', { name: 'note', maxlength: 100 }), 'Optional'));
  };
  draw();
  ask('Schedule a command', body, 'Add', async f => {
    const args = {};
    for (const [k, v] of f) if (k.startsWith('arg ')) args[k.slice(4)] = v;
    const repeat = f.get('repeat');
    await call('POST', 'api/jobs', { agent: f.get('agent'), name: f.get('name'), args, note: f.get('note'),
      ...repeat === 'once' ? { next: +new Date(f.get('at')) } : { cron: repeat === 'cron' ? f.get('cron') : L.cron(repeat, f.get('time')) } });
  });
}

function askAgent(name) {
  const token = async n => {
    const r = await call('POST', 'api/agents', { name: n });
    ask(`Token for ${n}`, [
      h('p', 'Copy it now. It is not kept here and can’t be shown again.'),
      h('div.secret', h('code', r.token), h('button', { type: 'button', onclick: () => navigator.clipboard.writeText(r.token).then(() => say('Copied'), () => say('Copying was refused; select it instead', true)) }, 'Copy')),
      h('p', 'On that machine, put it in ', h('code', '/etc/warden/token'), ' and this in ', h('code', '/etc/warden/warden.json'), ':'),
      h('pre', JSON.stringify({ server: location.origin, token_file: '/etc/warden/token', system: { disks: ['/'] } }, null, 2)),
      h('p', 'Then run ', h('code', 'warden check'), ' there.'),
    ]);
    return true;
  };
  if (name) ask(`New token for ${name}`, h('p', 'Its current token stops working at once.'), 'Replace', () => token(name), true);
  else ask('Add an agent', field('Name', h('input', { name: 'name', required: true, pattern: '[a-z0-9][a-z0-9_\\-]{0,30}', autocapitalize: 'off', autocomplete: 'off', spellcheck: 'false' }), 'Lower-case letters, digits, - and _'), 'Create token', f => token(f.get('name')));
}

const attempt = (method, path, body) => call(method, path, body).catch(e => say(e.message, true));

// ---- pieces

const paths = {
  good: 'M3 8.5 6.5 12 13 4.5', bad: 'M4 4l8 8M12 4l-8 8', warn: 'M8 3v6.5M8 12.5v.01', off: 'M4 8h8', info: 'M8 7v5.5M8 3.5v.01',
  down: 'M8 3v10M4 9l4 4 4-4', up: 'M8 13V3M4 7l4-4 4 4',
};
const icon = name => s('svg', { viewBox: '0 0 16 16', class: `icon ${name}`, 'aria-hidden': 'true' }, s('path', { d: paths[name] }));
const chip = (tone, text) => h(`span.chip.${tone}`, icon(tone), text);
const when = t => h('time', { title: new Date(t).toLocaleString(), datetime: new Date(t).toISOString() }, L.ago(t, now()));
const at = t => new Date(t).toLocaleString(undefined, { ...now() + 864e5 * 6 < t || t < now() - 864e5 * 6 ? { day: 'numeric', month: 'short' } : { weekday: 'short' }, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
const card = (title, extra, ...body) => h('section.card', h('header', h('h2', title), extra), body);
const button = (text, onclick, kind = '') => h(`button${kind}`, { onclick }, text);

function meter(pct, label, tone = pct >= 95 ? 'bad' : pct >= 80 ? 'warn' : '') {
  return h('div.meter', { role: 'meter', 'aria-valuenow': Math.round(pct), 'aria-valuemin': 0, 'aria-valuemax': 100, 'aria-label': label }, h(`i${tone && `.${tone}`}`, { width: `${Math.min(100, Math.max(0, pct))}%` }));
}

const linkTone = l => l.status !== 'online' ? ['bad', l.status === 'offline' ? 'down' : l.status] : l.degraded ? ['warn', 'bad quality'] : ['good', 'online'];

function linkCard(a, l, i) {
  const spark = load(`spark ${a.name}`, series(a.name, L.data(a, 'links').links.map(x => `rx:${x.name}`), 3, 90));
  const use = L.allowance(l, a.usage?.[l.name] ?? 0, new Date(now()));
  const active = L.data(a, 'links').active === l.name;
  return h('article.card.link', { key: l.name },
    h('header', h('h2', h(`span.key.s${i + 1}`), l.name), h('div.chips', active && h('span.chip.now', 'in use'), chip(...linkTone(l)))),
    h('div.rates', h('div', icon('down'), h('b', L.bits(l.rx_bps)), h('span.sr', 'download')), h('div', icon('up'), h('b', L.bits(l.tx_bps)), h('span.sr', 'upload'))),
    h('w-chart', { data: chart(`spark ${a.name} ${l.name}`, [spark], () => ({ spark: true, label: `${l.name}, download over the last 3 hours`, from: spark?.from, to: spark?.to, step: spark?.step ?? 1, series: [{ slot: i + 1, points: spark?.series[`rx:${l.name}`] ?? [] }] })) }),
    h('p.muted', `${L.ms(l.latency_ms)} latency, ${L.percent(l.loss_pct)} loss`),
    use ? [meter(use.pct, `${l.name} data used`), h('p.muted', `${L.bytes(a.usage?.[l.name] ?? 0)} of ${L.bytes(l.cap_bytes)}, resets ${use.end.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })}`,
      use.pace > 0 && h('span', { title: 'If the rest of the month goes like it has so far' }, ` · heading for ${L.bytes(use.pace)}`))]
      : h('p.muted', `${L.bytes(a.usage?.[l.name] ?? 0)} this month`));
}

const powers = { on: ['good', 'on'], asleep: ['off', 'asleep'], off: ['off', 'off'], restarting: ['info', 'restarting'], waking: ['info', 'waking'], stopped: ['off', 'agent stopped'], new: ['off', 'never connected'], lost: ['bad', 'not answering'], unknown: ['off', 'unknown'] };

function machineButtons(m) {
  if (!admin()) return null;
  const can = n => m.power === 'on' && m.agent?.commands?.some(c => c.name === n);
  return h('div.buttons',
    m.waker && !['on', 'waking', 'new'].includes(m.power) && h('button.primary', { key: 'wake', onclick: () => command(m.waker, 'wake', { machine: m.name }) }, 'Wake'),
    can('suspend') && h('button', { key: 'suspend', onclick: () => askPower(m.agent, 'suspend') }, 'Sleep'),
    can('reboot') && h('button', { key: 'reboot', onclick: () => askPower(m.agent, 'reboot') }, 'Restart'),
    can('shutdown') && h('button', { key: 'shutdown', onclick: () => askPower(m.agent, 'shutdown') }, 'Shut down'));
}

function upsRow(a) {
  const u = a.online && L.data(a, 'ups');
  if (!u) return null;
  const tone = { mains: ['good', 'on mains'], battery: ['warn', 'on battery'], low: ['bad', 'battery low'] }[u.status] ?? ['off', 'unknown'];
  return h('div.fact', h('dt', 'UPS'), h('dd', chip(...tone), ` ${L.percent(u.charge_pct)}${u.runtime_min != null ? `, ${L.duration(u.runtime_min * 60_000)} left` : ''}${u.watts != null ? `, ${Math.round(u.watts)} W` : ''}`));
}

function facts(m) {
  const a = m.agent, sys = L.data(a, 'system'), temps = L.data(a, 'sensors')?.temps ?? [];
  if (!a) return h('p.muted', 'No agent: it can only be woken.');
  const hot = temps.reduce((x, t) => t.c > (x?.c ?? -99) ? t : x, null);
  const bad = Object.entries(a.modules).filter(([, v]) => v.error);
  return h('dl.facts',
    sys && h('div.fact', { key: 'up' }, h('dt', 'Running for'), h('dd', a.online ? L.duration(now() - sys.boot_time * 1000) : '–')),
    sys && h('div.fact', { key: 'load' }, h('dt', 'Load'), h('dd', L.plain(sys.load?.[0]))),
    sys && h('div.fact', { key: 'mem' }, h('dt', 'Memory'), h('dd', meter(sys.mem_pct, 'Memory used', sys.mem_pct >= 90 ? 'warn' : ''), `${L.percent(sys.mem_pct)} of ${L.bytes(sys.mem_bytes)}`)),
    (sys?.disks ?? []).map(d => h('div.fact', { key: d.mount }, h('dt', 'Disk ', h('code', d.mount)), h('dd', meter(d.used_pct, `${d.mount} used`, d.used_pct >= 90 ? 'warn' : ''), `${L.percent(d.used_pct)} of ${L.bytes(d.bytes)}`))),
    hot && h('div.fact', { key: 'temp' }, h('dt', 'Hottest'), h('dd', `${L.degrees(hot.c)} ${hot.label || hot.chip}`)),
    upsRow(a),
    bad.map(([k, v]) => h('div.fact', { key: `bad ${k}` }, h('dt', k), h('dd', chip('warn', v.error)))));
}

function machineCard(m, full) {
  return h('article.card', { key: m.name },
    h('header', h('h2', m.name), h('div.chips', chip(...powers[m.power]))),
    m.power !== 'on' && m.since > 0 && h('p.muted', 'Since ', when(m.since)),
    full || m.power === 'on' ? facts(m) : null, machineButtons(m));
}

function eventRow(e) {
  const [tone, text] = L.describe(e);
  return h('li', { key: `e${e.id}` }, icon(tone), h('span', h('b', e.agent), ` ${text}`), when(e.at));
}

const openAlerts = () => state.alerts.filter(a => !a.closed);

function alertRow(a) {
  return h('li', { key: `a${a.id}` }, icon(a.closed ? 'good' : a.severity === 'critical' ? 'bad' : 'warn'),
    h('span', h('b', a.text), a.closed ? ` · lasted ${L.duration(a.closed - a.opened)}` : '', a.muted && h('span.muted', ' · muted')), when(a.opened),
    admin() && !a.closed && button(a.muted ? 'Unmute' : 'Mute', () => attempt('POST', 'api/mutes', { key: a.key, muted: !a.muted }), '.link'));
}

const series = (agent, metrics, hours, points = 300) => `api/series?agent=${agent}&hours=${hours}&points=${points}&${metrics.map(m => `metric=${encodeURIComponent(m)}`).join('&')}`;

const ranges = [[3, '3 hours'], [24, 'Day'], [168, 'Week'], [720, 'Month']];
let hours = 24;
const rangePicker = () => h('div.segments', { role: 'group', 'aria-label': 'Time shown' }, ranges.map(([n, text]) => h('button', { key: n, 'aria-pressed': `${hours === n}`, onclick: () => { hours = n; render(); } }, text)));

function lines(place, title, format, got, list, floor) {
  return h('div.card', { key: place }, h('w-chart', { data: chart(place, [got, list.map(x => x[0]).join()], () => ({
    title, format, floor, waiting: !got, from: got?.from, to: got?.to, step: got?.step,
    series: list.map(([metric, name, slot]) => ({ name, slot, points: got?.series[metric] ?? [] })),
  })) }));
}

// ---- pages

const pages = {
  home: ['Home', () => {
    const open = openAlerts().filter(a => !a.muted), muted = openAlerts().length - open.length;
    const worst = open.some(a => a.severity === 'critical') ? 'bad' : open.length ? 'warn' : 'good';
    const routers = agents().filter(a => L.data(a, 'links')), list = L.machines(agents()).filter(m => !routers.includes(m.agent));
    return [
      h(`section.banner.${worst}`, h('div', icon(worst), h('h1', open.length ? `${open.length} thing${open.length > 1 ? 's' : ''} need${open.length > 1 ? '' : 's'} attention` : agents().length ? 'All good' : 'No agents yet')),
        agents().length ? null : h('p', admin() ? ['Add one under ', h('a', { href: '#access' }, 'Access'), '.'] : 'An admin can add one.'),
        openAlerts().length > 0 && h('ul.rows', openAlerts().map(alertRow)), muted > 0 && !open.length && h('p.muted', `${muted} muted`)),
      routers.map(a => h('div', { key: a.name },
        !a.online && h('p.notice', icon('warn'), `${a.name} is offline. This is how it was `, when(a.seen), '.'),
        h('div.grid', L.data(a, 'links').links.map((l, i) => linkCard(a, l, i))))),
      h('div.grid', { key: 'machines' }, list.map(m => machineCard(m)), routers.map(a => routerCard(a))),
      card('Lately', h('a', { href: '#activity' }, 'All activity'), h('ul.rows', state.events.slice(0, 8).map(eventRow)), !state.events.length && h('p.empty', 'Nothing yet')),
    ];
  }],

  network: ['Network', () => {
    const routers = agents().filter(a => L.data(a, 'links') || L.data(a, 'devices'));
    if (!routers.length) return h('p.empty', 'No agent reports links or devices.');
    return routers.map(a => {
      const links = L.data(a, 'links')?.links ?? [], names = links.map(l => l.name);
      const got = names.length ? load(`net ${a.name}`, series(a.name, names.flatMap(n => ['rx:', 'tx:', 'latency:', 'loss:'].map(m => m + n)), hours)) : null;
      const usage = names.length ? load(`usage ${a.name}`, `api/usage?agent=${a.name}&days=30`) : null;
      const by = kind => names.map((n, i) => [`${kind}:${n}`, n, i + 1]);
      return h('div', { key: a.name },
        h('div.bar', h('h1', routers.length > 1 ? a.name : 'Network'), names.length > 0 && rangePicker()),
        names.length > 0 && h('div.grid.wide',
          lines('rx', 'Download', L.bits, got, by('rx'), 1e6), lines('tx', 'Upload', L.bits, got, by('tx'), 1e6),
          lines('latency', 'Latency', L.ms, got, by('latency'), 50), lines('loss', 'Packet loss', L.percent, got, by('loss'), 5)),
        names.length > 0 && h('div.card', { key: 'usage' }, h('w-chart', { data: chart(`usage ${a.name}`, [usage, names.join()], () => ({
          title: 'Data per day, last 30 days', format: L.bytes, waiting: !usage, series: names.map((name, i) => ({ name, slot: i + 1 })), bars: L.perDay(usage ?? [], names, 30, new Date(now())),
        })) })),
        deviceTable(a));
    });
  }],

  machines: ['Machines', () => [
    h('div.bar', h('h1', 'Machines'), rangePicker()),
    L.machines(agents()).map(m => {
      const a = m.agent, temps = [...new Set((L.data(a, 'sensors')?.temps ?? []).map(t => t.chip))].slice(0, 8);
      const got = a && load(`machine ${a.name}`, series(a.name, ['load', 'mem', ...temps.map(t => `temp:${t}`)], hours));
      return h('div.machine', { key: m.name }, machineCard(m, true),
        a && h('div.charts', lines(`load ${a.name}`, 'Load', L.plain, got, [['load', 'Load', 1]], 1), lines(`mem ${a.name}`, 'Memory', L.percent, got, [['mem', 'Memory', 1]], 100),
          temps.length > 0 && lines(`temp ${a.name}`, 'Temperature', L.degrees, got, temps.map((t, i) => [`temp:${t}`, t, i + 1]), 60)));
    }),
  ]],

  activity: ['Activity', () => [
    h('h1', 'Activity'),
    h('div.grid.wide',
      card('What happened', null, h('ul.rows', state.events.map(eventRow)), state.events.length >= 100 && state.events.length < 290 && button('Older', async () => {
        const more = await attempt('GET', `api/events?before=${state.events.at(-1).at}&limit=100`);
        if (more?.length) { state.events.push(...more); render(); } else say('That is everything');
      })),
      h('div', { key: 'right' },
        card('What was asked', null, h('ul.rows', state.commands.map(c => h('li', { key: c.id },
          icon({ ok: 'good', failed: 'bad', lost: 'warn', sent: 'info' }[c.status]),
          h('span', h('b', L.commandText(c.name, c.args, state.agents.get(c.agent))), ` · ${c.by}`, c.status !== 'ok' && ` · ${{ sent: 'waiting', lost: 'no answer; it may have run' }[c.status] ?? c.output}`), when(c.at)))),
        !state.commands.length && h('p.empty', 'Nothing yet')),
        card('Alerts', null, h('ul.rows', state.alerts.map(alertRow)), !state.alerts.length && h('p.empty', 'Nothing yet')))),
  ]],

  schedule: ['Schedule', () => [
    h('div.bar', h('h1', 'Schedule'), admin() && button('Add', askJob, '.primary')),
    state.jobs.length ? h('section.card.scroll', h('table', h('thead', h('tr', ['What', 'When', 'Next', 'Last time', ''].map(x => h('th', x)))), h('tbody', state.jobs.map(j => h('tr', { key: j.id },
      h('td', h('b', L.commandText(j.name, j.args, state.agents.get(j.agent))), h('div.muted', [`${j.agent}, by ${j.by}`, j.note].filter(Boolean).join(' · '))),
      h('td', j.cron ? L.cronText(j.cron) : 'Once'), h('td', j.enabled ? at(j.next) : 'paused'), h('td', j.last ? [at(j.last), h('div.muted', j.result)] : '–'),
      h('td.num', admin() && h('div.buttons', button(j.enabled ? 'Pause' : 'Resume', () => attempt('PATCH', `api/jobs/${j.id}`, { enabled: !j.enabled })),
        button('Delete', () => ask('Delete this?', h('p', L.commandText(j.name, j.args, state.agents.get(j.agent))), 'Delete', () => call('DELETE', `api/jobs/${j.id}`), true))))))))
    ) : h('p.empty', 'Nothing is planned. Have the PC sleep at night, or a device use another link in the evening.'),
    h('p.muted', `Repeating times are the server’s (${state.zone}). A command is skipped if its machine is offline then.`),
  ]],

  access: ['Access', () => [
    h('div.bar', h('h1', 'Access'), admin() && button('Add an agent', () => askAgent(), '.primary')),
    h('section.card.scroll', h('table', h('thead', h('tr', ['Agent', 'State', 'Version', 'Can', ''].map(x => h('th', x)))), h('tbody', agents().map(a => h('tr', { key: a.name },
      h('td', h('b', a.name)), h('td', a.online ? chip('good', 'online') : [chip('off', a.reason === 'never' ? 'never connected' : 'offline'), a.seen > 0 && [' ', when(a.seen)]]), h('td', a.version || '–'),
      h('td', (a.commands ?? []).map(c => c.name).join(', ') || 'only report'),
      h('td.num', admin() && h('div.buttons', button('New token', () => askAgent(a.name)),
        button('Remove', () => ask(`Remove ${a.name}?`, h('p', 'Its token stops working, and its measurements and schedule are deleted. Its activity is kept.'), 'Remove', () => call('DELETE', `api/agents/${a.name}`), true))))))))),
    card('You', null, h('p', `${state.user.name}, ${state.user.role === 'admin' ? 'admin' : 'viewer: you can look but not change anything'}`),
      h('p.muted', 'People are added and removed on the server with ', h('code', 'wardend user'), '.'), button('Log out', () => attempt('POST', 'api/logout').then(signedOut))),
  ]],
};

function routerCard(a) {
  const ads = L.data(a, 'adblock'), devices = L.data(a, 'devices')?.devices;
  return h('article.card', { key: a.name }, h('header', h('h2', a.name), h('div.chips', chip(...powers[a.online ? 'on' : { reboot: 'restarting', shutdown: 'off', stop: 'stopped' }[a.reason] ?? 'lost']))),
    facts({ agent: a }),
    h('dl.facts', devices && h('div.fact', h('dt', 'Devices'), h('dd', h('a', { href: '#network' }, `${devices.length} connected`))),
      ads && h('div.fact', h('dt', 'Ad blocking'), h('dd', ads.domains ? `${ads.domains.toLocaleString()} domains` : chip('warn', `no list (${ads.status})`)))));
}

function deviceTable(a) {
  const list = L.devices(a, state.jobs), may = admin() && a.online && L.data(a, 'links')?.can_route;
  if (!L.data(a, 'devices')) return null;
  return card(`Devices (${list.filter(d => !d.away).length})`, null, h('div.scroll', { key: 'table' }, h('table', h('thead', h('tr', ['Device', 'Connected', 'Internet over', ''].map(x => h('th', x)))),
    h('tbody', list.map(d => h('tr', { key: d.ip },
      h('td', h('b', d.name || 'unknown'), h('div.muted', d.ip)),
      h('td', d.away ? 'away' : d.link === 'wifi' ? [`Wi-Fi ${d.band ?? ''}`, d.signal != null && h('div.muted', `${d.signal} dBm, ${d.signal >= -60 ? 'strong' : d.signal >= -72 ? 'fair' : 'weak'}`)] : 'cable'),
      h('td', d.via || '–', h('div.muted', d.why, d.until && `, until ${at(d.until)}`)),
      h('td.num', may && d.reserved && button('Change', () => askRoute(a, d)))))))),
    h('p.muted', { key: 'note' }, 'Only devices with a reserved address can be given a link of their own.'));
}

function login() {
  return h('form.login.card', { key: 'login', onsubmit: async e => {
    e.preventDefault();
    const f = new FormData(e.target);
    try { state.user = await call('POST', 'api/login', { name: f.get('name'), password: f.get('password') }); state.out = false; connect(); } catch (err) { say(err.message, true); }
  } }, h('h1', 'Warden'), field('Name', h('input', { name: 'name', autocomplete: 'username', autocapitalize: 'off', required: true })),
  field('Password', h('input', { name: 'password', type: 'password', autocomplete: 'current-password', required: true })), h('button.primary', 'Log in'));
}

function view() {
  if (state.out) return h('div', { id: 'app' }, login());
  if (!state.user) return h('div', { id: 'app' }, h('p.empty', 'Connecting…'));
  const here = pages[location.hash.slice(1)] ? location.hash.slice(1) : 'home';
  const count = openAlerts().filter(a => !a.muted).length;
  document.title = `${count ? `(${count}) ` : ''}${pages[here][0]} · Warden`;
  return h('div', { id: 'app' },
    h('nav', { key: 'nav' }, h('a.brand', { href: '#home' }, h('img', { src: 'favicon.svg', alt: '', width: false }), 'Warden'),
      h('div.tabs', Object.entries(pages).map(([k, [text]]) => h('a', { key: k, href: `#${k}`, 'aria-current': k === here && 'page' }, text)))),
    !state.live && h('p.notice', { key: 'stale', role: 'status' }, icon('warn'), 'No connection to the control plane. This is how it was ', when(state.seen + state.skew), '.'),
    h('main', { key: here }, pages[here][1]()));
}

let due = false;
function render() {
  if (due) return;
  due = true;
  requestAnimationFrame(() => { due = false; morph(app, view()); });
}

addEventListener('hashchange', () => { render(); scrollTo(0, 0); });
setInterval(() => { if (!document.hidden) render(); }, 10_000); // "3 min ago" goes on
document.addEventListener('visibilitychange', () => { if (!document.hidden) render(); });
connect();
render();
