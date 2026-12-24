<!-- Adds an agent, or gives the one named a new token. -->
<script lang="ts">
  import Dialog from './Dialog.svelte';
  import Field from './Field.svelte';
  import { home } from './home.svelte';

  let { name, onclose }: { name?: string; onclose: () => void } = $props();
  async function run(form: FormData) {
    const agent = name ?? `${form.get('name')}`;
    const { token } = await home.call<{ token: string }>('POST', 'api/agents', { name: agent });
    home.token = { agent, token };
  }
</script>

{#if name}
  <Dialog title="New token for {name}?" action="Replace" danger {run} {onclose}><p>Its current token stops working at once.</p></Dialog>
{:else}
  <Dialog title="Add an agent" action="Create token" {run} {onclose}>
    <Field label="Name" hint="Lower-case letters, digits, - and _">
      <input name="name" required pattern="[a-z0-9][a-z0-9_\-]{'{0,30}'}" autocapitalize="off" autocomplete="off" spellcheck="false" />
    </Field>
  </Dialog>
{/if}
