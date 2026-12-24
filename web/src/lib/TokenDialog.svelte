<script lang="ts">
  import Dialog from './Dialog.svelte';
  import { home } from './home.svelte';

  let { agent, token }: { agent: string; token: string } = $props();
  const config = JSON.stringify({ server: location.origin, token_file: '/etc/warden/token', system: { disks: ['/'] } }, null, 2);
  let said = $state(''); // in the dialog: while it is open, a screen reader doesn't hear anything outside
  const copy = () => navigator.clipboard.writeText(token).then(
    () => { said = 'Copied.'; },
    () => { said = 'The browser refused. Select it and copy it yourself.'; },
  );
</script>

<Dialog title="Token for {agent}" keep onclose={() => (home.token = undefined)}>
  <p>Copy it now. It is not kept here and can’t be shown again.</p>
  <div><code>{token}</code><button type="button" onclick={copy}>Copy</button></div>
  <p role="status">{said}</p>
  <p>On that machine, put it in <code>/etc/warden/token</code> and this in <code>/etc/warden/warden.json</code>:</p>
  <pre>{config}</pre>
  <p>Then see whether the agent can use them: <code>sudo -u warden /usr/local/bin/warden check</code>, or just <code>warden check</code> on a router.</p>
</Dialog>

<style>
  div { display: flex; gap: 8px; align-items: center; }
  div code { flex: 1; overflow-wrap: anywhere; background: var(--sunk); border-radius: 8px; padding: 8px 10px; user-select: all; }
  [role='status']:empty { display: contents; }
  pre { background: var(--sunk); border-radius: 8px; padding: 10px; overflow-x: auto; margin: 0; }
</style>
