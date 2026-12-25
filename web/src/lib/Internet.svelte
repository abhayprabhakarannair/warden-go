<!-- A router's links, the devices moved to one of them, and shortcuts to move more. -->
<script lang="ts">
  import { DAY, MIN, duration } from './format';
  import { home } from './home.svelte';
  import LinkRow from './LinkRow.svelte';
  import { data, devices, health, reason } from './logic';
  import { poll, seriesPath } from './poll.svelte';
  import type { Agent, Series } from './types';
  import When from './When.svelte';

  let { agent, title }: { agent: Agent; title: string } = $props();
  const links = $derived(data(agent, 'links')!);
  const fresh = $derived(home.fresh(agent));

  const STRIPS = 5; // wardend takes 16 metrics at once
  const metrics = $derived(links.links.slice(0, STRIPS).flatMap(l => [`up:${l.name}`, `loss:${l.name}`, `latency:${l.name}`]));
  const day = poll<Series>(() => seriesPath(agent.name, metrics, 24, 288));

  const list = $derived(devices(agent, home.jobs));
  const may = $derived(home.admin && fresh && !!links.can_route);
  const again = $derived(may ? home.recent.flatMap(m => {
    const d = m.agent === agent.name && links.links.some(l => l.name === m.link) && list.find(d => d.ip === m.ip && d.reserved && d.chosen === 'auto');
    return d ? [{ ...m, d }] : [];
  }) : []);
</script>

<section class={{ stale: !fresh }}>
  <h2>{title}{#if !fresh}<span class="muted">as last seen <When t={agent.online ? home.seen : agent.seen} /></span>{/if}</h2>
  <div class="items">
    {#each links.links as link, i (link.name)}
      <LinkRow {agent} {link} active={links.active === link.name} parts={i < STRIPS ? health(day.data?.series, link.name, day.data?.from ?? home.now - DAY, day.data?.to ?? home.now, 48) : undefined} />
    {/each}
  </div>
  {#if data(agent, 'devices')}
    <div class="moves">
      {#each list.filter(d => d.chosen !== 'auto') as d (d.ip)}
        {const waits = $derived(home.waits(agent.name, 'route', d.ip))}
        <p>
          <span><b>{d.name || d.ip}</b> on {d.via || 'no link'}{#if d.trouble || d.until}{d.trouble ? ', ' : ' '}{reason(d, home.now)}{/if}</span>
          {#if may}<button class="link" aria-disabled={waits} aria-label="{d.name || d.ip} back to automatic" onclick={() => home.move(agent.name, d, 'auto')}>{waits ? 'Ending…' : 'End'}</button>{/if}
        </p>
      {/each}
      {#if may}
        <div class="buttons">
          {#each again as m (m.ip)}
            <button aria-disabled={home.waits(agent.name, 'route', m.ip)} onclick={() => home.move(agent.name, m.d, m.link, m.minutes)}>
              {m.d.name || m.ip} → {m.link}{m.minutes ? ` · ${duration(m.minutes * MIN)}` : ''}
            </button>
          {/each}
          <a class="button" href="#devices">{again.length ? 'Other device' : 'Move a device'}</a>
        </div>
      {/if}
    </div>
  {/if}
</section>

<style>
  .moves { margin-top: 10px; display: grid; gap: 8px; }
  p { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
</style>
