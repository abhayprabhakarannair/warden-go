<script lang="ts">
  import Dialog from './Dialog.svelte';
  import Field from './Field.svelte';
  import { upper } from './format';
  import { home } from './home.svelte';
  import { action, cron, devices, type Repeat } from './logic';
  import type { ArgSpec } from './types';

  let { onclose }: { onclose: () => void } = $props();
  const agents = $derived(home.agents.filter(a => a.commands.length));
  // What was picked stays picked for as long as it is there.
  let pickedAgent = $state(''), pickedName = $state('');
  const agent = $derived(agents.find(a => a.name === pickedAgent) ?? agents[0]);
  const spec = $derived(agent?.commands.find(c => c.name === pickedName) ?? agent?.commands[0]);
  let repeat = $state<Repeat | 'once' | 'cron'>('daily');
  const zone = $derived(home.otherZone && `The server's time (${home.otherZone})`);

  function options(arg: ArgSpec): string[][] | undefined {
    if (arg.options) return arg.options.map(o => [o, o === 'auto' ? 'automatic' : o]);
    const list = arg.name === 'device' && agent ? devices(agent).filter(d => d.reserved).map(d => [d.ip, d.name || d.ip]) : [];
    return list.length ? list : undefined;
  }

  const add = (form: FormData) => {
    const text = (key: string) => `${form.get(key) ?? ''}`;
    return home.call('POST', 'api/jobs', {
      agent: agent?.name, name: spec?.name, note: text('note'),
      args: Object.fromEntries((spec?.args ?? []).map(a => [a.name, text(`arg ${a.name}`)])),
      ...(repeat === 'once' ? { next: +new Date(text('at')) } : { cron: repeat === 'cron' ? text('cron') : cron(repeat, text('time')) }),
    });
  };
</script>

{#if agent && spec}
  <Dialog title="Schedule a command" action="Add" run={add} {onclose}>
    <Field label="On">
      <select bind:value={() => agent.name, v => (pickedAgent = v)}>{#each agents as a (a.name)}<option>{a.name}</option>{/each}</select>
    </Field>
    <Field label="Do">
      <select bind:value={() => spec.name, v => (pickedName = v)}>{#each agent.commands as c (c.name)}<option value={c.name}>{action(c.name)}</option>{/each}</select>
    </Field>
    {#each spec.args as arg (`${agent.name} ${spec.name} ${arg.name}`)}
      {const list = $derived(options(arg))}
      <Field label={upper(arg.name)}>
        {#if list}
          <select name="arg {arg.name}">{#each list as [value, text] (value)}<option {value}>{text}</option>{/each}</select>
        {:else}
          <input name="arg {arg.name}" required />
        {/if}
      </Field>
    {/each}
    <Field label="When">
      <select bind:value={repeat}>
        <option value="once">Once</option>
        <option value="daily">Every day</option>
        <option value="weekdays">Weekdays</option>
        <option value="weekends">Weekends</option>
        <option value="cron">Cron expression</option>
      </select>
    </Field>
    {#if repeat === 'once'}
      <Field label="Day and time"><input type="datetime-local" name="at" required /></Field>
    {:else if repeat === 'cron'}
      <Field label="Expression" hint="minute hour day month weekday. {zone}"><input name="cron" required placeholder="30 22 * * 1-5" /></Field>
    {:else}
      <Field label="At" hint={zone}><input type="time" name="time" required /></Field>
    {/if}
    <Field label="Note" hint="Optional"><input name="note" maxlength="100" /></Field>
  </Dialog>
{/if}
