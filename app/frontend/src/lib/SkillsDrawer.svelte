<script lang="ts">
  import ApexSelect from './ApexSelect.svelte';
  import { untrack } from 'svelte';
  import { filterSkills } from './apex';
  import { parseApexError, type BackendClient } from './backend';
  import type { SkillDetail, SkillSummary, TiersDoc } from './types';

  interface Props {
    client: BackendClient;
    repoRoot: string;
    tiers: TiersDoc;
    workersEnabled: boolean;
    embedded?: boolean;
    active?: boolean;
    onSkillCountChange?: (count: number) => void;
    onUseSkillInWorker?: (skillName: string) => void;
  }

  let {
    client,
    repoRoot,
    tiers,
    workersEnabled,
    embedded = false,
    active = false,
    onSkillCountChange,
    onUseSkillInWorker,
  }: Props = $props();

  let expanded = $state(false);
  let activeTab = $state<'skills' | 'tiers'>('skills');
  let subTablistEl = $state<HTMLDivElement | null>(null);

  let query = $state('');
  let kindFilter = $state('');
  let tierFilter = $state('');

  let skills = $state<SkillSummary[]>([]);
  let warnings = $state<string[]>([]);
  let loading = $state(false);
  let error = $state<string | null>(null);

  let selectedRef = $state<string | null>(null);
  let selectedDetail = $state<SkillDetail | null>(null);
  let detailLoading = $state(false);
  let detailError = $state<string | null>(null);

  let listSeq = 0;
  let detailSeq = 0;

  let isVisible = $derived(embedded ? active : expanded);

  let filteredSkills = $derived(
    filterSkills(skills, { kind: kindFilter, tier: tierFilter }),
  );
  let availableKinds = $derived.by(() => {
    const set = new Set<string>();
    for (const s of skills) {
      if (s.kind) set.add(s.kind);
    }
    return [...set].sort();
  });

  async function loadSkills(): Promise<void> {
    if (!repoRoot) {
      skills = [];
      warnings = [];
      onSkillCountChange?.(0);
      return;
    }
    const seq = ++listSeq;
    loading = skills.length === 0;
    error = null;
    try {
      const res = await client.listSkills(repoRoot, query.trim(), 50);
      if (seq !== listSeq) return;
      skills = res.skills;
      warnings = res.warnings;
      onSkillCountChange?.(res.skills.length);
    } catch (err) {
      if (seq !== listSeq) return;
      error = parseApexError(err).message;
    } finally {
      if (seq === listSeq) {
        loading = false;
      }
    }
  }

  async function openSkillDetail(ref: string): Promise<void> {
    if (selectedRef === ref) {
      selectedRef = null;
      selectedDetail = null;
      detailError = null;
      return;
    }
    selectedRef = ref;
    selectedDetail = null;
    detailError = null;
    const seq = ++detailSeq;
    detailLoading = true;
    try {
      const detail = await client.getSkill(repoRoot, ref);
      if (seq !== detailSeq) return;
      selectedDetail = detail;
    } catch (err) {
      if (seq !== detailSeq) return;
      detailError = parseApexError(err).message;
    } finally {
      if (seq === detailSeq) {
        detailLoading = false;
      }
    }
  }

  // Load skills whenever visible & repoRoot or query changes (debounced lightly for search).
  $effect(() => {
    const root = repoRoot;
    const isOpen = isVisible;
    const q = query;
    if (!root || !isOpen) return;

    const timer = setTimeout(
      () => {
        untrack(() => {
          void loadSkills();
        });
      },
      q.trim() ? 150 : 0,
    );
    return () => clearTimeout(timer);
  });

  // Reset detail preview on repo switch.
  $effect(() => {
    const _root = repoRoot;
    void _root;
    untrack(() => {
      selectedRef = null;
      selectedDetail = null;
      detailError = null;
      skills = [];
    });
  });

  function handleSubTabKeydown(event: KeyboardEvent): void {
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight' && event.key !== 'Home' && event.key !== 'End') {
      return;
    }
    event.preventDefault();
    const next: 'skills' | 'tiers' =
      event.key === 'Home'
        ? 'skills'
        : event.key === 'End'
          ? 'tiers'
          : activeTab === 'skills'
            ? 'tiers'
            : 'skills';
    activeTab = next;
    const idx = next === 'skills' ? 0 : 1;
    subTablistEl?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[idx]?.focus();
  }
</script>

<section class="drawer" data-slot="skills-drawer" aria-label="Skills and tiers drawer">
  {#if !embedded}
    <div class="drawer-head">
      <button
        type="button"
        class="drawer-toggle"
        aria-expanded={expanded}
        onclick={() => (expanded = !expanded)}
      >
        <span class="caret" aria-hidden="true">{expanded ? '▾' : '▸'}</span>
        <span>Skills &amp; Tiers</span>
        {#if skills.length > 0}
          <span class="head-count">{skills.length}</span>
        {/if}
      </button>
      {#if expanded}
        <div
          bind:this={subTablistEl}
          class="sub-switcher"
          role="tablist"
          aria-label="Skills or tiers view"
        >
          <button
            type="button"
            class="sub-btn"
            class:active={activeTab === 'skills'}
            role="tab"
            aria-selected={activeTab === 'skills'}
            tabindex={activeTab === 'skills' ? 0 : -1}
            onclick={() => (activeTab = 'skills')}
            onkeydown={handleSubTabKeydown}
          >
            Skills
          </button>
          <button
            type="button"
            class="sub-btn"
            class:active={activeTab === 'tiers'}
            role="tab"
            aria-selected={activeTab === 'tiers'}
            tabindex={activeTab === 'tiers' ? 0 : -1}
            onclick={() => (activeTab = 'tiers')}
            onkeydown={handleSubTabKeydown}
          >
            Tiers
          </button>
        </div>
      {/if}
    </div>
  {:else}
    <div class="embedded-bar">
      <div
        bind:this={subTablistEl}
        class="sub-switcher"
        role="tablist"
        aria-label="Skills or tiers view"
      >
        <button
          type="button"
          class="sub-btn"
          class:active={activeTab === 'skills'}
          role="tab"
          aria-selected={activeTab === 'skills'}
          tabindex={activeTab === 'skills' ? 0 : -1}
          onclick={() => (activeTab = 'skills')}
          onkeydown={handleSubTabKeydown}
        >
          Skills{skills.length > 0 ? ` (${skills.length})` : ''}
        </button>
        <button
          type="button"
          class="sub-btn"
          class:active={activeTab === 'tiers'}
          role="tab"
          aria-selected={activeTab === 'tiers'}
          tabindex={activeTab === 'tiers' ? 0 : -1}
          onclick={() => (activeTab = 'tiers')}
          onkeydown={handleSubTabKeydown}
        >
          Tiers
        </button>
      </div>
    </div>
  {/if}

  {#if isVisible}
    {#if activeTab === 'skills'}
      <div class="search-row">
        <input
          type="search"
          class="search-input"
          bind:value={query}
          placeholder="Search skills…"
          aria-label="Search skills"
          autocomplete="off"
          spellcheck={false}
        />
        <ApexSelect
          bind:value={kindFilter}
          ariaLabel="Filter by kind"
          compact={true}
          options={[
            { value: '', label: 'All kinds' },
            ...availableKinds.map((k) => ({ value: k, label: k })),
          ]}
        />
        {#if tiers.knownTiers.length > 0}
          <ApexSelect
            bind:value={tierFilter}
            ariaLabel="Filter by tier"
            compact={true}
            options={[
              { value: '', label: 'Tier' },
              ...tiers.knownTiers.map((t) => ({ value: t, label: t })),
            ]}
          />
        {/if}
      </div>

      {#if error}
        <div class="inline-err" role="alert">
          <span>{error}</span>
        </div>
      {/if}

      {#if warnings.length > 0}
        <div class="warn-note" title={warnings.join('\n')}>
          {warnings.length} discovery warning{warnings.length === 1 ? '' : 's'}
        </div>
      {/if}

      {#if loading && skills.length === 0}
        <div class="empty-state">Loading skills…</div>
      {:else if filteredSkills.length === 0}
        <div class="empty-state">No matching skills.</div>
      {:else}
        <ul class="skill-list" data-slot="skills-list">
          {#each filteredSkills as sk (sk.ref)}
            {@const isSelected = selectedRef === sk.ref}
            <li class="skill-item" class:selected={isSelected} data-state={isSelected ? 'active' : 'inactive'}>
              <button
                type="button"
                class="skill-btn"
                aria-expanded={isSelected}
                onclick={() => void openSkillDetail(sk.ref)}
                title={sk.description || sk.ref}
              >
                <div class="skill-top">
                  <span class="sk-ref truncate">{sk.ref}</span>
                  <span class="sk-tags">
                    {#if sk.tier}
                      <span class="tier-pill">{sk.tier}</span>
                    {/if}
                    <span class="src-pill">{sk.source}</span>
                    {#if sk.issues.length > 0}
                      <span class="issue-dot" title={sk.issues.join('\n')}>!</span>
                    {/if}
                  </span>
                </div>
                {#if sk.description}
                  <div class="sk-desc truncate">{sk.description}</div>
                {/if}
              </button>
            </li>
          {/each}
        </ul>
      {/if}

      {#if selectedRef}
        <div class="skill-preview" data-slot="skill-preview" aria-label="Skill detail preview">
          <div class="preview-head">
            <span class="preview-title truncate">{selectedRef}</span>
            <div class="preview-actions">
              {#if workersEnabled && selectedDetail && onUseSkillInWorker}
                <button
                  type="button"
                  class="use-worker-btn"
                  title="Add skill to Spawn Worker form"
                  onclick={() => onUseSkillInWorker(selectedDetail!.name)}
                >
                  + Worker
                </button>
              {/if}
              <button
                type="button"
                class="dismiss-btn"
                aria-label="Close skill preview"
                onclick={() => {
                  selectedRef = null;
                  selectedDetail = null;
                }}
              >
                ×
              </button>
            </div>
          </div>

          {#if detailLoading}
            <div class="muted-msg">Loading skill…</div>
          {:else if detailError}
            <div class="inline-err" role="alert">{detailError}</div>
          {:else if selectedDetail}
            <div class="preview-meta">
              <span class="meta-pill">{selectedDetail.kind}</span>
              {#if selectedDetail.tier}
                <span class="meta-pill accent">{selectedDetail.tier}</span>
              {/if}
              <span class="meta-pill">{selectedDetail.source}</span>
            </div>
            {#if selectedDetail.tags.length > 0}
              <div class="preview-tags">
                {#each selectedDetail.tags as tag (tag)}
                  <span class="tag-chip">{tag}</span>
                {/each}
              </div>
            {/if}
            {#if selectedDetail.issues.length > 0}
              <div class="inline-err" role="alert">Issues: {selectedDetail.issues.join('; ')}</div>
            {/if}
            {#if selectedDetail.body.trim()}
              <pre class="preview-body">{selectedDetail.body}</pre>
            {/if}
          {/if}
        </div>
      {/if}
    {:else}
      <!-- TIERS READOUT -->
      {#if !tiers.exists}
        <div class="empty-state">No <code>tiers.md</code> in this repository.</div>
      {:else if tiers.tables.length > 0}
        <div class="tiers-wrap">
          {#each tiers.tables as tbl, idx (idx)}
            <div class="tier-table-block">
              {#if tbl.heading}
                <div class="tier-heading">{tbl.heading}</div>
              {/if}
              <div class="table-scroll">
                <table class="tier-table">
                  {#if tbl.columns.length > 0}
                    <thead>
                      <tr>
                        {#each tbl.columns as col, cIdx (cIdx)}
                          <th>{col}</th>
                        {/each}
                      </tr>
                    </thead>
                  {/if}
                  <tbody>
                    {#each tbl.rows as row, rIdx (rIdx)}
                      <tr>
                        {#each row as cell, cellIdx (cellIdx)}
                          <td>{cell}</td>
                        {/each}
                      </tr>
                    {/each}
                  </tbody>
                </table>
              </div>
            </div>
          {/each}
        </div>
      {:else if tiers.markdown.trim()}
        <pre class="tiers-raw">{tiers.markdown}</pre>
      {:else}
        <div class="empty-state"><code>tiers.md</code> is empty.</div>
      {/if}
    {/if}
  {/if}
</section>

<style>
  .drawer {
    display: flex;
    flex-direction: column;
    gap: 6px;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    min-width: 0;
  }

  .drawer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 2px 0;
    gap: 6px;
  }

  .embedded-bar {
    display: flex;
    align-items: center;
    justify-content: flex-start;
  }

  .drawer-toggle {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: 0;
    background: transparent;
    padding: 2px 4px;
    border-radius: var(--radius-xs, 4px);
    color: var(--fg-muted);
    font-size: 11px;
    font-weight: 600;
    letter-spacing: 0.02em;
    text-align: left;
    flex: 1;
    cursor: pointer;
    touch-action: manipulation;
    transition: color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .drawer-toggle:hover {
    background: transparent;
    color: var(--fg);
  }

  .caret {
    font-size: 10px;
    color: var(--fg-dim);
  }

  .head-count {
    font-family: var(--font-mono);
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 0 5px;
    border-radius: var(--radius-pill, 999px);
  }

  .sub-switcher {
    display: inline-flex;
    gap: 2px;
    padding: 2px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .sub-btn {
    padding: 2px 8px;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 10.5px;
    font-weight: 500;
    font-variant-numeric: tabular-nums;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .sub-btn:hover:not(.active) {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .sub-btn.active {
    background: var(--bg-surface, var(--bg-elevated));
    color: var(--fg);
    font-weight: 600;
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .search-row {
    display: flex;
    align-items: center;
    gap: 4px;
    min-width: 0;
  }

  .search-input {
    flex: 1 1 auto;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm, 6px);
    padding: 4px 8px;
    font-size: 11.5px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .search-input:focus-visible {
    outline: none;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .skill-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 210px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .skill-item {
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    border: 1px solid transparent;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .skill-item:hover {
    background: var(--bg-hover);
  }

  .skill-item.selected {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 28%, transparent);
  }

  .skill-btn {
    width: 100%;
    display: flex;
    flex-direction: column;
    gap: 2px;
    border: 0;
    background: transparent;
    padding: 5px 7px;
    border-radius: var(--radius-sm, 6px);
    text-align: left;
    cursor: pointer;
    touch-action: manipulation;
  }

  .skill-btn:hover {
    background: transparent;
  }

  .skill-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    min-width: 0;
    width: 100%;
  }

  .sk-ref {
    font-family: var(--font-mono);
    font-size: 11px;
    font-weight: 500;
    color: var(--fg);
    min-width: 0;
  }

  .sk-tags {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
  }

  .tier-pill {
    font-size: 9.5px;
    font-weight: 600;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    padding: 1px 5px;
    border-radius: var(--radius-pill, 999px);
  }

  .src-pill {
    font-size: 9.5px;
    color: var(--fg-dim);
  }

  .issue-dot {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 14px;
    height: 14px;
    border-radius: 50%;
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    color: var(--warn);
    font-weight: 700;
    font-size: 9.5px;
  }

  .sk-desc {
    font-size: 11px;
    color: var(--fg-muted);
    line-height: 1.35;
    width: 100%;
  }

  .skill-preview {
    border: 1px solid var(--border);
    border-radius: var(--radius-md, 8px);
    background: var(--bg-surface, var(--bg-elevated));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
    padding: 9px 10px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .preview-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    padding-bottom: 6px;
  }

  .preview-title {
    font-family: var(--font-mono);
    font-size: 11px;
    font-weight: 600;
    color: var(--fg);
    min-width: 0;
  }

  .preview-actions {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
  }

  .use-worker-btn {
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid transparent;
    background: var(--accent);
    color: var(--accent-fg, #fff);
    font-size: 10.5px;
    font-weight: 600;
    cursor: pointer;
    touch-action: manipulation;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .use-worker-btn:hover {
    opacity: 0.92;
    background: var(--accent);
    border-color: transparent;
  }

  .dismiss-btn {
    border: 0;
    background: transparent;
    color: var(--fg-muted);
    padding: 1px 5px;
    border-radius: var(--radius-xs, 4px);
    font-size: 13px;
    line-height: 1;
    cursor: pointer;
  }

  .dismiss-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .preview-meta,
  .preview-tags {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
  }

  .meta-pill,
  .tag-chip {
    font-size: 10px;
    font-weight: 500;
    padding: 1px 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
  }

  .meta-pill.accent {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
  }

  .tag-chip {
    color: var(--fg-dim);
  }

  .preview-body,
  .tiers-raw {
    margin: 0;
    max-height: 160px;
    overflow: auto;
    overscroll-behavior: contain;
    font-family: var(--font-mono);
    font-size: 10.5px;
    line-height: 1.5;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--fg);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-sm, 6px);
    padding: 7px 8px;
  }

  .tiers-wrap {
    display: flex;
    flex-direction: column;
    gap: 10px;
    max-height: 250px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .tier-table-block {
    display: flex;
    flex-direction: column;
    gap: 5px;
  }

  .tier-heading {
    font-size: 11px;
    color: var(--fg);
    font-weight: 600;
    padding: 0 2px;
  }

  .table-scroll {
    overflow-x: auto;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .tier-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 10.5px;
  }

  .tier-table th,
  .tier-table td {
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    padding: 5px 7px;
    text-align: left;
    vertical-align: top;
  }

  .tier-table tbody tr:last-child td {
    border-bottom: 0;
  }

  .tier-table th {
    background: var(--bg-elevated);
    color: var(--fg-muted);
    font-weight: 600;
    font-size: 10px;
    text-transform: uppercase;
    letter-spacing: 0.04em;
  }

  .tier-table tbody tr:hover td {
    background: var(--bg-hover);
  }

  .warn-note {
    font-size: 11px;
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
    border-radius: var(--radius-sm, 6px);
    padding: 4px 8px;
  }

  .inline-err {
    border-radius: var(--radius-sm, 6px);
    border: 1px solid color-mix(in srgb, var(--err) 26%, transparent);
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    padding: 6px 8px;
    font-size: 11px;
    line-height: 1.35;
  }

  .muted-msg {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .empty-state {
    padding: 12px 10px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-dim);
    font-size: 11.5px;
    text-align: center;
  }

  .empty-state code {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-muted);
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .drawer-toggle:focus-visible,
  .sub-btn:focus-visible,
  .skill-btn:focus-visible,
  .use-worker-btn:focus-visible,
  .dismiss-btn:focus-visible {
    outline: none;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  @media (prefers-reduced-motion: reduce) {
    .drawer-toggle,
    .sub-btn,
    .search-input,
    .skill-item,
    .use-worker-btn {
      transition: none;
    }
  }
</style>
