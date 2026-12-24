<script lang="ts">
  import { bits, degrees, ms, percent, plain } from '../lib/format';
  import { home } from '../lib/home.svelte';
  import { data } from '../lib/logic';
  import Segments from '../lib/Segments.svelte';
  import SeriesChart from '../lib/SeriesChart.svelte';
  import UsageChart from '../lib/UsageChart.svelte';

  let hours = $state(24);
  // Routers first: the internet is what people come to look at.
  const agents = $derived(home.agents.filter(a => a.reason !== 'never').sort((a, b) => Number(!!data(b, 'links')) - Number(!!data(a, 'links'))));
</script>

<div class="bar">
  <h1>Charts</h1>
  <Segments label="Time shown" options={[[3, '3 hours'], [24, 'Day'], [168, 'Week'], [720, 'Month']]} bind:value={hours} />
</div>
{#each agents as agent (agent.name)}
  <!-- There are eight colours, so that is where it ends. -->
  {const names = $derived(data(agent, 'links')?.links.map(l => l.name).slice(0, 8) ?? [])}
  {const chips = $derived([...new Set(data(agent, 'sensors')?.temps.map(t => t.chip))].slice(0, 8))}
  {const of = $derived({ agent: agent.name, hours })}
  {const by = $derived((kind: string) => ({ ...of, names, metrics: names.map(n => `${kind}:${n}`) }))}
  <section>
    <h2>{agent.name}</h2>
    <div class="charts">
      {#if names.length}
        <SeriesChart {...by('rx')} title="Download" format={bits} floor={1e6} />
        <SeriesChart {...by('tx')} title="Upload" format={bits} floor={1e6} />
        <SeriesChart {...by('latency')} title="Latency" format={ms} floor={50} />
        <SeriesChart {...by('loss')} title="Packet loss" format={percent} floor={5} />
        <UsageChart agent={agent.name} {names} />
      {/if}
      {#if data(agent, 'system')}
        <SeriesChart {...of} metrics={['load']} title="Load" format={plain} floor={1} />
        <SeriesChart {...of} metrics={['mem']} title="Memory" format={percent} floor={100} />
      {/if}
      {#if chips.length}<SeriesChart {...of} names={chips} metrics={chips.map(c => `temp:${c}`)} title="Temperature" format={degrees} floor={60} />{/if}
    </div>
  </section>
{:else}
  <p class="empty">Nothing measured yet</p>
{/each}

<style>
  .charts { display: grid; gap: 16px; grid-template-columns: repeat(2, minmax(0, 1fr)); }
  @media (max-width: 800px) { .charts { grid-template-columns: minmax(0, 1fr); } }
</style>
