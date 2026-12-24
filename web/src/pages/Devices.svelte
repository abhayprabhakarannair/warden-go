<script lang="ts">
  import DeviceList from '../lib/DeviceList.svelte';
  import { home } from '../lib/home.svelte';
  import { data } from '../lib/logic';

  const agents = $derived(home.agents.filter(a => data(a, 'devices')));
</script>

{#each agents as agent (agent.name)}
  <DeviceList {agent} title={agents.length > 1 ? `Devices, ${agent.name}` : 'Devices'} />
{:else}
  <h1>Devices</h1>
  <p class="empty">No agent reports the devices on the network.</p>
{/each}
