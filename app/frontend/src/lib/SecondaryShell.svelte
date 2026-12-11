<script lang="ts">
  import type { BackendClient } from './backend';
  import MainShell from './MainShell.svelte';

  interface Props {
    windowId: string;
    client: BackendClient;
  }

  let { windowId, client }: Props = $props();
</script>

<MainShell {client} popout={{ windowId }} />
