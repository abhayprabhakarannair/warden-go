<script lang="ts">
  import Dialog from './Dialog.svelte';
  import { home } from './home.svelte';

  let { agent, token }: { agent: string; token: string } = $props();
  const config = JSON.stringify({ server: location.origin, token_file: '/etc/warden/token', system: { disks: ['/'] } }, null, 2);
  const copy = () => navigator.clipboard.writeText(token).then(
    () => home.say('Copied'),
    () => home.say('The browser refused. Select it and copy it yourself.', true),
  );
</script>

<Dialog title="Token for {agent}" keep onclose={() => (home.token = undefined)}>
  <p>Copy it now. It is not kept here and can’t be shown again.</p>
  <div><code>{token}</code><button type="button" onclick={copy}>Copy</button></div>
  <p>On that machine, put it in <code>/etc/warden/token</code> and this in <code>/etc/warden/warden.json</code>:</p>
  <pre>{config}</pre>
  <p>Then run <code>warden check</code> there.</p>
</Dialog>

<style>
  div { display: flex; gap: 8px; align-items: center; }
  div code { flex: 1; overflow-wrap: anywhere; background: var(--sunk); border-radius: 8px; padding: 8px 10px; user-select: all; }
  pre { background: var(--sunk); border-radius: 8px; padding: 10px; overflow-x: auto; margin: 0; }
</style>
