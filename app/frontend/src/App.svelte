<script lang="ts">
  import { backend } from './lib/backend';
  import DetachedShell from './lib/DetachedShell.svelte';
  import MainShell from './lib/MainShell.svelte';
  import { parseWindowRoute } from './lib/route';
  import SecondaryShell from './lib/SecondaryShell.svelte';
  import SettingsShell from './lib/SettingsShell.svelte';

  const route = parseWindowRoute(typeof window !== 'undefined' ? window.location.search : '');
</script>

{#if route.kind === 'settings'}
  <SettingsShell windowId={route.id} initialTab={route.tab} client={backend} />
{:else if route.kind === 'detached'}
  <DetachedShell windowId={route.id} threadId={route.threadId} client={backend} />
{:else if route.kind === 'secondary'}
  <SecondaryShell windowId={route.id} client={backend} />
{:else}
  <MainShell client={backend} />
{/if}
