<script lang="ts">
  import type { BackendClient } from './backend';
  import MainShell from './MainShell.svelte';

  interface Props {
    windowId: string;
    threadId: string;
    client: BackendClient;
  }

  let { windowId, threadId, client }: Props = $props();
</script>

<MainShell {client} popout={{ windowId, initialThreadId: threadId }} />
