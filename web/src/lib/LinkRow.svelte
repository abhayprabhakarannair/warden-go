<script lang="ts">
  import { bits, bytes, date, ms, percent } from './format';
  import { home } from './home.svelte';
  import Icon from './Icon.svelte';
  import { allowance, healthText, linkTone, linkWord, overText, type Health } from './logic';
  import Meter from './Meter.svelte';
  import Strip from './Strip.svelte';
  import type { Agent, Link } from './types';

  let { agent, link, active, parts }: { agent: Agent; link: Link; active: boolean; parts?: Health[] } = $props();
  const live = $derived(home.fresh(agent));
  const used = $derived(agent.usage?.[link.name] ?? 0);
  const plan = $derived(allowance(link, used, new Date(home.now)));
  const over = $derived(overText(plan, date(plan.end)));
</script>

<details class="item">
  <summary>
    <Icon name={linkTone(link)} />
    <span class="what">
      <b>{link.name}</b>
      {#if active}<span class="tag">in use</span>{/if}
      <span class="muted">{linkWord(link)}{#if link.degraded && link.loss_pct}, {percent(link.loss_pct)} loss{/if}</span>
    </span>
    <span class="side">{live && link.status === 'online' ? `↓ ${bits(link.rx_bps)}` : '–'}</span>
    <Icon name="open" />
    {#if parts}<Strip {parts} />{/if}
    {#if plan.pct !== undefined}
      <span class="plan">
        <Meter pct={plan.pct} label="{link.name} data used" tone={plan.pct >= 95 ? 'bad' : over || plan.pct >= 80 ? 'warn' : undefined} />
        <span class={over ? 'amber' : 'muted'}>{bytes(used)} of {bytes(link.cap_bytes)}{over && `. ${over}`}</span>
      </span>
    {/if}
  </summary>
  <dl class="facts">
    {#if parts}<div><dt>Last 24 hours</dt><dd>{healthText(parts, 24)}</dd></div>{/if}
    <div><dt>Upload</dt><dd>{live ? bits(link.tx_bps) : '–'}</dd></div>
    <div><dt>Latency</dt><dd>{live ? ms(link.latency_ms) : '–'}</dd></div>
    <div><dt>Packet loss</dt><dd>{live ? percent(link.loss_pct) : '–'}</dd></div>
    <div><dt>Since {date(plan.start)}</dt><dd>{bytes(used)}</dd></div>
    {#if plan.pct !== undefined}<div><dt>Starts over</dt><dd>{date(plan.end)}</dd></div>{/if}
  </dl>
</details>

<style>
  .plan { flex-basis: 100%; display: grid; gap: 4px; }
  .tag { padding: 1px 8px; border-radius: 99px; background: var(--accent); color: var(--on-accent); font-size: 12px; font-weight: 600; }
  .amber { color: var(--amber); font-size: 13px; }
</style>
