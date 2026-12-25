<script lang="ts">
  import Field from '../lib/Field.svelte';
  import { upper } from '../lib/format';
  import { home, message } from '../lib/home.svelte';

  let busy = $state(false), problem = $state('');
  async function submit(e: SubmitEvent & { currentTarget: HTMLFormElement }) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    busy = true;
    problem = '';
    try { await home.login(`${form.get('name')}`, `${form.get('password')}`); } catch (err) { problem = `${upper(message(err))}.`; }
    busy = false;
  }
</script>

<svelte:head><title>Log in · Warden</title></svelte:head>
<main>
  <form class="card" onsubmit={submit}>
    <h1>Warden</h1>
    {#if home.why}<p role="status">{home.why}</p>{/if}
    <Field label="Name"><input name="name" autocomplete="username" autocapitalize="off" required /></Field>
    <Field label="Password"><input name="password" type="password" autocomplete="current-password" required /></Field>
    {#if !isSecureContext}<p class="problem">Open this page with https:// instead. Over http:// the browser won’t keep you logged in.</p>{/if}
    <p class="problem" role="alert">{problem}</p>
    <button class="primary" disabled={busy}>{busy ? 'Logging in…' : 'Log in'}</button>
  </form>
</main>

<style>
  form { display: grid; gap: 14px; width: min(360px, 100%); margin: 14vh auto 0; }
  .problem { color: var(--danger); }
  .problem:empty { display: none; }
</style>
