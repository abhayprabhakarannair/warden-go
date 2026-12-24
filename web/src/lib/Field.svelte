<script lang="ts">
  import type { Snippet } from 'svelte';

  let { label, hint, children }: { label: string; hint?: string; children: Snippet } = $props();
</script>

<label>
  <span>{label}</span>
  {@render children()}
  {#if hint}<small>{hint}</small>{/if}
</label>

<style>
  label { display: grid; gap: 4px; }
  span { font-weight: 600; font-size: 14px; }
  small { color: var(--muted); font-size: 13px; }
</style>
