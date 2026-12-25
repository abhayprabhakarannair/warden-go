<script lang="ts">
  let { pct, label, tone }: { pct: number; label: string; tone?: 'warn' | 'bad' } = $props();
  const shown = $derived(Math.min(100, Math.max(0, pct)));
</script>

<div class="meter" role="meter" aria-valuenow={Math.round(shown)} aria-valuemin={0} aria-valuemax={100} aria-valuetext="{Math.round(pct)} %" aria-label={label}>
  <i class={tone} style:width="{shown}%"></i>
</div>

<style>
  .meter { forced-color-adjust: none; height: 6px; border-radius: 3px; background: var(--sunk); overflow: hidden; }
  i { display: block; height: 100%; border-radius: 3px; background: var(--s1); }
  .warn { background: var(--warn); }
  .bad { background: var(--bad); }
</style>
