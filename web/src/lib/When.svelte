<script lang="ts">
  import { ago, duration } from './format';
  import { home } from './home.svelte';

  let { t, lasting }: { t: number; lasting?: boolean } = $props();
</script>

<time title={new Date(t).toLocaleString()} datetime={new Date(t).toISOString()}>{lasting ? `for ${duration(home.now - t)}` : ago(t, home.now)}</time>
