<script lang="ts">
  import { backend } from './lib/backend';
  import MainShell from './lib/MainShell.svelte';
  import { parseWindowRoute } from './lib/route';
  import SecondaryShell from './lib/SecondaryShell.svelte';

  const route = parseWindowRoute(typeof window !== 'undefined' ? window.location.search : '');
</script>

{#if route.kind === 'secondary'}
  <SecondaryShell windowId={route.id} client={backend} />
{:else}
  <MainShell client={backend} />
{/if}
