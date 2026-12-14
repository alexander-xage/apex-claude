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
    onUseSkillInWorker?: (skillName: string) => void;
  }

  let { client, repoRoot, tiers, workersEnabled, onUseSkillInWorker }: Props = $props();

  let expanded = $state(false);
  let activeTab = $state<'skills' | 'tiers'>('skills');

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

  // Load skills whenever expanded & repoRoot or query changes (debounced lightly for search).
  $effect(() => {
    const root = repoRoot;
    const isOpen = expanded;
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
</script>

<section class="drawer" aria-label="Skills and tiers drawer">
  <div class="drawer-head">
    <button
      type="button"
      class="drawer-toggle"
      aria-expanded={expanded}
      onclick={() => (expanded = !expanded)}
    >
      <span>{expanded ? '▾' : '▸'} SKILLS &amp; TIERS{skills.length > 0 ? ` (${skills.length})` : ''}</span>
    </button>
    {#if expanded}
      <div class="tab-toggle" role="tablist" aria-label="Skills or tiers view">
        <button
          type="button"
          class="chip-btn"
          class:active-chip={activeTab === 'skills'}
          role="tab"
          aria-selected={activeTab === 'skills'}
          onclick={() => (activeTab = 'skills')}
        >
          skills
        </button>
        <button
          type="button"
          class="chip-btn"
          class:active-chip={activeTab === 'tiers'}
          role="tab"
          aria-selected={activeTab === 'tiers'}
          onclick={() => (activeTab = 'tiers')}
        >
          tiers
        </button>
      </div>
    {/if}
  </div>

  {#if expanded}
    {#if activeTab === 'skills'}
      <div class="search-row">
        <input
          type="text"
          bind:value={query}
          placeholder="search skills…"
          aria-label="Search skills"
        />
        <ApexSelect
          bind:value={kindFilter}
          ariaLabel="Filter by kind"
          compact={true}
          options={[
            { value: '', label: 'all kinds' },
            ...availableKinds.map((k) => ({ value: k, label: k })),
          ]}
        />
        {#if tiers.knownTiers.length > 0}
          <ApexSelect
            bind:value={tierFilter}
            ariaLabel="Filter by tier"
            compact={true}
            options={[
              { value: '', label: 'tier' },
              ...tiers.knownTiers.map((t) => ({ value: t, label: t })),
            ]}
          />
        {/if}
      </div>

      {#if error}
        <div class="inline-err" role="alert">
          <span>[err] {error}</span>
        </div>
      {/if}

      {#if warnings.length > 0}
        <div class="warn-note" title={warnings.join('\n')}>
          {warnings.length} discovery warning{warnings.length === 1 ? '' : 's'}
        </div>
      {/if}

      {#if loading && skills.length === 0}
        <div class="muted">loading skills…</div>
      {:else if filteredSkills.length === 0}
        <div class="muted">no matching skills</div>
      {:else}
        <ul class="skill-list">
          {#each filteredSkills as sk (sk.ref)}
            {@const isSelected = selectedRef === sk.ref}
            <li class="skill-item" class:selected={isSelected}>
              <button
                type="button"
                class="skill-btn"
                onclick={() => void openSkillDetail(sk.ref)}
                title={sk.description || sk.ref}
              >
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
              </button>
              {#if sk.description}
                <div class="sk-desc truncate">{sk.description}</div>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}

      {#if selectedRef}
        <div class="skill-preview" aria-label="Skill detail preview">
          <div class="preview-head">
            <span class="preview-title truncate">{selectedRef}</span>
            <div class="preview-actions">
              {#if workersEnabled && selectedDetail && onUseSkillInWorker}
                <button
                  type="button"
                  class="chip-btn active-chip"
                  title="Add skill to Spawn Worker form"
                  onclick={() => onUseSkillInWorker(selectedDetail!.name)}
                >
                  + worker
                </button>
              {/if}
              <button
                type="button"
                class="icon-btn"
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
            <div class="muted">loading skill…</div>
          {:else if detailError}
            <div class="inline-err">[err] {detailError}</div>
          {:else if selectedDetail}
            <div class="preview-meta">
              <span>kind: {selectedDetail.kind}</span>
              {#if selectedDetail.tier}
                <span>tier: {selectedDetail.tier}</span>
              {/if}
              <span>src: {selectedDetail.source}</span>
            </div>
            {#if selectedDetail.tags.length > 0}
              <div class="preview-line">tags: {selectedDetail.tags.join(', ')}</div>
            {/if}
            {#if selectedDetail.issues.length > 0}
              <div class="inline-err">issues: {selectedDetail.issues.join('; ')}</div>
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
        <div class="muted">no tiers.md in this repo</div>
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
        <div class="muted">tiers.md is empty</div>
      {/if}
    {/if}
  {/if}
</section>

<style>
  .drawer {
    display: flex;
    flex-direction: column;
    gap: 5px;
  }

  .drawer-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    border-bottom: 1px solid var(--border);
    padding-bottom: 3px;
    gap: 4px;
  }

  .drawer-toggle {
    border: 0;
    background: transparent;
    padding: 0;
    color: var(--fg-muted);
    font-size: 11px;
    letter-spacing: 0.06em;
    text-align: left;
    flex: 1;
  }

  .drawer-toggle:hover {
    background: transparent;
    color: var(--fg);
  }

  .tab-toggle {
    display: flex;
    gap: 2px;
  }

  .chip-btn {
    padding: 0 5px;
    font-size: 10px;
    color: var(--fg-dim);
    border-color: var(--border);
    background: var(--bg);
  }

  .chip-btn.active-chip {
    color: var(--accent);
    border-color: var(--accent);
  }

  .search-row {
    display: flex;
    gap: 3px;
  }

  .search-row input {
    flex: 1;
    min-width: 0;
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 2px 5px;
    font-size: 11px;
  }

  .search-row select {
    background: var(--bg);
    color: var(--fg);
    border: 1px solid var(--border);
    padding: 2px 3px;
    font-family: inherit;
    font-size: 10px;
    max-width: 72px;
  }

  .skill-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 180px;
    overflow-y: auto;
  }

  .skill-item {
    background: var(--bg);
    border: 1px solid transparent;
    padding: 2px 4px;
  }

  .skill-item.selected {
    border-color: var(--accent);
    background: var(--bg-hover);
  }

  .skill-btn {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 4px;
    border: 0;
    background: transparent;
    padding: 0;
    text-align: left;
    font-size: 11px;
  }

  .skill-btn:hover {
    background: transparent;
  }

  .sk-ref {
    color: var(--fg);
    min-width: 0;
  }

  .sk-tags {
    display: flex;
    align-items: center;
    gap: 3px;
    flex-shrink: 0;
  }

  .tier-pill {
    font-size: 9px;
    color: var(--accent);
    border: 1px solid color-mix(in srgb, var(--accent) 45%, transparent);
    padding: 0 3px;
  }

  .src-pill {
    font-size: 9px;
    color: var(--fg-dim);
  }

  .issue-dot {
    color: var(--warn);
    font-weight: 700;
    font-size: 10px;
  }

  .sk-desc {
    font-size: 10px;
    color: var(--fg-dim);
    margin-top: 1px;
  }

  .skill-preview {
    border: 1px solid var(--border-strong);
    background: var(--bg);
    padding: 5px 6px;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .preview-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 4px;
    border-bottom: 1px solid var(--border);
    padding-bottom: 3px;
  }

  .preview-title {
    font-size: 11px;
    font-weight: 600;
    color: var(--accent);
  }

  .preview-actions {
    display: flex;
    align-items: center;
    gap: 3px;
    flex-shrink: 0;
  }

  .preview-meta {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    font-size: 10px;
    color: var(--fg-muted);
  }

  .preview-line {
    font-size: 10px;
    color: var(--fg-dim);
  }

  .preview-body,
  .tiers-raw {
    margin: 0;
    max-height: 150px;
    overflow: auto;
    font-family: var(--font-mono);
    font-size: 10px;
    line-height: 1.4;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--fg);
    border-top: 1px solid var(--border);
    padding-top: 4px;
  }

  .tiers-wrap {
    display: flex;
    flex-direction: column;
    gap: 8px;
    max-height: 220px;
    overflow-y: auto;
  }

  .tier-table-block {
    display: flex;
    flex-direction: column;
    gap: 3px;
  }

  .tier-heading {
    font-size: 10px;
    color: var(--accent);
    font-weight: 600;
  }

  .table-scroll {
    overflow-x: auto;
  }

  .tier-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 10px;
  }

  .tier-table th,
  .tier-table td {
    border: 1px solid var(--border);
    padding: 2px 4px;
    text-align: left;
    vertical-align: top;
  }

  .tier-table th {
    background: var(--bg);
    color: var(--fg-muted);
    font-weight: 600;
  }

  .icon-btn {
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-dim);
    padding: 0 3px;
    font-size: 11px;
    line-height: 1.2;
  }

  .icon-btn:hover {
    color: var(--fg);
    border-color: var(--border);
  }

  .warn-note {
    font-size: 10px;
    color: var(--warn);
  }

  .inline-err {
    border: 1px solid var(--err);
    color: var(--err);
    background: color-mix(in srgb, var(--err) 8%, transparent);
    padding: 2px 5px;
    font-size: 10px;
  }

  .muted {
    color: var(--fg-dim);
    font-size: 11px;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
</style>
