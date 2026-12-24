<script module lang="ts">
  export type PowerCommand = 'suspend' | 'shutdown' | 'reboot';
  const titles: Record<PowerCommand, string> = { suspend: 'Put to sleep', shutdown: 'Shut down', reboot: 'Restart' };
</script>

<script lang="ts">
  import Dialog from './Dialog.svelte';
  import { home } from './home.svelte';

  let { agent, name, onclose }: { agent: string; name: PowerCommand; onclose: () => void } = $props();
</script>

<Dialog title="{titles[name]} {agent}?" action={titles[name]} danger {onclose} run={() => { home.command(agent, name); }}>
  <p>{name === 'suspend' ? 'Nothing here can wake it again: someone has to be at the machine.' : 'Unsaved work on it is lost.'}</p>
</Dialog>
