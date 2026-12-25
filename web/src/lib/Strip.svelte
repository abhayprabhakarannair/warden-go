<!-- The last day in half hours. Trouble is taller as well as coloured. -->
<script lang="ts">
  import { healthText, type Health } from './logic';

  let { parts }: { parts: Health[] } = $props();
  const text = $derived(`Last 24 hours: ${healthText(parts, 24)}`);
</script>

<div class="strip" role="img" aria-label={text} title={text}>
  {#each parts as part}<i class={part}></i>{/each}
</div>

<style>
  .strip { forced-color-adjust: none; flex-basis: 100%; display: flex; align-items: flex-end; gap: 1px; height: 16px; }
  i { flex: 1; height: 5px; border-radius: 1px; background: var(--sunk); }
  .ok { background: color-mix(in srgb, var(--good) 65%, var(--surface)); }
  .bad { height: 11px; background: var(--warn); }
  .down { height: 16px; background: var(--bad); }
</style>
