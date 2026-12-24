<script lang="ts">
  import type { Snippet } from 'svelte';
  import { upper } from './format';
  import { message } from './home.svelte';

  interface Props {
    title: string;
    children: Snippet;
    onclose: () => void;
    run?: (form: FormData) => unknown; // closes when it is done, or says why it failed
    action?: string; // the button's text; without one, the content brings its own
    danger?: boolean;
    keep?: boolean; // holds something that can't be had again: only its button closes it
  }
  let { title, children, onclose, run, action, danger, keep }: Props = $props();
  const id = $props.id();
  let dialog: HTMLDialogElement;
  let busy = $state(false), problem = $state('');

  async function submit(e: SubmitEvent & { currentTarget: HTMLFormElement }) {
    e.preventDefault();
    if (!run) return;
    const form = new FormData(e.currentTarget, e.submitter);
    busy = true;
    problem = '';
    try {
      await run(form);
      dialog.close();
    } catch (err) { problem = `${upper(message(err))}.`; }
    busy = false;
  }
</script>

<dialog bind:this={dialog} aria-labelledby={id} closedby={keep ? 'none' : 'any'} {onclose}
  oncancel={e => keep && e.preventDefault()} {@attach el => {
    el.showModal();
    return () => onclose(); // also when what it is about goes away, so that it doesn't open again by itself
  }}>
  <form onsubmit={submit}>
    <h2 {id}>{title}</h2>
    <fieldset disabled={busy}>{@render children()}</fieldset>
    <p class="problem" role="alert">{problem}</p>
    <div class="actions">
      <button type="button" onclick={() => dialog.close()}>{run ? 'Cancel' : 'Close'}</button>
      {#if action}<button class={danger ? 'danger' : 'primary'} disabled={busy}>{action}</button>{/if}
    </div>
  </form>
</dialog>

<style>
  dialog {
    width: min(460px, calc(100vw - 32px)); border: 1px solid var(--line); border-radius: 16px; padding: 20px;
    background: var(--surface); color: var(--ink); box-shadow: 0 16px 48px #0005;
  }
  dialog::backdrop { background: #0007; }
  form, fieldset { display: grid; gap: 14px; }
  .actions { display: flex; justify-content: flex-end; gap: 8px; }
  .problem { color: var(--danger); }
  .problem:empty { display: none; }
  /* A sheet from the bottom, where the thumb is. */
  @media (max-width: 640px) {
    dialog { margin: auto 0 0; width: 100%; max-width: none; border-radius: 16px 16px 0 0; padding-bottom: calc(20px + env(safe-area-inset-bottom)); }
  }
</style>
