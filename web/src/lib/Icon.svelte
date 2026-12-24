<script module lang="ts">
  const paths = {
    good: 'M3 8.5 6.5 12 13 4.5',
    bad: 'M4 4l8 8M12 4l-8 8',
    warn: 'M8 3v6.5M8 12.5v.01',
    off: 'M4 8h8',
    info: 'M8 7v5.5M8 3.5v.01',
    now: 'M8 1.5 2.5 4v4c0 3.5 2.5 5.5 5.5 6.5 3-1 5.5-3 5.5-6.5V4z',
    devices: 'M2 3.5h9v6H2zM5 12.5h3M13 6h1.5v7H10.5V9.5',
    charts: 'M2 13.5h12M3 10l3-4 3 2.5 4-5.5',
    activity: 'M6 4h8M6 8h8M6 12h8M2.5 4v.01M2.5 8v.01M2.5 12v.01',
    more: 'M2 4h12M2 8h12M2 12h12',
    open: 'M6 3.5 10.5 8 6 12.5',
  };
  export type IconName = keyof typeof paths;
</script>

<script lang="ts">
  let { name }: { name: IconName } = $props();
  const tone = $derived(['good', 'bad', 'warn', 'off', 'info'].includes(name) && ['tone', name]);
</script>

<svg viewBox="0 0 16 16" class={['icon', name === 'open' && 'open', tone]} aria-hidden="true"><path d={paths[name]} /></svg>

<style>
  svg {
    width: var(--size, 18px); height: var(--size, 18px); padding: 1px; flex: none;
    fill: none; stroke: currentColor; stroke-width: 1.5; stroke-linecap: round; stroke-linejoin: round;
  }
  .tone { padding: calc(var(--size, 18px) / 7); border-radius: 50%; stroke-width: 2.2; background: var(--sunk); color: var(--muted); }
  .good { background: var(--good); color: #0b1a0d; }
  .bad { background: var(--bad); color: #fff; }
  .warn { background: var(--warn); color: #241a00; }
  .open { color: var(--muted); }
  :global(details[open] > summary) .open { rotate: 90deg; }
</style>
