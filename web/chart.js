// <w-chart> draws lines over time or stacked bars per day. Give it all it shows as .data:
//   {title, format, from, to, step, series: [{name, slot, points: [[ms, value]]}], floor}   lines
//   {title, format, bars: [{date, values}], series: [{name, slot}]}                         bars
//   {spark: true, label, from, to, step, series: [one]}                                     a small line without axes

import { h, s } from './dom.js';
import { ticks, timeTicks, runs, nearest, duration } from './logic.js';

const M = { top: 10, right: 12, bottom: 24, left: 62 }, H = 190;
const clock = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
const dayName = new Intl.DateTimeFormat(undefined, { day: 'numeric', month: 'short' });
const full = new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
const longDay = new Intl.DateTimeFormat(undefined, { weekday: 'short', day: 'numeric', month: 'short' });

class Chart extends HTMLElement {
  #data; #size = 0; #at = -1; #watch; #table = false;

  get data() { return this.#data; }
  set data(d) { if (d !== this.#data) { this.#data = d; this.#draw(); } }

  connectedCallback() {
    this.#watch = new ResizeObserver(([e]) => {
      const w = Math.round(e.contentRect.width);
      if (w && w !== this.#size) { this.#size = w; this.#draw(); }
    });
    this.#watch.observe(this);
  }
  disconnectedCallback() { this.#watch.disconnect(); }

  #draw() {
    const d = this.#data, w = this.#size;
    if (!d || !w) return;
    if (d.spark) return this.replaceChildren(this.#spark(d, w));
    const head = h('div.chart-head', h('h3', d.title),
      h('button.link', { 'aria-pressed': `${this.#table}`, onclick: () => { this.#table = !this.#table; this.#draw(); } }, this.#table ? 'Chart' : 'Table'));
    const focus = this.contains(document.activeElement) && document.activeElement.nodeName;
    const none = d.bars ? d.bars.every(b => b.values.every(v => !v)) : d.series.every(x => !x.points.length);
    this.replaceChildren(head,
      d.series.length > 1 ? h('ul.legend', d.series.map(x => h('li', h(`span.key.s${x.slot}`), x.name))) : '',
      none ? h('p.empty', d.waiting ? 'Loading…' : 'Nothing measured in this time') : this.#table ? this.#rows(d) : d.bars ? this.#bars(d, w) : this.#lines(d, w));
    if (focus === 'BUTTON') this.querySelector('button').focus();
    else if (focus === 'svg') this.querySelector('svg')?.focus();
  }

  #spark(d, w) {
    const hgt = 36, pts = d.series[0].points, max = Math.max(...pts.map(p => p[1]), 1e-9) * 1.05;
    const x = t => (t - d.from) / (d.to - d.from) * w, y = v => hgt - 1.5 - v / max * (hgt - 4);
    return s('svg', { width: w, height: hgt, class: 'spark', role: 'img', 'aria-label': d.label },
      ...runs(pts, d.step).flatMap(r => shape(r, x, y, hgt, d.series[0].slot)));
  }

  #frame(w, max, format, base) {
    const list = ticks(max), top = list.at(-1);
    const y = v => H - M.bottom - v / top * (H - M.top - M.bottom);
    const svg = s('svg', { width: w, height: H, role: 'img', tabindex: 0, 'aria-label': `${this.#data.title}. Arrow keys read values; the Table button lists them.` });
    for (const v of list) {
      svg.append(s('line', { x1: M.left, x2: w - M.right, y1: y(v), y2: y(v), class: v ? 'grid' : 'base' }),
        Object.assign(s('text', { x: M.left - 8, y: y(v) + 4, class: 'tick', 'text-anchor': 'end' }), { textContent: v === 0 ? base ?? '0' : format(v) }));
    }
    return { svg, y };
  }

  // Moves a tooltip with a mark over count places; place gives [x, title, values] for one, at finds one for an x.
  #hover(svg, w, count, at, place, mark) {
    const tip = h('div.tip', { hidden: true }), box = h('div.plot', svg, tip);
    const show = i => {
      this.#at = i;
      mark(i);
      tip.hidden = i < 0;
      if (i < 0) return;
      const [x, title, values] = place(i);
      tip.replaceChildren(h('div.when', title), ...values.map(([slot, name, value]) => h('div.row', h(`span.key.s${slot}`), h('b', value), h('span', name))));
      const tw = tip.offsetWidth;
      tip.style.left = `${x + 14 + tw > w ? Math.max(0, x - 14 - tw) : x + 14}px`;
    };
    svg.addEventListener('pointermove', e => show(at(e.clientX - svg.getBoundingClientRect().left)));
    svg.addEventListener('pointerdown', e => show(at(e.clientX - svg.getBoundingClientRect().left)));
    svg.addEventListener('pointerleave', e => { if (e.pointerType === 'mouse') show(-1); });
    svg.addEventListener('blur', () => show(-1));
    svg.addEventListener('keydown', e => {
      const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
      if (e.key === 'Escape') show(-1);
      if (!step) return;
      e.preventDefault();
      show(this.#at < 0 ? count - 1 : Math.min(count - 1, Math.max(0, this.#at + step)));
    });
    if (this.#at >= count) this.#at = -1;
    if (this.#at >= 0) queueMicrotask(() => show(this.#at)); // new data under a resting pointer
    return box;
  }

  #lines(d, w) {
    const max = Math.max(d.floor ?? 0, ...d.series.flatMap(x => x.points.map(p => p[1])));
    const { svg, y } = this.#frame(w, max, d.format);
    const x = t => M.left + (t - d.from) / (d.to - d.from) * (w - M.left - M.right);
    const { step, list } = timeTicks(d.from, d.to, w / 80);
    for (const t of list) {
      const date = new Date(t), midnight = date.getHours() + date.getMinutes() === 0;
      svg.append(Object.assign(s('text', { x: x(t), y: H - 6, class: 'tick', 'text-anchor': 'middle' }), { textContent: step >= 864e5 || midnight ? dayName.format(date) : clock.format(date) }));
    }
    for (const one of d.series) for (const r of runs(one.points, d.step)) svg.append(...shape(r, x, y, y(0), one.slot, d.series.length === 1));
    const cross = s('line', { y1: M.top, y2: H - M.bottom, class: 'cross', visibility: 'hidden' });
    const dots = d.series.map(one => s('circle', { r: 4, class: `dot s${one.slot}`, visibility: 'hidden' }));
    svg.append(cross, ...dots);
    // Every time that any series has.
    const times = [...new Set(d.series.flatMap(one => one.points.map(p => p[0])))].sort((a, b) => a - b).map(t => [t]);
    const values = i => d.series.map(one => one.points[nearest(one.points, times[i][0], d.step / 2)]);
    return this.#hover(svg, w, times.length,
      px => nearest(times, d.from + (px - M.left) / (w - M.left - M.right) * (d.to - d.from), Infinity),
      i => [x(times[i][0]), full.format(times[i][0]), values(i).map((p, k) => [d.series[k].slot, d.series[k].name, p ? d.format(p[1]) : 'no data'])],
      i => {
        cross.setAttribute('visibility', i < 0 ? 'hidden' : 'visible');
        const at = i < 0 ? [] : values(i);
        if (i >= 0) { cross.setAttribute('x1', x(times[i][0])); cross.setAttribute('x2', x(times[i][0])); }
        dots.forEach((dot, k) => {
          dot.setAttribute('visibility', at[k] ? 'visible' : 'hidden');
          if (at[k]) { dot.setAttribute('cx', x(at[k][0])); dot.setAttribute('cy', y(at[k][1])); }
        });
      });
  }

  #bars(d, w) {
    const { svg, y } = this.#frame(w, Math.max(...d.bars.map(b => b.values.reduce((a, v) => a + v, 0))), d.format);
    const slot = (w - M.left - M.right) / d.bars.length, bw = Math.min(24, Math.max(2, slot * 0.7));
    const x = i => M.left + slot * (i + 0.5);
    const every = Math.ceil(d.bars.length / (w / 80));
    const glow = s('rect', { y: M.top, width: slot, height: H - M.top - M.bottom, class: 'glow', visibility: 'hidden' });
    svg.append(glow);
    d.bars.forEach((b, i) => {
      if ((d.bars.length - 1 - i) % every === 0) svg.append(Object.assign(s('text', i === d.bars.length - 1 ? { x: w, y: H - 6, class: 'tick', 'text-anchor': 'end' } : { x: x(i), y: H - 6, class: 'tick', 'text-anchor': 'middle' }), { textContent: dayName.format(b.date) }));
      let sum = 0;
      const last = b.values.findLastIndex(v => v > 0);
      b.values.forEach((v, k) => {
        const low = y(sum), high = y(sum += v);
        const gap = k === last ? 0 : 2; // the surface shows between two parts
        const tall = low - high - gap;
        if (tall < 0.5) return;
        const r = k === last ? Math.min(4, bw / 2, tall) : 0, l = x(i) - bw / 2;
        svg.append(s('path', { class: `bar s${d.series[k].slot}`, d: `M${l},${low}V${low - tall + r}q0,${-r} ${r},${-r}h${bw - 2 * r}q${r},0 ${r},${r}V${low}z` }));
      });
    });
    return this.#hover(svg, w, d.bars.length,
      px => Math.min(d.bars.length - 1, Math.max(0, Math.floor((px - M.left) / slot))),
      i => [x(i), longDay.format(d.bars[i].date), d.series.map((one, k) => [one.slot, one.name, d.format(d.bars[i].values[k])])],
      i => { glow.setAttribute('visibility', i < 0 ? 'hidden' : 'visible'); if (i >= 0) glow.setAttribute('x', x(i) - slot / 2); });
  }

  #rows(d) {
    let rows;
    if (d.bars) rows = d.bars.map(b => [longDay.format(b.date), ...b.values.map(d.format)]);
    else {
      const times = [...new Set(d.series.flatMap(x => x.points.map(p => p[0])))].sort((a, b) => a - b);
      rows = times.map(t => [full.format(t), ...d.series.map(x => { const i = nearest(x.points, t, d.step / 2); return i < 0 ? '–' : d.format(x.points[i][1]); })]);
    }
    return h('div.scroll', { tabindex: 0 }, h('table',
      h('caption', d.bars ? 'Per day' : `Averages over ${duration(d.step)}`),
      h('thead', h('tr', h('th', d.bars ? 'Day' : 'Time'), d.series.map(x => h('th.num', x.name)))),
      h('tbody', rows.reverse().map(r => h('tr', h('th', r[0]), r.slice(1).map(c => h('td.num', c)))))));
  }
}

// One unbroken stretch as a line, over a wash if filled. A single point becomes a dot.
function shape(run, x, y, floor, slot, filled = true) {
  if (run.length === 1) return [s('circle', { cx: x(run[0][0]), cy: y(run[0][1]), r: 1.5, class: `dot s${slot}` })];
  const line = run.map((p, i) => `${i ? 'L' : 'M'}${x(p[0]).toFixed(1)},${y(p[1]).toFixed(1)}`).join('');
  const out = [s('path', { d: line, class: `line s${slot}` })];
  if (filled) out.unshift(s('path', { d: `${line}V${floor}H${x(run[0][0]).toFixed(1)}z`, class: `wash s${slot}` }));
  return out;
}

customElements.define('w-chart', Chart);
