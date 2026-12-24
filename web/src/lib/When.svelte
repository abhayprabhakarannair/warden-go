<script lang="ts">
  import { ago } from './format';
  import { home } from './home.svelte';

  let { t }: { t: number } = $props();
</script>

<time title={new Date(t).toLocaleString()} datetime={new Date(t).toISOString()}>{ago(t, home.now)}</time>
