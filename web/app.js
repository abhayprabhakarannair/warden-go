import { h, s, morph } from './dom.js';
import './chart.js';
import * as L from './logic.js';

const app = document.getElementById('app'), dialog = document.getElementById('dialog'), toast = document.getElementById('toast');
const state = { user: null, agents: new Map(), events: [], commands: [], jobs: [], alerts: [], zone: '', offset: 0, live: false, seen: 0, skew: 0 };
const now = () => Date.now() + state.skew;
const agents = () => [...state.agents.values()].sort((a, b) => a.name.localeCompare(b.name));
const admin = () => state.user?.role === 'admin';
const fresh = a => state.live && a?.online;
const routers = () => agents().filter(a => L.data(a, 'links'));

// ---- talking to wardend

async function call(method, path, body) {
  let r;
  try {
    r = await fetch(path, { method, body: body && JSON.stringify(body), headers: body && { 'Content-Type': 'application/json' }, signal: AbortSignal.timeout(25_000) });
  } catch { throw new Error('the control plane is not answering'); }
  const out = await r.json().catch(() => null);
  if (r.status === 401 && path !== 'api/login') signedOut(state.user && 'Your session has ended. Log in again.');
  if (!r.ok) throw new Error(out?.error ?? `HTTP ${r.status}`);
  return out;
}

const silence = 40_000; // the server says something at least every 15 s
let source;
function connect() {
  source?.close();
  const mine = source = new EventSource('api/stream');
  state.tried = Date.now();
  const on = (kind, f) => mine.addEventListener(kind, e => { state.seen = Date.now(); f(JSON.parse(e.data)); render(); });
  on('hello', d => {
    if (state.version && state.version !== d.version) return location.reload();
    Object.assign(state, { ...d, agents: new Map(d.agents.map(a => [a.name, a])), live: true, skew: d.now - Date.now(), out: false, moreEvents: d.events.length >= 100, moreCommands: d.commands.length >= 50 });
  });
  on('beat', () => {});
  on('agent', a => state.agents.set(a.name, a));
  on('removed', name => state.agents.delete(name));
  on('event', e => { state.events = [e, ...state.events].sort((a, b) => b.at - a.at); });
  on('command', c => { state.commands = [c, ...state.commands.filter(o => o.id !== c.id)].sort((a, b) => b.at - a.at); });
  on('jobs', j => { state.jobs = j; });
  on('alerts', a => { state.alerts = a; });
  mine.onerror = () => {
    if (mine !== source) return;
    state.live = false;
    render();
    // Refused, not just cut off: find out whether we are logged out. watchdog tries again otherwise.
    if (mine.readyState === EventSource.CLOSED) call('GET', 'api/usage?agent=-').catch(() => {});
  };
}

// A connection can die without a word. So can the browser's own retrying.
function watchdog() {
  if (state.out || Date.now() - Math.max(state.seen, state.tried ?? 0) < silence && source?.readyState !== EventSource.CLOSED) return;
  if (Date.now() - state.tried < 5000) return;
  state.live = false;
  connect();
}

function signedOut(why) {
  source?.close();
  Object.assign(state, { user: null, out: true, why, live: false });
  if (dialog.open) dialog.close();
  render();
}

// Measurements by where they are shown. While new ones load, the old ones stay and are marked as such.
const cache = new Map();
function load(place, path) {
  let c = cache.get(place);
  if (!c) cache.set(place, c = {});
  const retry = c.failed ? 10_000 : 60_000;
  if (c.path !== path || Date.now() - c.at > retry) {
    if (c.path !== path) c.failed = false;
    Object.assign(c, { path, at: Date.now() });
    const done = more => { if (c.path === path) { Object.assign(c, more); render(); } };
    call('GET', path).then(data => done({ data, of: path, failed: false }), () => done({ failed: true }));
  }
  return { data: c.data, old: c.of !== path, failed: c.failed && c.of !== path };
}

// Chart data is only made anew when what it came from changed, so a chart someone reads isn't redrawn all the time.
const made = new Map();
function once(place, from, make) {
  const m = made.get(place);
  if (m && m.from.length === from.length && m.from.every((f, i) => f === from[i])) return m.data;
  const data = make();
  made.set(place, { from, data });
  return data;
}

function say(text, bad, undo) {
  toast.replaceChildren(h('span', text), undo ? h('button.link', { onclick: () => { toast.hidePopover(); undo(); } }, 'Undo') : '');
  toast.className = bad ? 'bad' : '';
  toast.hidePopover();
  toast.showPopover(); // in the top layer, so also above a dialog
  clearTimeout(say.timer);
  say.timer = setTimeout(() => toast.hidePopover(), bad || undo ? 8000 : 4000);
}

// What was asked and not answered yet, so that nobody asks twice.
const busy = new Set();
async function command(agent, name, args = {}, minutes = 0, undo) {
  const key = `${agent} ${name} ${Object.values(args)[0] ?? ''}`, text = L.commandText(name, args, state.agents.get(agent));
  if (busy.has(key)) return;
  busy.add(key);
  render();
  try {
    const c = await call('POST', `api/agents/${agent}/commands`, { name, args, ...minutes && { minutes } });
    if (c.status === 'failed') say(`${text}: ${c.output}`, true);
    else if (c.status === 'sent') say(`${text}: no answer yet. It may still happen.`, true);
    else say(`${text[0].toUpperCase()}${text.slice(1)}${minutes ? ` for ${L.duration(minutes * 60_000)}` : ''}`, false, undo);
  } catch (e) { say(`Not done: ${text}. ${e.message[0].toUpperCase()}${e.message.slice(1)}.`, true); }
  busy.delete(key);
  render();
}

const attempt = (method, path, body) => call(method, path, body).catch(e => say(e.message, true));

// ---- moving a device to another link

const spans = [[60, '1 hour'], [120, '2 hours'], [240, '4 hours'], [0, 'Until changed']];

// The last moves made in this browser, offered again with one tap.
const recent = () => { try { return JSON.parse(localStorage.moves ?? '[]'); } catch { return []; } };

function move(agent, d, link, minutes) {
  const back = d.chosen, left = d.until ? Math.max(1, Math.round((d.until - now()) / 60_000)) : 0;
  if (link !== 'auto') localStorage.moves = JSON.stringify([{ agent: agent.name, ip: d.ip, link, minutes }, ...recent().filter(m => m.ip !== d.ip || m.agent !== agent.name)].slice(0, 3));
  command(agent.name, 'route', { device: d.ip, link }, link === 'auto' ? 0 : minutes, () => command(agent.name, 'route', { device: d.ip, link: back }, back === 'auto' ? 0 : left));
}

function askRoute(agent, d) {
  const links = L.data(agent, 'links').links;
  const left = d.until && Math.max(1, Math.round((d.until - now()) / 60_000));
  const choices = left ? [[left, `Until ${at(d.until)}`], ...spans] : spans;
  ask(d.name || d.ip, [
    h('p', `Uses ${d.via || 'no link'} now${d.why ? `, ${d.why}` : ''}${d.until ? ` until ${at(d.until)}` : ''}.`),
    h('fieldset.pills', h('legend', 'For how long'), choices.map(([n, text], i) => h('label', h('input', { type: 'radio', name: 'minutes', value: `${n}`, checked: left ? i === 0 : n === 120 }), h('span', text)))),
    h('div.choices', links.map(l => h('button', { type: 'submit', name: 'link', value: l.name }, dot(l), h('b', l.name), h('span.muted', linkWord(l) || (d.via === l.name ? 'in use' : '')))),
      d.chosen !== 'auto' && h('button', { type: 'submit', name: 'link', value: 'auto' }, h('b', 'Back to automatic'))),
    h('p.muted', 'If the link goes down or bad, the device uses another until it is back.'),
  ], null, f => { move(agent, d, f.get('link'), +f.get('minutes')); });
}

// ---- dialogs

function ask(title, content, action, run, { danger, keep } = {}) {
  const form = h('form', { onsubmit: async e => {
    e.preventDefault();
    const buttons = [...form.querySelectorAll('button[type=submit]')], problem = form.querySelector('.problem');
    const values = new FormData(form, e.submitter);
    for (const b of buttons) b.disabled = true;
    problem.textContent = '';
    try { if (await run(values) !== true) dialog.close(); } catch (err) { problem.textContent = err.message; }
    for (const b of buttons) b.disabled = false;
  } },
  h('h2', { id: 'dialog-title' }, title), content, h('p.problem', { role: 'alert' }),
  h('div.actions', h('button', { type: 'button', onclick: () => dialog.close() }, action === null || action ? 'Cancel' : 'Close'),
    action && h(`button${danger ? '.danger' : '.primary'}`, { type: 'submit' }, action)));
  dialog.replaceChildren(form);
  dialog.keep = keep; // holds something that can't be had again: only its button closes it
  if (!dialog.open) dialog.showModal();
}
dialog.addEventListener('click', e => { if (e.target === dialog && !dialog.keep) dialog.close(); });
dialog.addEventListener('cancel', e => { if (dialog.keep) e.preventDefault(); });

const field = (label, control, hint) => h('label.field', { key: label }, h('span', label), control, hint && h('small', hint));
const select = (name, options, value, onchange) => h('select', { name, onchange, value: value ?? [options[0]].flat()[0] }, options.map(o => { const [v, text] = [o, o].flat(); return h('option', { value: v }, text); }));

function askPower(agent, name) {
  const what = { suspend: 'Put to sleep', shutdown: 'Shut down', reboot: 'Restart' }[name];
  ask(`${what} ${agent.name}?`, h('p', name === 'suspend' ? 'Nothing here can wake it again: someone has to be at the machine.' : 'Unsaved work on it is lost.'), what, () => { command(agent.name, name); }, { danger: true });
}

const serverTime = () => state.offset === -new Date().getTimezoneOffset() ? '' : `The server's time (${state.zone})`;

function askJob() {
  const can = agents().filter(a => a.commands?.length);
  if (!can.length) return say('No agent offers commands yet', true);
  const pick = { agent: can[0].name, repeat: 'daily' };
  const set = key => e => { pick[key] = e.target.value; morph(body, build()); };
  const build = () => {
    const a = state.agents.get(pick.agent), spec = a.commands.find(c => c.name === pick.name) ?? a.commands[0];
    pick.name = spec.name;
    const zone = serverTime();
    return h('div',
      field('On', select('agent', can.map(c => c.name), pick.agent, set('agent'))),
      field('Do', select('name', a.commands.map(c => c.name), spec.name, set('name'))),
      (spec.args ?? []).map(arg => {
        const options = arg.options ?? (arg.name === 'device' ? L.devices(a).filter(d => d.reserved).map(d => [d.ip, d.name || d.ip]) : null);
        return field(arg.name[0].toUpperCase() + arg.name.slice(1), options?.length ? select(`arg ${arg.name}`, options) : h('input', { name: `arg ${arg.name}`, required: true }));
      }),
      field('When', select('repeat', [['once', 'Once'], ['daily', 'Every day'], ['weekdays', 'Weekdays'], ['weekends', 'Weekends'], ['cron', 'Cron expression']], pick.repeat, set('repeat'))),
      { once: () => field('Day and time', h('input', { type: 'datetime-local', name: 'at', required: true })),
        cron: () => field('Expression', h('input', { name: 'cron', required: true, placeholder: '30 22 * * 1-5' }), `minute hour day month weekday. ${zone}`),
      }[pick.repeat]?.() ?? field('At', h('input', { type: 'time', name: 'time', required: true }), zone),
      field('Note', h('input', { name: 'note', maxlength: 100 }), 'Optional'));
  };
  const body = build();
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
      h('div.secret', h('code', r.token), h('button', { type: 'button', onclick: () => navigator.clipboard.writeText(r.token).then(() => say('Copied'), () => say('The browser refused. Select it and copy it yourself.', true)) }, 'Copy')),
      h('p', 'On that machine, put it in ', h('code', '/etc/warden/token'), ' and this in ', h('code', '/etc/warden/warden.json'), ':'),
      h('pre', JSON.stringify({ server: location.origin, token_file: '/etc/warden/token', system: { disks: ['/'] } }, null, 2)),
      h('p', 'Then run ', h('code', 'warden check'), ' there.'),
    ], '', null, { keep: true });
    return true;
  };
  if (name) ask(`New token for ${name}?`, h('p', 'Its current token stops working at once.'), 'Replace', () => token(name), { danger: true });
  else ask('Add an agent', field('Name', h('input', { name: 'name', required: true, pattern: '[a-z0-9][a-z0-9_\\-]{0,30}', autocapitalize: 'off', autocomplete: 'off', spellcheck: 'false' }), 'Lower-case letters, digits, - and _'), 'Create token', f => token(f.get('name')));
}

// ---- pieces

const paths = {
  good: 'M3 8.5 6.5 12 13 4.5', bad: 'M4 4l8 8M12 4l-8 8', warn: 'M8 3v6.5M8 12.5v.01', off: 'M4 8h8', info: 'M8 7v5.5M8 3.5v.01',
  now: 'M8 1.5 2.5 4v4c0 3.5 2.5 5.5 5.5 6.5 3-1 5.5-3 5.5-6.5V4z', devices: 'M2 3.5h9v6H2zM5 12.5h3M13 6h1.5v7H10.5V9.5', charts: 'M2 13.5h12M3 10l3-4 3 2.5 4-5.5', activity: 'M6 4h8M6 8h8M6 12h8M2.5 4v.01M2.5 8v.01M2.5 12v.01', more: 'M3 8v.01M8 8v.01M13 8v.01', open: 'M6 3.5 10.5 8 6 12.5',
};
const icon = (name, kind = name) => s('svg', { viewBox: '0 0 16 16', class: `icon ${kind}`, 'aria-hidden': 'true' }, s('path', { d: paths[name] }));
const chip = (tone, text) => h(`span.chip.${tone}`, icon(tone), text);
const when = t => h('time', { title: new Date(t).toLocaleString(), datetime: new Date(t).toISOString() }, L.ago(t, now()));
const sameDay = (a, b) => new Date(a).toDateString() === new Date(b).toDateString();
const clock = t => new Date(t).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
const day = t => sameDay(t, now()) ? 'Today' : sameDay(t, now() - 864e5) ? 'Yesterday' : sameDay(t, now() + 864e5) ? 'Tomorrow' : new Date(t).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' });
const at = t => sameDay(t, now()) ? clock(t) : `${day(t)} ${clock(t)}`;
const date = d => d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' });
const button = (text, onclick, kind = '', more = {}) => h(`button${kind}`, { onclick, ...more }, text);
const empty = text => h('p.empty', text);

const linkTone = l => l.status !== 'online' ? 'bad' : l.degraded ? 'warn' : 'good';
const linkWord = l => l.status !== 'online' ? l.status === 'offline' ? 'down' : l.status : l.degraded ? 'bad' : '';
const dot = l => icon(linkTone(l));

function meter(pct, label, tone = pct >= 90 ? 'warn' : '') {
  return h('div.meter', { role: 'meter', 'aria-valuenow': Math.round(pct), 'aria-valuemin': 0, 'aria-valuemax': 100, 'aria-label': label }, h(`i${tone && `.${tone}`}`, { width: `${Math.min(100, Math.max(0, pct))}%` }));
}

const series = (agent, metrics, hours, points = 300) => `api/series?agent=${agent}&hours=${hours}&points=${points}&${metrics.map(m => `metric=${encodeURIComponent(m)}`).join('&')}`;

const STRIP = 48;
function strip(a, l) {
  const names = L.data(a, 'links').links.slice(0, 5).map(x => x.name); // the server takes 16 metrics at once
  const { data } = load(`strip ${a.name}`, series(a.name, names.flatMap(n => [`up:${n}`, `loss:${n}`, `latency:${n}`]), 24, 288));
  const parts = data ? L.health(data.series, l.name, data.from, data.to, STRIP) : Array(STRIP).fill('');
  return h('div.strip', { role: 'img', 'aria-label': `Last 24 hours: ${L.healthText(parts, 24)}`, title: `Last 24 hours: ${L.healthText(parts, 24)}` }, parts.map(p => h(`i${p && `.${p}`}`)));
}

const fact = (name, ...value) => h('div.fact', { key: name }, h('dt', name), h('dd', value));

function linkRow(a, l) {
  const active = L.data(a, 'links').active === l.name, used = a.usage?.[l.name] ?? 0, use = L.allowance(l, used, new Date(now()));
  const live = fresh(a);
  const word = linkWord(l), over = use.over > 0 && `On pace to go ${L.bytes(use.over)} over by ${date(use.end)}`;
  return h('details.item', { key: `link ${l.name}` },
    h('summary', dot(l), h('span.what', h('b', l.name), active && h('span.tag', 'in use'), h('span.muted', word && `${word}${l.degraded ? `, ${L.percent(l.loss_pct)} loss` : ''}`)),
      h('span.side', live && l.status === 'online' ? ['↓ ', L.bits(l.rx_bps)] : '–'), icon('open'), strip(a, l),
      use.pct != null && h('span.wide', meter(use.pct, `${l.name} data used`, use.pct >= 95 ? 'bad' : over || use.pct >= 80 ? 'warn' : ''), h('span', { class: over ? 'amber' : 'muted' }, `${L.bytes(used)} of ${L.bytes(l.cap_bytes)}${over ? `. ${over}` : ''}`))),
    h('dl.facts', fact('Upload', live ? L.bits(l.tx_bps) : '–'), fact('Latency', live ? L.ms(l.latency_ms) : '–'), fact('Packet loss', live ? L.percent(l.loss_pct) : '–'),
      fact(`Since ${date(use.start)}`, L.bytes(used)), use.pct != null && fact('Starts over', date(use.end))));
}

const powers = { on: ['good', 'on'], asleep: ['off', 'asleep'], off: ['off', 'off'], restarting: ['info', 'restarting'], waking: ['info', 'waking'], stopped: ['off', 'agent stopped'], new: ['off', 'never connected'], lost: ['bad', 'not answering'], unknown: ['off', 'unknown'] };

function facts(m) {
  const a = m.agent;
  if (!a) return h('p.muted', 'It has no agent, so all that can be done is wake it.');
  if (m.power !== 'on') return h('p.muted', a.seen ? ['Last seen ', when(a.seen), '.'] : 'Put its token on it and start the agent.');
  const sys = L.data(a, 'system'), ads = L.data(a, 'adblock'), ups = L.data(a, 'ups'), temps = L.data(a, 'sensors')?.temps ?? [];
  const hot = temps.reduce((x, t) => t.c > (x?.c ?? -99) ? t : x, null);
  return h('dl.facts',
    sys?.boot_time && fact('Running for', L.duration(now() - sys.boot_time * 1000)), sys?.load && fact('Load', L.plain(sys.load[0])),
    sys?.mem_pct != null && fact('Memory', meter(sys.mem_pct, 'Memory used'), `${L.percent(sys.mem_pct)} of ${L.memory(sys.mem_bytes)}`),
    (sys?.disks ?? []).map(d => fact(`Disk ${d.mount}`, meter(d.used_pct, `${d.mount} used`), `${L.percent(d.used_pct)} of ${L.bytes(d.bytes)}`)),
    hot && fact('Hottest', `${L.degrees(hot.c)}, ${hot.label || hot.chip}`),
    ups && fact('UPS', [{ mains: 'on mains', battery: 'on battery', low: 'battery nearly empty' }[ups.status] ?? 'unknown', ups.charge_pct != null && L.percent(ups.charge_pct), ups.runtime_min != null && `lasts ${L.duration(ups.runtime_min * 60_000)}`, ups.watts != null && `${ups.watts} W`].filter(Boolean).join(', ')),
    ads && fact('Ad blocking', ads.domains ? `${ads.domains.toLocaleString()} domains` : `no list (${ads.status})`),
    a.version && fact('Agent', a.version));
}

function machineRow(m) {
  const can = n => admin() && state.live && m.power === 'on' && m.agent?.commands?.some(c => c.name === n);
  const waits = n => busy.has(`${n === 'wake' ? m.waker : m.name} ${n} ${n === 'wake' ? m.name : ''}`);
  const [tone, word] = powers[m.power], troubles = Object.entries(m.power === 'on' ? m.agent?.modules ?? {} : {}).filter(([, v]) => v.error);
  const canWake = m.waker || agents().some(a => L.data(a, 'wake')?.machines.some(x => x.name === m.name));
  const sleep = () => canWake ? command(m.name, 'suspend') : askPower(m.agent, 'suspend');
  return h('div.item.machine', { key: `machine ${m.name}` },
    h('details', h('summary', icon(tone), h('span.what', h('b', m.name), h('span.muted', word, m.power !== 'on' && m.since > 0 && [' ', when(m.since)])), icon('open')),
      facts(m),
      (can('reboot') || can('shutdown')) && h('div.buttons', can('reboot') && button(waits('reboot') ? 'Restarting…' : 'Restart', () => askPower(m.agent, 'reboot'), '', { disabled: waits('reboot') }), can('shutdown') && button(waits('shutdown') ? 'Shutting down…' : 'Shut down', () => askPower(m.agent, 'shutdown'), '', { disabled: waits('shutdown') }))),
    can('suspend') && h('button', { key: 'sleep', onclick: sleep, disabled: waits('suspend'), 'aria-label': `Sleep ${m.name}` }, waits('suspend') ? 'Sleeping…' : 'Sleep'),
    admin() && state.live && m.waker && !['on', 'waking', 'new'].includes(m.power) && h('button.primary', { key: 'wake', disabled: waits('wake'), onclick: () => command(m.waker, 'wake', { machine: m.name }), 'aria-label': `Wake ${m.name}` }, waits('wake') ? 'Waking…' : 'Wake'),
    troubles.length > 0 && h('p.trouble', { key: 'trouble' }, troubles.map(([k, v]) => h('span', icon('warn'), `${k}: ${v.error}`))));
}

const openAlerts = () => state.alerts.filter(a => !a.closed);
function alertRow(a) {
  return h('li', { key: `a${a.id}` }, icon(a.closed ? 'good' : a.severity === 'critical' ? 'bad' : 'warn'),
    h('span', h('b', a.text), h('span.muted', a.closed ? `${at(a.opened)}, lasted ${L.duration(a.closed - a.opened)}` : `for ${L.duration(now() - a.opened)}${a.muted ? ', muted' : ''}`)),
    admin() && !a.closed && button(a.muted ? 'Unmute' : 'Mute', () => attempt('POST', 'api/mutes', { key: a.key, muted: !a.muted }), '.link', { 'aria-label': `${a.muted ? 'Unmute' : 'Mute'}: ${a.text}` }));
}

function eventRow(e) {
  const [tone, text] = L.describe(e);
  return h('li', { key: `e${e.id}` }, icon(tone), h('span', h('b', e.agent), ` ${text}`), h('time', { title: new Date(e.at).toLocaleString() }, clock(e.at)));
}

function commandRow(c) {
  const tone = { ok: 'good', failed: 'bad', lost: 'warn', sent: 'info' }[c.status];
  return h('li', { key: `c${c.id}` }, icon(tone), h('span', h('b', c.by), ` asked: ${L.commandText(c.name, c.args, state.agents.get(c.agent))}`,
    c.status !== 'ok' && h('span.muted', { sent: 'waiting for an answer', lost: 'no answer; it may have happened' }[c.status] ?? c.output)), h('time', { title: new Date(c.at).toLocaleString() }, clock(c.at)));
}

// Rows under a heading for each day.
function byDay(items) {
  const out = [];
  for (const i of items) {
    const d = day(i.at);
    if (out.at(-1)?.d !== d) out.push({ d, rows: [] });
    out.at(-1).rows.push(i.row);
  }
  return out.map(({ d, rows }) => h('section', { key: d }, h('h3', d), h('ul.rows', rows)));
}

const quiet = new Set(['device_joined', 'device_left']);

// ---- pages

const segments = (label, options, value, set) => h('div.segments', { role: 'group', 'aria-label': label }, options.map(([v, text]) => h('button', { key: v, 'aria-pressed': `${value === v}`, onclick: () => { set(v); render(); } }, text)));
let hours = 24, only = 'all', find = '';

const pages = {
  now: ['Now', () => {
    const top = L.headline({ live: state.live, agents: agents(), alerts: state.alerts });
    const all = L.machines(agents()), list = routers();
    return [
      h(`section.banner.${top.tone}`, { key: 'top' }, h('div', icon(top.tone), h('h1', { role: 'status' }, top.text)),
        !agents().length && h('p', admin() ? ['Add one under ', h('a', { href: '#more' }, 'More'), '.'] : 'An admin can add one.'),
        openAlerts().length > 0 && h('ul.rows', openAlerts().map(alertRow))),
      h('div.columns', { key: 'columns' },
        h('div', list.map(a => h('section', { key: a.name, class: fresh(a) ? '' : 'stale' },
          h('h2', list.length > 1 ? `Internet, ${a.name}` : 'Internet', !fresh(a) && h('span.muted', 'as last seen ', when(a.online ? state.seen + state.skew : a.seen))),
          h('div.items', L.data(a, 'links').links.map(l => linkRow(a, l))), moves(a)))),
        h('div', all.length > 0 && h('section', { class: state.live ? '' : 'stale' }, h('h2', 'Machines'), h('div.items', all.map(machineRow))),
          h('section', h('h2', 'Lately'), state.events.some(e => !quiet.has(e.kind)) ? byDay(state.events.filter(e => !quiet.has(e.kind)).slice(0, 5).map(e => ({ at: e.at, row: eventRow(e) }))) : empty('Nothing has happened yet')))),
    ];
  }],

  devices: ['Devices', () => {
    const list = agents().filter(a => L.data(a, 'devices'));
    if (!list.length) return [h('h1', 'Devices'), empty('No agent reports the devices on the network.')];
    return list.map(a => deviceList(a, list.length > 1));
  }],

  charts: ['Charts', () => {
    const list = L.machines(agents()).filter(m => m.agent && m.agent.reason !== 'never').sort((a, b) => !!L.data(b.agent, 'links') - !!L.data(a.agent, 'links'));
    return [
      h('div.bar', { key: 'bar' }, h('h1', 'Charts'), segments('Time shown', [[3, '3 hours'], [24, 'Day'], [168, 'Week'], [720, 'Month']], hours, v => { hours = v; })),
      !list.length && empty('Nothing measured yet'),
      list.map(m => charts(m.agent)),
    ];
  }],

  activity: ['Activity', () => {
    // Only as far back as both lists go: what is older would look as if nothing had been asked then.
    const oldest = (list, more) => more && list.length ? list.at(-1).at : 0;
    const since = Math.max(oldest(state.events, state.moreEvents), oldest(state.commands, state.moreCommands));
    const items = [...only === 'asked' ? [] : state.events.map(e => ({ at: e.at, row: eventRow(e) })), ...state.commands.map(c => ({ at: c.at, row: commandRow(c) }))].filter(i => i.at >= since).sort((a, b) => b.at - a.at);
    return [
      h('div.bar', { key: 'bar' }, h('h1', 'Activity'), segments('Shown', [['all', 'All'], ['asked', 'Commands'], ['problems', 'Problems']], only, v => { only = v; })),
      only === 'problems' ? state.alerts.length ? h('ul.rows.card', { key: 'alerts' }, state.alerts.map(alertRow)) : empty('No problems so far')
        : [byDay(items), !items.length && empty(only === 'asked' ? 'Nobody has asked for anything yet' : 'Nothing has happened yet'), (state.moreEvents || state.moreCommands) && button('Show older', older, '', { key: 'older' })],
    ];
  }],

  more: ['More', () => {
    const zone = serverTime();
    return [
      h('section', { key: 'jobs' }, h('div.bar', h('h2', 'Schedule'), admin() && button('Add', askJob, '.primary')),
        state.jobs.length ? h('ul.rows.card', state.jobs.map(jobRow)) : empty('Nothing is planned. Have the PC sleep at night, or a device use another link in the evening.'),
        h('p.muted', `If its machine is off at that time, a command is skipped.${zone ? ` Repeating times are in ${state.zone}, the server's time.` : ''}`)),
      h('section', { key: 'agents' }, h('div.bar', h('h2', 'Agents'), admin() && button('Add', () => askAgent(), '.primary')),
        agents().length ? h('ul.rows.card', agents().map(a => h('li', { key: a.name }, icon(a.online ? 'good' : 'off'),
          h('span', h('b', a.name), h('span.muted', a.online ? 'online' : a.reason === 'never' ? 'never connected' : ['last seen ', when(a.seen)], a.version && `, version ${a.version}`)),
          admin() && h('div.buttons', button('New token', () => askAgent(a.name), '', { 'aria-label': `New token for ${a.name}` }),
            button('Remove', () => ask(`Remove ${a.name}?`, h('p', 'Its token stops working, and its measurements and schedule are deleted. Its activity is kept.'), 'Remove', () => call('DELETE', `api/agents/${a.name}`), { danger: true }), '', { 'aria-label': `Remove ${a.name}` }))))) : empty('None yet')),
      h('section', { key: 'you' }, h('h2', 'You'), h('div.card', h('p', `${state.user.name}, ${admin() ? 'admin' : 'viewer: you can look, not change anything'}`),
        h('p.muted', 'People are added and removed on the server, with ', h('code', 'wardend user'), '.'), button('Log out', () => attempt('POST', 'api/logout').then(() => signedOut())))),
    ];
  }],
};

// Devices moved for now, and the last moves to make again.
function moves(a) {
  if (!L.data(a, 'devices')) return null;
  const list = L.devices(a, state.jobs), may = admin() && fresh(a) && L.data(a, 'links').can_route;
  const again = may ? recent().filter(m => m.agent === a.name).map(m => ({ ...m, d: list.find(d => d.ip === m.ip && d.reserved) })).filter(m => m.d && m.d.chosen === 'auto' && L.data(a, 'links').links.some(l => l.name === m.link)) : [];
  const waits = d => busy.has(`${a.name} route ${d.ip}`);
  return h('div.moves', { key: 'moves' }, list.filter(d => d.chosen !== 'auto').map(d => h('p', { key: d.ip }, h('span', h('b', d.name || d.ip), ` on ${d.via || 'no link'}`, d.via !== d.chosen && ` (${d.why})`, d.until && ` until ${at(d.until)}`),
    may && button(waits(d) ? 'Ending…' : 'End', () => move(a, d, 'auto', 0), '.link', { disabled: waits(d), 'aria-label': `${d.name || d.ip} back to automatic` }))),
  h('div.buttons', again.map(m => button(`${m.d.name || m.ip} → ${m.link}${m.minutes ? ` · ${L.duration(m.minutes * 60_000)}` : ''}`, () => move(a, m.d, m.link, m.minutes), '', { key: m.ip, disabled: waits(m.d) })), may && h('a.button', { key: 'other', href: '#devices' }, again.length ? 'Other device' : 'Move a device')));
}

function deviceList(a, many) {
  const all = L.devices(a, state.jobs), may = admin() && fresh(a) && L.data(a, 'links')?.can_route, trouble = a.modules.devices.error;
  const list = all.filter(d => `${d.name ?? ''} ${d.ip}`.toLowerCase().includes(find.toLowerCase()));
  const links = L.data(a, 'links')?.links ?? [];
  const groups = links.length ? [...links.map(l => [l.name, h('h2', dot(l), `On ${l.name}`), list.filter(d => d.via === l.name)]), ['', h('h2', 'Without internet'), list.filter(d => !d.via)]] : [['all', null, list]];
  const row = d => {
    const inside = [h('span.what', h('b', d.name || 'Unnamed'), h('span.muted', [d.ip, d.away ? 'away' : d.link === 'wifi' ? `Wi-Fi ${d.band ?? ''}${d.signal ? `, ${d.signal >= -60 ? 'strong' : d.signal >= -72 ? 'fair' : 'weak'}` : ''}` : d.link === 'wired' ? 'wired' : ''].filter(Boolean).join(' · '))),
      h('span.side.muted', d.until ? `until ${at(d.until)}` : d.why)];
    return may && d.reserved ? h('button', { key: d.ip, onclick: () => askRoute(a, d), disabled: busy.has(`${a.name} route ${d.ip}`) }, inside, icon('open')) : h('div', { key: d.ip }, inside);
  };
  return h('div', { key: a.name, class: fresh(a) ? '' : 'stale' },
    h('div.bar', h('h1', many ? `Devices, ${a.name}` : 'Devices', ' ', h('span.muted', `${all.filter(d => !d.away).length}`)),
      all.length > 12 && h('input', { type: 'search', placeholder: 'Find', 'aria-label': 'Find a device', oninput: e => { find = e.target.value; render(); } })),
    !fresh(a) && h('p.muted', 'As last seen ', when(a.online ? state.seen + state.skew : a.seen)),
    trouble && h('p.trouble', h('span', icon('warn'), trouble)),
    h('div.groups', groups.filter(g => g[2].length).map(([k, title, some]) => h('section', { key: k }, title, h('div.devices', some.map(row))))),
    !list.length && empty('No such device'),
    may && all.some(d => !d.reserved) && h('p.muted', 'Tap a device to move it. One without a reserved address stays where it is.'));
}

function charts(a) {
  const links = L.data(a, 'links')?.links ?? [], names = links.map(l => l.name).slice(0, 8);
  const temps = [...new Set((L.data(a, 'sensors')?.temps ?? []).map(t => t.chip))].slice(0, 8);
  const draw = (place, title, format, list, floor) => {
    const got = load(`${a.name} ${place}`, series(a.name, list.map(x => x[0]), hours));
    return h('div.card', { key: place }, h('w-chart', { data: once(`${a.name} ${place}`, [got.data, got.old, got.failed, list.map(x => x[0]).join()], () => ({
      title, format, floor, waiting: !got.data, old: got.old, failed: got.failed, from: got.data?.from, to: got.data?.to, step: got.data?.step,
      series: list.map(([metric, name, slot]) => ({ name, slot, points: got.data?.series[metric] ?? [] })),
    })) }));
  };
  const by = kind => names.map((n, i) => [`${kind}:${n}`, n, i + 1]);
  const usage = names.length ? load(`${a.name} usage`, `api/usage?agent=${a.name}&days=30`) : {};
  return h('section', { key: a.name }, h('h2', a.name), h('div.charts',
    names.length > 0 && [draw('rx', 'Download', L.bits, by('rx'), 1e6), draw('tx', 'Upload', L.bits, by('tx'), 1e6), draw('latency', 'Latency', L.ms, by('latency'), 50), draw('loss', 'Packet loss', L.percent, by('loss'), 5),
      h('div.card.full', { key: 'usage' }, h('w-chart', { data: once(`${a.name} usage`, [usage.data, usage.failed, names.join()], () => ({
        title: 'Data per day, last 30 days', format: L.bytes, waiting: !usage.data, failed: usage.failed, series: names.map((name, i) => ({ name, slot: i + 1 })), bars: L.perDay(usage.data ?? [], names, 30, new Date(now())),
      })) }))],
    L.data(a, 'system') && [draw('load', 'Load', L.plain, [['load', 'Load', 1]], 1), draw('mem', 'Memory', L.percent, [['mem', 'Memory', 1]], 100)],
    temps.length > 0 && draw('temp', 'Temperature', L.degrees, temps.map((t, i) => [`temp:${t}`, t, i + 1]), 60)));
}

function jobRow(j) {
  const text = L.commandText(j.name, j.args, state.agents.get(j.agent));
  return h('li', { key: j.id }, h('span', h('b', text[0].toUpperCase() + text.slice(1)), h('span.muted', [j.cron && L.cronText(j.cron), j.enabled ? `next ${at(j.next)}` : 'paused', `on ${j.agent}`, `by ${j.by}`, j.note].filter(Boolean).join(' · ')),
    j.last > 0 && h('span.muted', `Last ${at(j.last)}: ${j.result || 'running'}`)),
  admin() && h('div.buttons', !L.isReturn(j) && button(j.enabled ? 'Pause' : 'Resume', () => attempt('PATCH', `api/jobs/${j.id}`, { enabled: !j.enabled }), '', { 'aria-label': `${j.enabled ? 'Pause' : 'Resume'}: ${text}` }),
    button('Delete', () => ask('Delete this?', h('p', L.isReturn(j) ? `${text} will not happen by itself then.` : text), 'Delete', () => call('DELETE', `api/jobs/${j.id}`), { danger: true }), '', { 'aria-label': `Delete: ${text}` })));
}

async function older() {
  const get = async (key, more, path) => {
    if (!state[more]) return;
    const list = await attempt('GET', `api/${path}?limit=100&before=${state[key].at(-1).at}`);
    if (!list) return;
    state[key].push(...list);
    state[more] = list.length >= 100;
  };
  await Promise.all([get('events', 'moreEvents', 'events'), get('commands', 'moreCommands', 'commands')]);
  render();
}

function login() {
  return h('form.login.card', { key: 'login', onsubmit: async e => {
    e.preventDefault();
    const f = new FormData(e.target);
    try { state.user = await call('POST', 'api/login', { name: f.get('name'), password: f.get('password') }); state.out = false; connect(); render(); } catch (err) { say(err.message[0].toUpperCase() + err.message.slice(1), true); }
  } }, h('h1', 'Warden'), state.why && h('p', { role: 'status' }, state.why), field('Name', h('input', { name: 'name', autocomplete: 'username', autocapitalize: 'off', required: true })),
  field('Password', h('input', { name: 'password', type: 'password', autocomplete: 'current-password', required: true })), h('button.primary', 'Log in'));
}

const page = () => pages[location.hash.slice(1)] ? location.hash.slice(1) : 'now';

function view() {
  if (state.out) { document.title = 'Log in · Warden'; return h('div', { id: 'app' }, login()); }
  if (!state.seen) return h('div', { id: 'app' }, empty('Connecting…'));
  const here = page(), count = openAlerts().filter(a => !a.muted).length;
  document.title = `${count ? `(${count}) ` : ''}${pages[here][0]} · Warden`;
  return h('div', { id: 'app' },
    h('nav', { key: 'nav' }, h('a.brand', { href: '#now' }, h('img', { src: 'favicon.svg', alt: '' }), 'Warden'),
      h('div.tabs', Object.entries(pages).map(([k, [text]]) => h('a', { key: k, href: `#${k}`, 'aria-current': k === here && 'page' }, icon(k), text)))),
    !state.live && h('p.notice', { key: 'stale', role: 'status' }, h('span', 'No connection to the control plane. This is how it was ', when(state.seen + state.skew), '.')),
    h('main', { key: here }, pages[here][1]()));
}

let due = false;
function render() {
  if (due) return;
  due = true;
  requestAnimationFrame(() => { due = false; morph(app, view()); });
}

addEventListener('hashchange', () => { if (dialog.open && !dialog.keep) dialog.close(); render(); scrollTo(0, 0); });
setInterval(() => { watchdog(); if (!document.hidden) render(); }, 5000); // "3 min ago" goes on
document.addEventListener('visibilitychange', () => { if (!document.hidden) { watchdog(); render(); } });
connect();
render();
