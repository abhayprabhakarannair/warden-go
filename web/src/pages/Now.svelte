<script lang="ts">
  import AlertRow from '../lib/AlertRow.svelte';
  import Days from '../lib/Days.svelte';
  import { home } from '../lib/home.svelte';
  import Icon from '../lib/Icon.svelte';
  import Internet from '../lib/Internet.svelte';
  import { data, headline, machines } from '../lib/logic';
  import MachineRow from '../lib/MachineRow.svelte';

  const quiet = ['device_joined', 'device_left'];
  const top = $derived(home.checking ? { tone: 'off', text: 'Checking…' } as const : headline(home.live, home.agents, home.alerts));
  const routers = $derived(home.agents.filter(a => data(a, 'links')));
  const boxes = $derived(machines(home.agents));
  const lately = $derived(home.events.filter(e => !quiet.includes(e.kind)).slice(0, 5));
</script>

<section class={['banner', top.tone]}>
  <div class="top" role="status"><Icon name={top.tone} /><h1>{top.text}</h1></div>
  {#if home.live && !home.agents.length}<p>{#if home.admin}Add one under <a href="#more">More</a>.{:else}An admin can add one.{/if}</p>{/if}
  {#if home.open.length}<ul class="rows">{#each home.open as alert (alert.id)}<AlertRow {alert} />{/each}</ul>{/if}
</section>
<div class="columns">
  <div>
    {#each routers as agent (agent.name)}<Internet {agent} title={routers.length > 1 ? `Internet, ${agent.name}` : 'Internet'} />{/each}
  </div>
  <div>
    {#if boxes.length}
      <section class={{ stale: !home.live }}>
        <h2>Machines</h2>
        <div class="items">{#each boxes as box (box.name)}<MachineRow {box} />{/each}</div>
      </section>
    {/if}
    <section>
      <h2>Lately</h2>
      <Days items={lately} />
      {#if !lately.length}<p class="empty">{home.events.length ? 'Only devices coming and going' : 'Nothing has happened yet'}</p>{/if}
    </section>
  </div>
</div>

<style>
  .banner { --c: var(--muted); border-radius: 14px; padding: 18px; background: color-mix(in srgb, var(--c) 12%, var(--surface)); }
  .good { --c: var(--good); }
  .warn { --c: var(--warn); }
  .bad { --c: var(--bad); }
  .top { --size: 28px; display: flex; align-items: flex-start; gap: 12px; }
  .rows { margin-top: 10px; }
  .rows :global(li) { border-color: color-mix(in srgb, var(--c) 30%, transparent); }
  .columns { display: grid; gap: 24px 32px; grid-template-columns: repeat(auto-fit, minmax(min(420px, 100%), 1fr)); align-items: start; }
  .columns > div { display: grid; gap: 24px; min-width: 0; }
  .columns > div:empty { display: none; }
</style>
