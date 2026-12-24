<script lang="ts">
  import Chart from './Chart.svelte';
  import { bytes } from './format';
  import { home } from './home.svelte';
  import { perDay } from './logic';
  import { poll } from './poll.svelte';
  import type { UsageRow } from './types';

  let { agent, names }: { agent: string; names: string[] } = $props();
  const got = poll<UsageRow[]>(() => `api/usage?agent=${agent}&days=30`);
  const today = $derived(new Date(home.now).toDateString());
  const bars = $derived(got.data && perDay(got.data, names, 30, new Date(today)));
</script>

<div class="card"><Chart title="Data per day, last 30 days" {names} format={bytes} {bars} failed={got.failed} /></div>

<style>
  .card { grid-column: 1 / -1; }
</style>
