<script lang="ts">
  import { at, duration } from './format';
  import { home } from './home.svelte';
  import Icon from './Icon.svelte';
  import type { Alert } from './types';

  let { alert: a }: { alert: Alert } = $props();
  const mute = () => home.attempt('POST', 'api/mutes', { key: a.key, muted: !a.muted });
</script>

<li>
  <Icon name={a.closed ? 'good' : a.severity === 'critical' ? 'bad' : 'warn'} />
  <span>
    <b>{a.text}</b>
    <span class="muted">{a.closed ? `${at(a.opened, home.now)}, lasted ${duration(a.closed - a.opened)}` : `for ${duration(home.now - a.opened)}${a.muted ? ', muted until it has been over for a day' : ''}`}</span>
  </span>
  {#if home.admin && !a.closed}
    <button class="link" aria-label="{a.muted ? 'Unmute' : 'Mute'}: {a.text}" onclick={mute}>{a.muted ? 'Unmute' : 'Mute'}</button>
  {/if}
</li>
