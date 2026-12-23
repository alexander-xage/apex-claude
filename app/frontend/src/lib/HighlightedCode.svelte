<script lang="ts">
  import { highlightCodeWithSearch } from './syntax';

  interface Props {
    code: string;
    lang?: string;
    query?: string;
    baseMatchIndex?: number;
    activeMatchIndex?: number;
  }

  let {
    code,
    lang = '',
    query = '',
    baseMatchIndex = 0,
    activeMatchIndex = -1,
  }: Props = $props();

  let spans = $derived(
    highlightCodeWithSearch(code, lang, query, baseMatchIndex, activeMatchIndex),
  );
</script>

{#each spans as span, idx (idx)}{#if span.match}<mark
      class="search-mark"
      class:active={span.active}
      data-match-index={span.matchIndex}
      data-match-active={span.active ? 'true' : undefined}>{span.text}</mark
    >{:else if span.kind === 'plain'}{span.text}{:else}<span class="syn-{span.kind}"
      >{span.text}</span
    >{/if}{/each}

<style>
  .search-mark {
    background: var(--match-bg);
    color: inherit;
    padding: 0;
    border-radius: 2px;
    box-decoration-break: clone;
    -webkit-box-decoration-break: clone;
  }

  .search-mark.active {
    background: var(--match-active-bg);
    color: var(--match-active-fg);
    box-shadow: 0 0 0 1px color-mix(in srgb, var(--match-active-bg) 80%, transparent);
  }

  .syn-keyword {
    color: var(--syn-keyword);
  }

  .syn-string {
    color: var(--syn-string);
  }

  .syn-number {
    color: var(--syn-number);
  }

  .syn-comment {
    color: var(--syn-comment);
    font-style: italic;
  }

  .syn-function {
    color: var(--syn-function);
  }

  .syn-type {
    color: var(--syn-type);
  }

  .syn-operator {
    color: var(--syn-operator);
  }

  .syn-property {
    color: var(--syn-property);
  }

  .syn-punct {
    color: var(--syn-punct);
  }

  .syn-add {
    color: var(--syn-add);
  }

  .syn-del {
    color: var(--syn-del);
  }
</style>
