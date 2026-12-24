<!-- One chart of an agent's measurements. -->
<script lang="ts">
  import Chart from './Chart.svelte';
  import { poll, seriesPath } from './poll.svelte';
  import type { Series } from './types';

  interface Props { agent: string; hours: number; title: string; format: (n: number) => string; metrics: string[]; names?: string[]; floor?: number }
  let { agent, hours, title, format, metrics, names = [title], floor }: Props = $props();

  const got = poll<Series>(() => seriesPath(agent, metrics, hours));
  const lines = $derived(got.data && { ...got.data, points: metrics.map(m => got.data!.series[m] ?? []) });
</script>

<div class="card"><Chart {title} {names} {format} {floor} {lines} old={got.old} failed={got.failed} /></div>
