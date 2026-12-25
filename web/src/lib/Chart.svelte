<!-- Lines over time, or stacked bars per day. The place of a name in names is its colour. -->
<script lang="ts">
  import { DAY, clock, date, dateTime, duration, longDate } from './format';
  import { nearest, runs, ticks, timeTicks, type Day } from './logic';
  import type { Point } from './types';

  interface Props {
    title: string;
    names: string[];
    format: (n: number) => string;
    lines?: { from: number; to: number; step: number; points: Point[][] };
    bars?: Day[];
    floor?: number; // the axis goes at least this high
    old?: boolean; // for another time than asked for
    failed?: boolean;
  }
  let { title, names, format, lines, bars, floor = 0, old, failed }: Props = $props();

  const HEIGHT = 190, TOP = 10, BOTTOM = HEIGHT - 24, LEFT = 62, RIGHT = 12;
  let width = $state(0);
  let table = $state(false);
  let picked = $state(-1); // the stop someone points at

  const inner = $derived(Math.max(1, width - LEFT - RIGHT));
  const x = $derived((t: number) => LEFT + ((t - lines!.from) / (lines!.to - lines!.from)) * inner);
  const slot = $derived(inner / (bars?.length || 1));

  // Every place that has a value: its time or day, and what each name had there.
  const times = $derived([...new Set(lines?.points.flat().map(p => p[0]))].sort((a, b) => a - b));
  const stops = $derived.by(() => {
    if (bars) return bars.map((b, i) => ({ x: LEFT + slot * (i + 0.5), title: longDate(b.date), values: b.values as (number | undefined)[] }));
    const { points, step } = lines ?? { points: [], step: 0 };
    const own = points.map(list => list.map(p => p[0]));
    return times.map(t => ({ x: x(t), title: dateTime(t), values: points.map((list, i) => list[nearest(own[i]!, t, step / 2)]?.[1]) }));
  });
  const none = $derived(bars ? bars.every(b => b.values.every(v => !v)) : !times.length);
  const at = $derived(Math.min(picked, stops.length - 1));
  const stop = $derived(stops[at]);

  const scale = $derived(ticks(Math.max(floor, ...stops.flatMap(s => (bars ? s.values.reduce<number>((a, v) => a + (v ?? 0), 0) : s.values.map(v => v ?? 0))))));
  const y = $derived((v: number) => BOTTOM - (v / scale.at(-1)!) * (BOTTOM - TOP));

  const labels = $derived.by(() => {
    if (bars) {
      const every = Math.ceil(bars.length / (width / 80));
      return stops.map((s, i) => ({ x: s.x, text: date(bars[i]!.date) })).filter((_, i) => (bars.length - 1 - i) % every === 0);
    }
    if (!lines) return [];
    const { step, list } = timeTicks(lines.from, lines.to, width / 80);
    return list.map(t => ({ x: x(t), text: step >= DAY || new Date(t).toTimeString().startsWith('00:00') ? date(t) : clock(t) }));
  });

  const path = (run: Point[]) => run.map((p, i) => `${i ? 'L' : 'M'}${x(p[0]).toFixed(1)},${y(p[1]).toFixed(1)}`).join('');

  function stack(values: (number | undefined)[], middle: number) {
    const bar = Math.min(24, Math.max(2, slot * 0.7)), last = values.findLastIndex(v => v), left = middle - bar / 2;
    let sum = 0;
    return values.map((v, i) => {
      const low = y(sum), high = y((sum += v ?? 0));
      if (!v) return '';
      const gap = i === last || low - high < 4 ? 0 : 2; // the surface shows between two parts
      const tall = Math.max(1.5, low - high - gap); // a little traffic is still some
      const r = i === last ? Math.min(4, bar / 2, tall) : 0;
      return `M${left},${low}v${r - tall}q0,${-r} ${r},${-r}h${bar - 2 * r}q${r},0 ${r},${r}V${low}z`;
    });
  }

  const said = (v: number | undefined) => (v === undefined ? 'no data' : format(v));

  function point(e: PointerEvent & { currentTarget: SVGElement }) {
    const px = e.clientX - e.currentTarget.getBoundingClientRect().left;
    picked = bars
      ? Math.min(bars.length - 1, Math.max(0, Math.floor((px - LEFT) / slot)))
      : nearest(times, lines!.from + ((px - LEFT) / inner) * (lines!.to - lines!.from), Infinity);
  }
  function key(e: KeyboardEvent) {
    const last = stops.length - 1;
    const to: Record<string, number> = { ArrowLeft: at < 0 ? last : Math.max(0, at - 1), ArrowRight: at < 0 ? last : Math.min(last, at + 1), Home: 0, End: last, Escape: -1 };
    if (to[e.key] === undefined) return;
    e.preventDefault();
    picked = to[e.key]!;
  }
</script>

<div class="chart">
  <div class="head">
    <h3>{title}</h3>
    {#if !none}<button class="link" aria-label="{table ? 'Chart' : 'Table'}: {title}" onclick={() => (table = !table)}>{table ? 'Chart' : 'Table'}</button>{/if}
  </div>
  {#if names.length > 1}
    <ul class="legend">
      {#each names as name, i}<li><span class="key s{i + 1}"></span>{name}</li>{/each}
    </ul>
  {/if}
  {#if failed && old && !none}<p class="muted">Could not load this time. Trying again.</p>{/if}
  <div class={['body', { old }]} bind:clientWidth={width}>
    {#if none}
      <p class="empty">{failed ? 'Could not load this. Trying again.' : lines || bars ? 'Nothing measured in this time' : 'Loading…'}</p>
    {:else if table}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (it scrolls) -->
      <div class="scroll" tabindex="0" role="region" aria-label={title}>
        <table>
          <caption>{lines ? `Averages over ${duration(lines.step)}` : 'Per day'}</caption>
          <thead><tr><th>{bars ? 'Day' : 'Time'}</th>{#each names as name}<th>{name}</th>{/each}</tr></thead>
          <tbody>
            {#each stops.toReversed() as s}
              <tr><th>{s.title}</th>{#each s.values as v}<td>{v === undefined ? '–' : format(v)}</td>{/each}</tr>
            {/each}
          </tbody>
        </table>
      </div>
    {:else if width}
      <svg {width} height={HEIGHT} tabindex="0" role="slider" aria-label={title} aria-valuemin={0} aria-valuemax={stops.length - 1}
        aria-valuenow={Math.max(0, at)} aria-valuetext={stop ? `${stop.title}: ${names.map((n, i) => `${n} ${said(stop.values[i])}`).join(', ')}` : 'Arrow keys read values'}
        onpointermove={point} onpointerdown={point} onpointerleave={e => { if (e.pointerType === 'mouse') picked = -1; }}
        onblur={() => (picked = -1)} onkeydown={key}>
        {#each scale as v}
          <line x1={LEFT} x2={width - RIGHT} y1={y(v)} y2={y(v)} class={['grid', { zero: !v }]} />
          <text x={LEFT - 8} y={y(v) + 4} text-anchor="end">{v ? format(v) : '0'}</text>
        {/each}
        {#each labels as l}<text x={Math.min(l.x, width - 28)} y={HEIGHT - 6} text-anchor="middle">{l.text}</text>{/each}
        {#if bars}
          {#if stop}<rect x={stop.x - slot / 2} y={TOP} width={slot} height={BOTTOM - TOP} class="glow" />{/if}
          {#each stops as s}{#each stack(s.values, s.x) as d, i}{#if d}<path {d} class="fill s{i + 1}" />{/if}{/each}{/each}
        {:else if lines}
          {#each lines.points as points, i}
            {#each runs(points, lines.step) as run}
              {#if run.length === 1}
                <circle cx={x(run[0]![0])} cy={y(run[0]![1])} r="1.5" class="fill s{i + 1}" />
              {:else}
                {#if names.length === 1}<path d="{path(run)}V{BOTTOM}H{x(run[0]![0]).toFixed(1)}z" class="wash s{i + 1}" />{/if}
                <path d={path(run)} class="line s{i + 1}" />
              {/if}
            {/each}
          {/each}
          {#if stop}
            <line x1={stop.x} x2={stop.x} y1={TOP} y2={BOTTOM} class="cross" />
            {#each stop.values as v, i}{#if v !== undefined}<circle cx={stop.x} cy={y(v)} r="4" class="dot s{i + 1}" />{/if}{/each}
          {/if}
        {/if}
      </svg>
      {#if stop}
        {const right = $derived(stop.x > width / 2)}
        <div class="tip" style:left={right ? 'auto' : `${stop.x + 14}px`} style:right={right ? `${width - stop.x + 14}px` : 'auto'}>
          <div class="muted">{stop.title}</div>
          {#each names as name, i}
            <div class="row"><span class="key s{i + 1}"></span><b>{said(stop.values[i])}</b><span class="muted">{name}</span></div>
          {/each}
        </div>
      {/if}
    {/if}
  </div>
</div>

<style>
  .chart { min-height: 250px; }
  .head { display: flex; justify-content: space-between; align-items: center; margin: -8px 0 0; min-height: 44px; }
  .legend { display: flex; flex-wrap: wrap; gap: 4px 16px; font-size: 13px; margin-bottom: 4px; }
  .legend li { display: flex; align-items: center; gap: 6px; }
  .key { forced-color-adjust: none; width: 10px; height: 10px; border-radius: 3px; flex: none; background: var(--c); }
  .s1 { --c: var(--s1); } .s2 { --c: var(--s2); } .s3 { --c: var(--s3); } .s4 { --c: var(--s4); }
  .s5 { --c: var(--s5); } .s6 { --c: var(--s6); } .s7 { --c: var(--s7); } .s8 { --c: var(--s8); }
  .body { position: relative; }
  .old { opacity: 0.4; }
  svg { display: block; touch-action: pan-y; }
  text { fill: var(--muted); font-size: 11px; font-variant-numeric: tabular-nums; }
  .grid { stroke: var(--grid); }
  .zero { stroke: var(--line); }
  .cross { stroke: var(--muted); }
  .line { fill: none; stroke: var(--c); stroke-width: 2; stroke-linejoin: round; stroke-linecap: round; }
  .wash { fill: var(--c); opacity: 0.1; }
  .fill { fill: var(--c); }
  .dot { fill: var(--c); stroke: var(--surface); stroke-width: 2; }
  .glow { fill: var(--sunk); }
  .tip {
    position: absolute; top: 6px; z-index: 1; pointer-events: none; white-space: nowrap; padding: 8px 10px; font-size: 13px;
    background: var(--surface); border: 1px solid var(--line); border-radius: 8px; box-shadow: 0 4px 16px #0003;
  }
  .row { display: flex; align-items: center; gap: 6px; font-variant-numeric: tabular-nums; }
  .scroll { max-height: 220px; overflow: auto; }
  table { width: 100%; border-collapse: collapse; font-variant-numeric: tabular-nums; }
  caption { text-align: left; color: var(--muted); font-size: 13px; }
  th, td { text-align: right; padding: 8px 12px 8px 0; border-top: 1px solid var(--grid); font-weight: 400; }
  th:first-child { text-align: left; }
  thead th { position: sticky; top: 0; border-top: 0; background: var(--surface); color: var(--muted); font-size: 13px; }
</style>
