<script lang="ts">
  import { home } from './home.svelte';

  const toast = $derived(home.toast);
  function undo() {
    toast?.undo?.();
    home.toast = undefined;
  }
</script>

<!-- A popover, so that it is also seen above a dialog that is open. What is around it is always there, else a screen
     reader doesn't notice it appear. -->
<div role="status"><div popover="manual" class={{ bad: toast?.bad }} {@attach el => {
  if (!home.toast) return;
  el.showPopover();
  return () => el.hidePopover();
}}>
  <span>{toast?.text}</span>
  {#if toast?.undo}<button class="link" onclick={undo}>Undo</button>{/if}
</div></div>

<style>
  [popover] {
    position: fixed; inset: auto auto 24px 50%; translate: -50% 0; margin: 0; width: max-content; max-width: calc(100vw - 24px);
    padding: 6px 16px; border: 0; border-radius: 12px; background: var(--ink); color: var(--page);
  }
  :popover-open { display: flex; align-items: center; gap: 8px; min-height: 44px; }
  .bad { background: var(--bad-fill); color: #fff; }
  button { color: inherit; text-decoration: underline; font-weight: 600; }
  @media (max-width: 640px) { [popover] { bottom: calc(68px + env(safe-area-inset-bottom)); } }
</style>
