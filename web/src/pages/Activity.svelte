<script lang="ts">
  import AlertRow from '../lib/AlertRow.svelte';
  import Days from '../lib/Days.svelte';
  import { home } from '../lib/home.svelte';
  import Segments from '../lib/Segments.svelte';

  let only = $state<'all' | 'asked' | 'problems'>('all');
  // Only as far back as every list shown goes: what is older would look as if nothing had been asked then.
  const since = $derived(Math.max(only !== 'asked' && home.moreEvents ? home.events.at(-1)!.at : 0, home.moreCommands ? home.commands.at(-1)!.at : 0));
  const items = $derived([...(only === 'asked' ? [] : home.events), ...home.commands].filter(i => i.at >= since).sort((a, b) => b.at - a.at));
  let loading = $state(false);
  async function older() {
    loading = true;
    await home.older();
    loading = false;
  }
</script>

<div class="bar">
  <h1>Activity</h1>
  <Segments label="Shown" options={[['all', 'All'], ['asked', 'Commands'], ['problems', 'Problems']]} bind:value={only} />
</div>
{#if only === 'problems'}
  {#if home.alerts.length}
    <ul class="rows card">{#each home.alerts as alert (alert.id)}<AlertRow {alert} />{/each}</ul>
  {:else}
    <p class="empty">No problems so far</p>
  {/if}
{:else}
  <Days {items} heading="h2" />
  {#if !items.length}<p class="empty">{only === 'asked' ? 'Nobody has asked for anything yet' : 'Nothing has happened yet'}</p>{/if}
  {#if home.moreEvents || home.moreCommands}<button disabled={loading} onclick={older}>{loading ? 'Loading…' : 'Show older'}</button>{/if}
{/if}
