<script lang="ts" generics="T extends string | number">
  interface Props { label: string; options: (readonly [T, string])[]; value: T }
  let { label, options, value = $bindable() }: Props = $props();
</script>

<div class="segments" role="group" aria-label={label}>
  {#each options as [v, text] (v)}
    <button aria-pressed={v === value} onclick={() => (value = v)}>{text}</button>
  {/each}
</div>

<style>
  .segments { display: flex; flex-wrap: wrap; background: var(--sunk); border-radius: 12px; padding: 2px; }
  button { border: 0; background: none; min-height: 40px; padding: 0 14px; color: var(--muted); }
  [aria-pressed='true'] { background: var(--surface); color: var(--ink); font-weight: 600; box-shadow: 0 1px 2px #0002; }
  @media (max-width: 640px) {
    .segments { flex: 1 0 100%; }
    button { flex: 1; padding: 0 4px; }
  }
</style>
