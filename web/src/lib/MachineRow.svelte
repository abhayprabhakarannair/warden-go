<script lang="ts">
  import { MIN, bytes, degrees, duration, memory, percent, plain } from './format';
  import { home } from './home.svelte';
  import Icon from './Icon.svelte';
  import { data, offers, pick, sleeps, type Box, type Power, type Tone } from './logic';
  import Meter from './Meter.svelte';
  import PowerDialog, { type PowerCommand } from './PowerDialog.svelte';
  import When from './When.svelte';

  const words: Record<Power, [Tone, string]> = {
    on: ['good', 'on'], asleep: ['off', 'asleep'], off: ['off', 'off'], restarting: ['info', 'restarting'], waking: ['info', 'waking'],
    stopped: ['off', 'not reporting'], new: ['off', 'never connected'], lost: ['bad', 'not answering'], unknown: ['off', 'unknown'],
  };
  const battery: Record<string, string> = { mains: 'on mains', battery: 'on battery', low: 'battery nearly empty' };

  let { box }: { box: Box } = $props();
  const agent = $derived(box.agent);
  const word = $derived(words[box.power][1]), tone = $derived(box.power === 'lost' && sleeps(agent) ? 'off' : words[box.power][0]);
  const system = $derived(data(agent, 'system')), adblock = $derived(data(agent, 'adblock')), ups = $derived(data(agent, 'ups'));
  const hot = $derived(data(agent, 'sensors')?.temps.toSorted((a, b) => b.c - a.c)[0]);
  const troubles = $derived(box.power === 'on' ? Object.entries(agent?.modules ?? {}).filter(([, m]) => m.error) : []);

  const may = $derived(home.admin && home.live);
  const can = (name: PowerCommand) => may && box.power === 'on' && offers(agent, name);
  const sleep = $derived(can('suspend')), wakable = $derived(may && !!box.waker && !['on', 'new'].includes(box.power));
  const busy = $derived(sleep ? home.waits(box.name, 'suspend') : box.power === 'waking' || home.waits(box.waker, 'wake', box.name));
  let asking = $state<PowerCommand>();
  const ask = (name: PowerCommand) => { if (!home.waits(box.name, name)) asking = name; };
  // An impatient tap on Waking… must not hit the Sleep it has just turned into.
  let turned = 0;
  $effect(() => (sleep ? undefined : () => { turned = Date.now(); }));
  function press() {
    if (busy || Date.now() - turned < 1000) return;
    if (!sleep) home.command(box.waker!, 'wake', { machine: box.name });
    else if (box.waker) home.command(box.name, 'suspend');
    else asking = 'suspend';
  }
</script>

<div class="item machine">
  <details>
    <summary>
      <Icon name={tone} />
      <span class="what"><b>{box.name}</b><span class="muted">{word}{#if box.power !== 'on' && box.since > 0}{' '}<When t={box.since} lasting />{/if}</span></span>
      <Icon name="open" />
    </summary>
    {#if !agent}
      <p class="muted">It has no agent, so all that can be done is wake it.</p>
    {:else if box.power !== 'on'}
      <p class="muted">{#if agent.seen}Last seen <When t={agent.seen} />.{:else}Put its token on it and start the agent.{/if}</p>
    {:else}
      <dl class="facts">
        {#if system?.boot_time}<div><dt>Running for</dt><dd>{duration(home.now - system.boot_time * 1000)}</dd></div>{/if}
        {#if system?.load}<div><dt>Load</dt><dd>{plain(system.load[0])}</dd></div>{/if}
        {#if system?.mem_pct !== undefined}
          <div><dt>Memory</dt><dd><Meter pct={system.mem_pct} label="Memory used" tone={system.mem_pct >= 90 ? 'warn' : undefined} />{percent(system.mem_pct)} of {memory(system.mem_bytes)}</dd></div>
        {/if}
        {#each system?.disks as d}
          <div><dt>Disk {d.mount}</dt><dd><Meter pct={d.used_pct} label="{d.mount} used" tone={d.used_pct >= 90 ? 'warn' : undefined} />{percent(d.used_pct)} of {bytes(d.bytes)}</dd></div>
        {/each}
        {#if hot}<div><dt>Hottest</dt><dd>{degrees(hot.c)}, {hot.label || hot.chip}</dd></div>{/if}
        {#if ups}
          <div><dt>UPS</dt><dd>{[
            pick(battery, ups.status) ?? 'unknown', ups.charge_pct !== undefined && percent(ups.charge_pct),
            ups.runtime_min !== undefined && `lasts ${duration(ups.runtime_min * MIN)}`, ups.watts !== undefined && `${plain(ups.watts)} W`,
          ].filter(Boolean).join(', ')}</dd></div>
        {/if}
        {#if adblock}<div><dt>Ad blocking</dt><dd>{adblock.domains ? `${adblock.domains.toLocaleString()} domains` : `no list (${adblock.status})`}</dd></div>{/if}
        {#if agent.version}<div><dt>Agent</dt><dd>{agent.version}</dd></div>{/if}
      </dl>
    {/if}
    {#if can('reboot') || can('shutdown')}
      <div class="buttons">
        {#if can('reboot')}<button aria-disabled={home.waits(box.name, 'reboot')} onclick={() => ask('reboot')}>{home.waits(box.name, 'reboot') ? 'Restarting…' : 'Restart'}</button>{/if}
        {#if can('shutdown')}<button aria-disabled={home.waits(box.name, 'shutdown')} onclick={() => ask('shutdown')}>{home.waits(box.name, 'shutdown') ? 'Shutting down…' : 'Shut down'}</button>{/if}
      </div>
    {/if}
  </details>
  <!-- One button, so that whoever pressed it doesn't lose their place when it turns into the other. -->
  {#if sleep || wakable}
    <button class={{ primary: !sleep }} aria-label="{sleep ? 'Sleep' : 'Wake'} {box.name}" aria-disabled={busy} onclick={press}>
      {sleep ? (busy ? 'Sleeping…' : 'Sleep') : busy ? 'Waking…' : 'Wake'}
    </button>
  {/if}
  {#if troubles.length}
    <div class="trouble">{#each troubles as [name, m] (name)}<p><Icon name="warn" />{name}: {m.error}</p>{/each}</div>
  {/if}
</div>
{#if asking}<PowerDialog agent={box.name} name={asking} onclose={() => (asking = undefined)} />{/if}

<style>
  .machine { display: flex; flex-wrap: wrap; align-items: flex-start; }
  details { flex: 1 1 10em; min-width: 0; } /* not from 0, or .trouble fits beside it */
  .machine > button { margin: 6px 14px 6px 0; }
  .buttons { padding: 0 14px 14px 42px; }
  details > p { padding: 0 14px 14px 42px; }
  dd :global(.meter) { margin-bottom: 4px; }
  .trouble { flex-basis: 100%; padding: 0 14px 10px; }
</style>
