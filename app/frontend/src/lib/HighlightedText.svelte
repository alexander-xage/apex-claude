<script lang="ts">
  import { splitHighlightSegments } from './search';

  interface Props {
    text: string;
    query?: string;
    baseMatchIndex?: number;
    activeMatchIndex?: number;
  }

  let { text, query = '', baseMatchIndex = 0, activeMatchIndex = -1 }: Props = $props();

  let spans = $derived(splitHighlightSegments(text, query, baseMatchIndex, activeMatchIndex));
</script>

{#each spans as span, idx (idx)}{#if span.match}<mark
      class="search-mark"
      class:active={span.active}
      data-match-index={span.matchIndex}
      data-match-active={span.active ? 'true' : undefined}>{span.text}</mark
    >{:else}{span.text}{/if}{/each}

<style>
  .search-mark {
    background: var(--match-bg);
    color: inherit;
    padding: 0 1px;
    border-radius: 2px;
    box-decoration-break: clone;
    -webkit-box-decoration-break: clone;
  }

  .search-mark.active {
    background: var(--match-active-bg);
    color: var(--match-active-fg);
    box-shadow: 0 0 0 1px color-mix(in srgb, var(--match-active-bg) 80%, transparent);
  }
</style>
