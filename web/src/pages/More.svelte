<script lang="ts">
  import AgentDialog from '../lib/AgentDialog.svelte';
  import Dialog from '../lib/Dialog.svelte';
  import { at, upper } from '../lib/format';
  import { home } from '../lib/home.svelte';
  import Icon from '../lib/Icon.svelte';
  import JobDialog from '../lib/JobDialog.svelte';
  import { commandText, cronText } from '../lib/logic';
  import type { Job } from '../lib/types';
  import When from '../lib/When.svelte';

  let adding = $state<'job' | 'agent'>();
  let renewing = $state(''), removing = $state('');
  let deleting = $state.raw<Job>();
  const words = (j: Job) => commandText(j.name, j.args, home.agent(j.agent));
</script>

<h1>More</h1>
<section>
  <div class="bar"><h2>Schedule</h2>{#if home.admin && home.agents.some(a => a.commands.length)}<button class="primary" onclick={() => (adding = 'job')}>Add</button>{/if}</div>
  {#if home.jobs.length}
    <ul class="rows card">
      {#each home.jobs as j (j.id)}
        <li>
          <span>
            <b>{upper(words(j))}</b>
            <span class="muted">{[j.cron && cronText(j.cron), j.enabled ? `next ${at(j.next, home.now)}` : 'paused', `on ${j.agent}`, `by ${j.by}`, j.note].filter(Boolean).join(' · ')}</span>
            {#if j.last}<span class="muted">Last {at(j.last, home.now)}: {j.result || 'running'}</span>{/if}
          </span>
          {#if home.admin}
            <div class="buttons">
              {#if !j.back}<button aria-label="{j.enabled ? 'Pause' : 'Resume'}: {words(j)}" onclick={() => home.attempt('PATCH', `api/jobs/${j.id}`, { enabled: !j.enabled })}>{j.enabled ? 'Pause' : 'Resume'}</button>{/if}
              <button aria-label="Delete: {words(j)}" onclick={() => (deleting = j)}>Delete</button>
            </div>
          {/if}
        </li>
      {/each}
    </ul>
  {:else}
    <p class="empty">Nothing is planned. Have the PC sleep at night, or a device use another link in the evening.</p>
  {/if}
  <p class="muted note">If its machine is off at that time, a command is skipped. Only a timed move’s way back is tried until it works.{#if home.otherZone}{' '}Repeating times are in {home.otherZone}, the server's time.{/if}</p>
</section>

<section>
  <div class="bar"><h2>Agents</h2>{#if home.admin}<button class="primary" onclick={() => (adding = 'agent')}>Add</button>{/if}</div>
  {#if home.agents.length}
    <ul class="rows card">
      {#each home.agents as a (a.name)}
        <li>
          <Icon name={a.online ? 'good' : 'off'} />
          <span><b>{a.name}</b><span class="muted">{#if a.online}online{:else if a.reason === 'never'}never connected{:else}last seen <When t={a.seen} />{/if}{a.version && `, version ${a.version}`}</span></span>
          {#if home.admin}
            <div class="buttons">
              <button aria-label="New token for {a.name}" onclick={() => (renewing = a.name)}>New token</button>
              <button aria-label="Remove {a.name}" onclick={() => (removing = a.name)}>Remove</button>
            </div>
          {/if}
        </li>
      {/each}
    </ul>
  {:else}
    <p class="empty">None yet</p>
  {/if}
</section>

<section>
  <h2>You</h2>
  <div class="card you">
    <p>{home.user?.name}, {home.admin ? 'admin' : 'viewer: you can look, not change anything'}</p>
    <p class="muted">People are added and removed on the server, with <code>wardend user</code>.</p>
    <button onclick={() => home.logout().catch(() => home.say('Still logged in: the server is not answering.', true))}>Log out</button>
  </div>
</section>

{#if adding === 'job'}<JobDialog onclose={() => (adding = undefined)} />{/if}
{#if adding === 'agent'}<AgentDialog onclose={() => (adding = undefined)} />{/if}
{#if renewing}<AgentDialog name={renewing} onclose={() => (renewing = '')} />{/if}
{#if removing}
  <Dialog title="Remove {removing}?" action="Remove" danger run={() => home.call('DELETE', `api/agents/${removing}`)} onclose={() => (removing = '')}>
    <p>Its token stops working, and its measurements and schedule are deleted. Its activity is kept.</p>
  </Dialog>
{/if}
{#if deleting}
  {const job = $derived(deleting)}
  <Dialog title="Delete this?" action="Delete" danger run={() => home.call('DELETE', `api/jobs/${job.id}`)} onclose={() => (deleting = undefined)}>
    <p>{job.back ? `${upper(words(job))} will not happen by itself then.` : upper(words(job))}</p>
  </Dialog>
{/if}

<style>
  .note { margin-top: 8px; }
  .you { display: grid; gap: 8px; justify-items: start; }
</style>
