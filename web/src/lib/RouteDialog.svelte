<!-- Which link a device uses, and for how long. -->
<script lang="ts">
  import Dialog from './Dialog.svelte';
  import { at } from './format';
  import { home } from './home.svelte';
  import Icon from './Icon.svelte';
  import { linkTone, linkWord, reason, type Placed } from './logic';
  import type { Link } from './types';

  let { agent, device: d, links, onclose }: { agent: string; device: Placed; links: Link[]; onclose: () => void } = $props();
  const spans: Record<string, number> = $derived({
    ...(d.until && { [`Until ${at(d.until, home.now)}`]: home.left(d) }),
    '1 hour': 60, '2 hours': 120, '4 hours': 240, 'Until changed': 0,
  });
  let picked = $state('');
  const span = $derived(picked in spans ? picked : d.until ? Object.keys(spans)[0]! : '2 hours');

  // Not a submit button: Enter on a duration would press the first of them.
  function choose(e: MouseEvent & { currentTarget: HTMLElement }, link: string) {
    home.move(agent, d, link, spans[span]);
    e.currentTarget.closest('dialog')?.close();
  }
</script>

<Dialog title={d.name || d.ip} {onclose}>
  <p>Uses {d.via || 'no link'} now{reason(d, home.now) && `, ${reason(d, home.now)}`}.</p>
  <fieldset class="pills">
    <legend>For how long</legend>
    {#each Object.keys(spans) as text (text)}
      <!-- svelte-ignore a11y_autofocus (it is in a dialog) -->
      <label><input type="radio" name="for" value={text} autofocus={text === span} checked={text === span} onchange={() => (picked = text)} /><span>{text}</span></label>
    {/each}
  </fieldset>
  <div class="choices">
    {#each links as l (l.name)}
      <button type="button" onclick={e => choose(e, l.name)}><Icon name={linkTone(l)} /><b>{l.name}</b><span class="muted">{linkWord(l) || (d.via === l.name ? 'in use' : '')}</span></button>
    {/each}
    <!-- Always there: the others would move under someone's thumb. -->
    <button type="button" disabled={d.chosen === 'auto'} onclick={e => choose(e, 'auto')}><b>Back to automatic</b></button>
  </div>
  <p class="muted">If the link goes down or bad, the device uses another until it is back.</p>
</Dialog>

<style>
  .pills { display: flex; flex-wrap: wrap; gap: 8px; }
  legend { padding: 0; margin-bottom: 6px; font-weight: 600; font-size: 14px; }
  label { position: relative; }
  input { position: absolute; inset: 0; opacity: 0; min-height: 0; cursor: pointer; }
  label span { display: block; padding: 11px 14px; border: 1px solid var(--line); border-radius: 99px; }
  :checked + span { border-color: var(--accent); box-shadow: inset 0 0 0 1px var(--accent); font-weight: 600; }
  :focus-visible + span { outline: 2px solid var(--accent); outline-offset: 2px; }
  .choices { display: grid; gap: 8px; }
  button { justify-content: flex-start; min-height: 52px; }
  button .muted { margin-left: auto; }
</style>
