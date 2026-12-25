<!-- What happened and what was asked, under a heading for each day. -->
<script lang="ts">
  import { clock, day } from './format';
  import { home } from './home.svelte';
  import Icon from './Icon.svelte';
  import { commandText, describe } from './logic';
  import type { Command, LogEvent } from './types';

  let { items, heading = 'h3' }: { items: (LogEvent | Command)[]; heading?: 'h2' | 'h3' } = $props(); // newest first
  const days = $derived(Object.entries(Object.groupBy(items, i => day(i.at, home.now))));
  const tones = { ok: 'good', failed: 'bad', lost: 'warn', sent: 'info' } as const;
</script>

{#each days as [name, rows] (name)}
  <section>
    <svelte:element this={heading} class="day">{name}</svelte:element>
    <ul class="rows">
      {#each rows as item (item.id)}
        <li>
          {#if 'kind' in item}
            {const [tone, text] = $derived(describe(item))}
            <Icon name={tone} />
            <span><b>{item.agent}</b> · {text}</span>
          {:else}
            <Icon name={tones[item.status]} />
            <span>
              <b>{item.by}</b> asked: {commandText(item.name, item.args, home.agent(item.agent))}
              {#if item.status !== 'ok'}<span class="muted">{item.status === 'sent' ? 'waiting for an answer' : item.status === 'lost' ? 'no answer; it may have happened' : item.output}</span>{/if}
            </span>
          {/if}
          <time title={new Date(item.at).toLocaleString()} datetime={new Date(item.at).toISOString()}>{clock(item.at)}</time>
        </li>
      {/each}
    </ul>
  </section>
{/each}

<style>
  .day { margin: 4px 0; color: var(--muted); font-size: 13px; }
</style>
