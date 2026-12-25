<script lang="ts">
  import { untrack } from 'svelte';
  import { home } from './home.svelte';
  import Icon from './Icon.svelte';
  import { data, devices, linkTone, reason, type Placed } from './logic';
  import RouteDialog from './RouteDialog.svelte';
  import type { Agent } from './types';
  import When from './When.svelte';

  let { agent, title }: { agent: Agent; title: string } = $props();
  const links = $derived(data(agent, 'links'));
  const fresh = $derived(home.fresh(agent));
  const may = $derived(home.admin && fresh && !!links?.can_route);
  const all = $derived(devices(agent, home.jobs));
  let find = $state('');
  const shown = $derived(all.filter(d => `${d.name ?? ''} ${d.ip}`.toLowerCase().includes(find.trim().toLowerCase())));
  const groups = $derived([...(links?.links ?? []).map(l => ({ link: l, list: shown.filter(d => d.via === l.name) })), { link: undefined, list: shown.filter(d => !links?.links.some(l => l.name === d.via)) }]);

  // By address, so that what the dialog says stays true while it is open.
  let picked = $state('');
  let last = ''; // moved, it is another button in another list: whoever uses the keyboard goes along
  const device = $derived(all.find(d => d.ip === picked));

  // Once, when the button appears: on every update it would drag the page back to it.
  function refocus(ip: string, el: HTMLElement) {
    if (ip !== last || document.activeElement !== document.body) return;
    last = '';
    el.focus({ preventScroll: true });
  }

  function where(d: Placed) {
    if (d.away) return 'away';
    if (d.medium !== 'wifi') return d.medium;
    return [`Wi-Fi ${d.band ?? ''}`.trim(), d.signal && (d.signal >= -60 ? 'strong' : d.signal >= -72 ? 'fair' : 'weak')].filter(Boolean).join(', ');
  }
</script>

{#snippet inside(d: Placed)}
  <span class="what"><b>{d.name || 'Unnamed'}</b><span class="muted">{[d.ip, where(d)].filter(Boolean).join(' · ')}</span></span>
  <span class="side muted">{reason(d, home.now)}</span>
{/snippet}

<div class={['list', { stale: !fresh }]}>
  <div class="bar">
    <h1>{title} <span class="muted">{all.filter(d => !d.away).length}</span></h1>
    {#if all.length > 12}<input type="search" placeholder="Find" aria-label="Find a device" bind:value={find} />{/if}
  </div>
  {#if !fresh}<p class="muted">As last seen <When t={agent.online ? home.seen : agent.seen} /></p>{/if}
  {#if agent.modules.devices?.error}<div class="trouble"><p><Icon name="warn" />{agent.modules.devices.error}</p></div>{/if}
  <div class="groups">
    {#each groups.filter(g => g.list.length) as { link, list } (link?.name)}
      <section>
        {#if link}<h2><Icon name={linkTone(link)} />On {link.name}</h2>{:else if links}<h2>Without internet</h2>{/if}
        <div class="items">
          {#each list as d (d.ip)}
            {#if may && d.reserved}
              <button class="device" aria-disabled={home.waits(agent.name, 'route', d.ip)} onclick={() => { if (!home.waits(agent.name, 'route', d.ip)) picked = last = d.ip; }}
                {@attach el => untrack(() => refocus(d.ip, el))}>{@render inside(d)}<Icon name="open" /></button>
            {:else}
              <div class="device">{@render inside(d)}</div>
            {/if}
          {/each}
        </div>
      </section>
    {/each}
  </div>
  {#if !shown.length}<p class="empty">{all.length ? 'No such device' : 'No devices yet'}</p>{/if}
  {#if may && all.some(d => !d.reserved)}<p class="muted">Tap a device to move it. One without a reserved address stays where it is.</p>{/if}
</div>
{#if device && links}<RouteDialog agent={agent.name} {device} links={links.links} onclose={() => (picked = '')} />{/if}

<style>
  .list { display: grid; gap: 16px; }
  .bar input { max-width: 220px; }
  .groups { display: grid; gap: 20px 32px; grid-template-columns: repeat(auto-fit, minmax(min(420px, 100%), 1fr)); align-items: start; }
  .device { display: flex; align-items: center; gap: 10px; width: 100%; min-height: 52px; padding: 8px 14px; border: 0; border-radius: 0; background: none; text-align: left; }
  .device + .device { border-top: 1px solid var(--grid); }
  @media (hover: hover) { button.device:hover { background: var(--sunk); } }
  .what { flex-direction: column; }
  .side { max-width: 45%; }
</style>
