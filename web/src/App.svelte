<script lang="ts">
  import { home, message } from './lib/home.svelte';
  import Icon, { type IconName } from './lib/Icon.svelte';
  import Toast from './lib/Toast.svelte';
  import TokenDialog from './lib/TokenDialog.svelte';
  import When from './lib/When.svelte';
  import Activity from './pages/Activity.svelte';
  import Charts from './pages/Charts.svelte';
  import Devices from './pages/Devices.svelte';
  import Login from './pages/Login.svelte';
  import More from './pages/More.svelte';
  import Now from './pages/Now.svelte';

  const pages = [
    { id: 'now', title: 'Now', Page: Now },
    { id: 'devices', title: 'Devices', Page: Devices },
    { id: 'charts', title: 'Charts', Page: Charts },
    { id: 'activity', title: 'Activity', Page: Activity },
    { id: 'more', title: 'More', Page: More },
  ] satisfies { id: IconName; title: string; Page: unknown }[];

  let hash = $state(location.hash);
  const here = $derived(pages.find(p => `#${p.id}` === hash) ?? pages[0]!);
  const problems = $derived(home.open.filter(a => !a.muted).length);

  function go() {
    hash = location.hash;
    scrollTo(0, 0);
  }
</script>

<svelte:window onhashchange={go} />
<svelte:document onvisibilitychange={home.tick} />

{#if home.loggedOut}
  <Login />
{:else if !home.seen}
  <p class="empty" role="status">{home.checking ? 'Connecting…' : 'The server is not answering. Trying again…'}</p>
{:else}
  <nav>
    <a class="brand" href="#now"><img src="./favicon.svg" alt="" />Warden</a>
    <div class="tabs">
      {#each pages as p (p.id)}
        <a href="#{p.id}" aria-current={p === here ? 'page' : undefined}><Icon name={p.id} />{p.title}</a>
      {/each}
    </div>
  </nav>
  {#if !home.live && !home.checking}<p class="notice" role="status">No connection to the server. This is how it was <When t={home.seen} />.</p>{/if}
  <main>
    {#key here}<svelte:boundary onerror={e => console.error(e)}>
      <here.Page />
      {#snippet failed(e, reset)}
        <h1>This page broke</h1>
        <p class="muted">{message(e)}</p>
        <button onclick={reset}>Try again</button>
      {/snippet}
    </svelte:boundary>{/key}
  </main>
{/if}
{#if home.token}<TokenDialog {...home.token} />{/if}
<Toast />

<svelte:head>{#if !home.loggedOut}<title>{problems ? `(${problems}) ` : ''}{here.title} · Warden</title>{/if}</svelte:head>

<style>
  nav {
    display: flex; align-items: center; gap: 24px; padding: 0 max(20px, calc(50vw - 540px)); height: 56px; position: sticky; top: 0; z-index: 2;
    background: var(--surface); border-bottom: 1px solid var(--line);
  }
  .brand { display: flex; align-items: center; gap: 8px; font-weight: 700; color: inherit; text-decoration: none; }
  img { width: 24px; height: 24px; }
  .tabs { display: flex; gap: 4px; }
  .tabs a { display: flex; align-items: center; gap: 6px; min-height: 44px; padding: 0 12px; color: var(--muted); text-decoration: none; }
  .tabs a:hover { color: var(--ink); }
  .tabs [aria-current] { color: var(--ink); font-weight: 600; box-shadow: inset 0 -2px var(--accent); }
  .notice { position: sticky; top: 56px; z-index: 1; padding: 10px max(20px, calc(50vw - 540px)); background: var(--ink); color: var(--page); }
  @media (max-width: 640px) {
    nav { position: fixed; inset: auto 0 0; height: auto; padding: 0 0 env(safe-area-inset-bottom); border-top: 1px solid var(--line); border-bottom: 0; }
    .brand { display: none; }
    .tabs { flex: 1; gap: 0; }
    .tabs a { --size: 22px; flex: 1; flex-direction: column; justify-content: center; gap: 1px; min-height: 56px; padding: 0; font-size: 12px; }
    .tabs [aria-current] { box-shadow: inset 0 2px var(--accent); }
    .notice { top: 0; }
  }
</style>
