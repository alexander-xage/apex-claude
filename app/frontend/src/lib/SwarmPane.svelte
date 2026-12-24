<script lang="ts">
  import { tick } from 'svelte';
  import antigravityIcon from '../assets/icons/antigravity.svg';
  import ApexSelect, { type ApexSelectOption } from './ApexSelect.svelte';
  import { formatError, type BackendClient } from './backend';
  import { buildSwarmGraph, filterSwarmPosts } from './swarm';
  import type { ThreadsState } from './threads';
  import type {
    AgySwarmLogEntry,
    AgySwarmMember,
    AgySwarmMemberState,
    AgySwarmPost,
    AgySwarmSnapshot,
  } from './types';

  type SwarmViewTab = 'overview' | 'board' | 'members' | 'graph';

  interface Props {
    paneId: string;
    client: BackendClient;
    threads: ThreadsState;
    agySwarms?: Record<string, AgySwarmSnapshot>;
    rootThreadId?: string;
    onOpenThreadInPane: (paneId: string, threadId: string) => void;
    onSwarmSnapshot?: (snap: AgySwarmSnapshot) => void;
  }

  let {
    paneId,
    client,
    threads,
    agySwarms = {},
    rootThreadId = '',
    onOpenThreadInPane,
    onSwarmSnapshot,
  }: Props = $props();

  // --- Available swarms & active selection ---

  let availableSwarms = $derived.by((): AgySwarmSnapshot[] => {
    const list = Object.values(agySwarms).filter((s) => s.exists);
    list.sort((a, b) => {
      if (a.live !== b.live) return a.live ? -1 : 1;
      const aTime = a.createdAt ? Date.parse(a.createdAt) : 0;
      const bTime = b.createdAt ? Date.parse(b.createdAt) : 0;
      if (aTime !== bTime && Number.isFinite(aTime) && Number.isFinite(bTime)) {
        return bTime - aTime;
      }
      return b.postCount - a.postCount;
    });
    return list;
  });

  let selectedSwarmThreadId = $state('');
  let lastRootProp = $state('');
  let activeView = $state<SwarmViewTab>('board');
  let initializedViewFor = $state('');
  let refreshing = $state(false);
  let paneError = $state<string | null>(null);

  $effect(() => {
    if (rootThreadId !== lastRootProp) {
      lastRootProp = rootThreadId;
      selectedSwarmThreadId = rootThreadId;
    }
  });

  $effect(() => {
    if (rootThreadId) {
      selectedSwarmThreadId = rootThreadId;
      return;
    }
    if (selectedSwarmThreadId && agySwarms[selectedSwarmThreadId]?.exists) {
      return;
    }
    selectedSwarmThreadId = availableSwarms[0]?.threadId ?? '';
  });

  let activeSwarm = $derived<AgySwarmSnapshot | null>(
    rootThreadId
      ? (agySwarms[rootThreadId]?.exists ? agySwarms[rootThreadId] : null)
      : selectedSwarmThreadId && agySwarms[selectedSwarmThreadId]?.exists
        ? agySwarms[selectedSwarmThreadId]
        : (availableSwarms[0] ?? null),
  );

  // Choose default tab (Overview when plan exists, otherwise Board) once per swarm.
  $effect(() => {
    const snap = activeSwarm;
    if (!snap) {
      initializedViewFor = '';
      return;
    }
    if (snap.threadId !== initializedViewFor) {
      initializedViewFor = snap.threadId;
      const hasPlan = Boolean(snap.plan?.goal || (snap.plan?.threads && snap.plan.threads.length > 0));
      activeView = hasPlan ? 'overview' : 'board';
      selectedPostSeq = null;
      inspectedMemberName = '';
      memberLogEntries = [];
      memberLogError = null;
      boardQuery = '';
      boardMember = '';
      boardChannel = '';
      graphLive = true;
      replaySeq = snap.posts.reduce((m, p) => (p.seq > m ? p.seq : m), 0);
    }
  });

  let swarmSelectOptions = $derived<ApexSelectOption[]>(
    availableSwarms.map((s) => ({
      value: s.threadId,
      label: s.title || s.swarmId || s.threadId,
      detail: `${s.live ? 'LIVE · ' : ''}${s.workingCount}w · #${s.postCount}`,
    })),
  );

  async function handleRefresh(): Promise<void> {
    const tid = activeSwarm?.threadId;
    if (!tid || refreshing) return;
    refreshing = true;
    paneError = null;
    try {
      const snap = await client.getAgySwarm(tid);
      onSwarmSnapshot?.(snap);
    } catch (err) {
      paneError = formatError(err);
    } finally {
      refreshing = false;
    }
  }

  // --- Shared member lookup helpers ---

  let membersByName = $derived.by(() => {
    const map: Record<string, AgySwarmMember> = {};
    for (const m of activeSwarm?.members ?? []) {
      map[m.name] = m;
    }
    return map;
  });

  function memberModel(m: AgySwarmMember): string {
    return m.appliedModel || m.model || m.desiredModel || '';
  }

  function memberTask(m: AgySwarmMember): string {
    return m.task || activeSwarm?.plan?.tasks?.[m.name] || '';
  }

  function effectiveMemberState(m: AgySwarmMember): AgySwarmMemberState {
    return m.killed ? 'killed' : m.state;
  }

  function formatShortTime(ts?: string): string {
    if (!ts) return '';
    const d = new Date(ts);
    if (Number.isNaN(d.getTime())) return '';
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  }

  function firstLinePreview(text: string): string {
    const line = text.replace(/\s+/g, ' ').trim();
    return line.length > 110 ? `${line.slice(0, 109)}…` : line;
  }

  // --- Tab 1: Overview ---

  let overviewGroups = $derived.by(() => {
    const snap = activeSwarm;
    if (!snap) return [] as Array<{ id: string; title: string; goal: string; members: AgySwarmMember[] }>;
    const planThreads = snap.plan?.threads;
    if (planThreads && planThreads.length > 0) {
      const assigned = new Set<string>();
      const groups = planThreads.map((pt) => {
        const groupMembers: AgySwarmMember[] = [];
        for (const name of pt.tasks ?? []) {
          const m = membersByName[name];
          if (m) {
            groupMembers.push(m);
            assigned.add(m.name);
          }
        }
        return {
          id: pt.id || pt.title,
          title: pt.title || pt.id || 'Work Group',
          goal: pt.goal || '',
          members: groupMembers,
        };
      });
      const unassigned = snap.members.filter((m) => !assigned.has(m.name));
      if (unassigned.length > 0) {
        groups.push({
          id: '__unassigned',
          title: 'Other Members',
          goal: '',
          members: unassigned,
        });
      }
      return groups;
    }

    const byRole = new Map<string, AgySwarmMember[]>();
    for (const m of snap.members) {
      const role = m.role || (m.name === 'coordinator' ? 'coordinator' : 'worker');
      let list = byRole.get(role);
      if (!list) {
        list = [];
        byRole.set(role, list);
      }
      list.push(m);
    }
    return [...byRole.entries()].map(([role, members]) => ({
      id: `role:${role}`,
      title: role.charAt(0).toUpperCase() + role.slice(1),
      goal: '',
      members,
    }));
  });

  // --- Tab 2: Board ---

  let boardQuery = $state('');
  let boardMember = $state('');
  let boardChannel = $state('');
  let boardFollow = $state(true);
  let selectedPostSeq = $state<number | null>(null);
  let postsListEl = $state<HTMLDivElement | null>(null);

  let boardChannels = $derived.by(() => {
    const set = new Set<string>();
    for (const p of activeSwarm?.posts ?? []) {
      if (p.channel) set.add(p.channel);
    }
    return [...set].sort();
  });

  let channelSelectOptions = $derived<ApexSelectOption[]>([
    { value: '', label: 'All channels' },
    ...boardChannels.map((c) => ({ value: c, label: `#${c}` })),
  ]);

  let filteredPosts = $derived(
    filterSwarmPosts(activeSwarm?.posts ?? [], {
      query: boardQuery,
      member: boardMember,
      channel: boardChannel,
    }),
  );

  let selectedPost = $derived.by((): AgySwarmPost | null => {
    if (filteredPosts.length === 0) return null;
    if (selectedPostSeq !== null) {
      const found = filteredPosts.find((p) => p.seq === selectedPostSeq);
      if (found) return found;
    }
    return filteredPosts[filteredPosts.length - 1];
  });

  let lastBoardPostCount = $state(0);
  $effect(() => {
    const count = filteredPosts.length;
    if (boardFollow && count > 0 && count !== lastBoardPostCount && activeView === 'board') {
      lastBoardPostCount = count;
      selectedPostSeq = filteredPosts[count - 1].seq;
      void tick().then(() => {
        if (postsListEl) {
          postsListEl.scrollTop = postsListEl.scrollHeight;
        }
      });
    } else if (count !== lastBoardPostCount) {
      lastBoardPostCount = count;
    }
  });

  // Steer Swarm bar
  let steerTarget = $state('coordinator');
  let steerText = $state('');
  let steering = $state(false);
  let steerError = $state<string | null>(null);
  let steerInputEl = $state<HTMLInputElement | null>(null);

  let steerTargetOptions = $derived.by<ApexSelectOption[]>(() => {
    const opts: ApexSelectOption[] = [{ value: 'coordinator', label: 'Coordinator' }];
    for (const m of activeSwarm?.members ?? []) {
      if (!m.killed && m.name !== 'coordinator') {
        opts.push({ value: m.name, label: `@${m.name}` });
      }
    }
    return opts;
  });

  async function handleSteer(event: Event): Promise<void> {
    event.preventDefault();
    const tid = activeSwarm?.threadId;
    const trimmed = steerText.trim();
    if (!tid || !trimmed || steering) return;
    steering = true;
    steerError = null;
    try {
      const payload = steerTarget === 'coordinator' ? trimmed : `@${steerTarget} ${trimmed}`;
      await client.sendPrompt(tid, payload);
      steerText = '';
    } catch (err) {
      steerError = formatError(err);
    } finally {
      steering = false;
    }
  }

  function focusSteerFor(target: string): void {
    activeView = 'board';
    steerTarget = target && target !== 'coordinator' ? target : 'coordinator';
    void tick().then(() => steerInputEl?.focus());
  }

  function filterBoardFor(memberName: string): void {
    boardMember = memberName;
    activeView = 'board';
  }

  // --- Tab 3: Members + Log Inspector ---

  let memberQuery = $state('');
  let showKilledMembers = $state(false);
  let inspectedMemberName = $state('');
  let memberLogEntries = $state<AgySwarmLogEntry[]>([]);
  let memberLogLoading = $state(false);
  let memberLogError = $state<string | null>(null);

  let filteredMembers = $derived.by(() => {
    const q = memberQuery.trim().toLowerCase();
    const list = activeSwarm?.members ?? [];
    if (!q) return list;
    return list.filter((m) =>
      [m.name, m.role, memberModel(m), memberTask(m), m.workspaceMode ?? '']
        .join(' ')
        .toLowerCase()
        .includes(q),
    );
  });

  let coordinatorMembers = $derived(
    filteredMembers.filter((m) => !m.killed && (m.role === 'coordinator' || m.name === 'coordinator')),
  );
  let workingMembers = $derived(
    filteredMembers.filter(
      (m) =>
        !m.killed &&
        m.role !== 'coordinator' &&
        m.name !== 'coordinator' &&
        m.state === 'working',
    ),
  );
  let standingByMembers = $derived(
    filteredMembers.filter(
      (m) =>
        !m.killed &&
        m.role !== 'coordinator' &&
        m.name !== 'coordinator' &&
        m.state !== 'working',
    ),
  );
  let killedMembers = $derived(filteredMembers.filter((m) => m.killed));

  async function inspectMemberLog(memberName: string): Promise<void> {
    const tid = activeSwarm?.threadId;
    if (!tid) return;
    if (inspectedMemberName === memberName && !memberLogError && memberLogEntries.length > 0) {
      inspectedMemberName = '';
      memberLogEntries = [];
      return;
    }
    inspectedMemberName = memberName;
    memberLogLoading = true;
    memberLogError = null;
    memberLogEntries = [];
    try {
      const entries = await client.getAgySwarmMemberLog(tid, memberName);
      if (inspectedMemberName === memberName) {
        memberLogEntries = entries;
      }
    } catch (err) {
      if (inspectedMemberName === memberName) {
        memberLogError = formatError(err);
      }
    } finally {
      if (inspectedMemberName === memberName) {
        memberLogLoading = false;
      }
    }
  }

  // --- Tab 4: @mention Graph + Replay ---

  let graphLive = $state(true);
  let replaySeq = $state(0);

  let fullMaxSeq = $derived.by(() => {
    let max = 0;
    for (const p of activeSwarm?.posts ?? []) {
      if (p.seq > max) max = p.seq;
    }
    return max;
  });

  $effect(() => {
    if (graphLive) {
      replaySeq = fullMaxSeq;
    } else if (replaySeq > fullMaxSeq) {
      replaySeq = fullMaxSeq;
    }
  });

  let graph = $derived.by(() => {
    if (!activeSwarm) {
      return { nodes: [], edges: [], maxSeq: 0 };
    }
    return buildSwarmGraph(activeSwarm, graphLive ? undefined : replaySeq);
  });

  interface PositionedNode {
    name: string;
    role: string;
    state: AgySwarmMemberState;
    model: string;
    postCount: number;
    mentionCount: number;
    x: number;
    y: number;
  }

  const GRAPH_W = 760;
  const GRAPH_H = 440;
  const CENTER_X = GRAPH_W / 2;
  const CENTER_Y = GRAPH_H / 2;

  let positionedNodes = $derived.by<PositionedNode[]>(() => {
    const nodes = graph.nodes;
    if (nodes.length === 0) return [];
    if (nodes.length === 1) {
      return [{ ...nodes[0], x: CENTER_X, y: CENTER_Y }];
    }
    const coord = nodes.find((n) => n.name === 'coordinator' || n.role === 'coordinator');
    const others = nodes.filter((n) => n !== coord);
    const out: PositionedNode[] = [];
    if (coord) {
      out.push({ ...coord, x: CENTER_X, y: CENTER_Y });
    }
    const rx = Math.min(275, Math.max(170, others.length * 42));
    const ry = Math.min(155, Math.max(115, others.length * 24));
    others.forEach((n, idx) => {
      const angle = (2 * Math.PI * idx) / others.length - Math.PI / 2;
      out.push({
        ...n,
        x: CENTER_X + rx * Math.cos(angle),
        y: CENTER_Y + ry * Math.sin(angle),
      });
    });
    return out;
  });

  let nodePosMap = $derived.by(() => {
    const map: Record<string, PositionedNode> = {};
    for (const n of positionedNodes) {
      map[n.name] = n;
    }
    return map;
  });

  function edgePath(from: PositionedNode, to: PositionedNode): {
    d: string;
    labelX: number;
    labelY: number;
  } {
    const dx = to.x - from.x;
    const dy = to.y - from.y;
    const dist = Math.hypot(dx, dy) || 1;
    const ux = dx / dist;
    const uy = dy / dist;
    const pad = 26;
    const x1 = from.x + ux * pad;
    const y1 = from.y + uy * pad;
    const x2 = to.x - ux * pad;
    const y2 = to.y - uy * pad;
    // Slight perpendicular offset so bidirectional arrows stay separated.
    const curve = Math.min(28, dist * 0.14);
    const cx = (x1 + x2) / 2 - uy * curve;
    const cy = (y1 + y2) / 2 + ux * curve;
    const labelX = 0.25 * x1 + 0.5 * cx + 0.25 * x2;
    const labelY = 0.25 * y1 + 0.5 * cy + 0.25 * y2;
    return {
      d: `M ${x1.toFixed(1)} ${y1.toFixed(1)} Q ${cx.toFixed(1)} ${cy.toFixed(1)} ${x2.toFixed(1)} ${y2.toFixed(1)}`,
      labelX,
      labelY,
    };
  }

  function stateDotColor(state: AgySwarmMemberState): string {
    switch (state) {
      case 'working':
        return 'var(--ok)';
      case 'waiting':
        return 'var(--fg-muted)';
      case 'stopped':
        return 'var(--warn)';
      case 'killed':
        return 'var(--fg-dim)';
    }
  }

  let activeThreadTitle = $derived(
    activeSwarm ? (threads.byId[activeSwarm.threadId]?.info.title ?? activeSwarm.threadId) : '',
  );
</script>

<div class="swarm-pane" data-slot="swarm-pane" aria-label="Antigravity Swarm Board">
  <header class="swarm-header" data-slot="swarm-header">
    <div class="header-row">
      <div class="header-left">
        <span class="brand-badge" aria-hidden="true">
          <img
            src={antigravityIcon}
            alt=""
            class="brand-icon"
            width="14"
            height="14"
            draggable="false"
          />
        </span>
        <span class="header-title truncate">
          {activeSwarm ? (activeSwarm.title || 'Antigravity Swarm') : 'Antigravity Swarm'}
        </span>
        {#if activeSwarm?.live}
          <span class="live-pill">
            <span class="live-dot" aria-hidden="true"></span>
            Live
          </span>
        {/if}
        {#if activeSwarm}
          <span class="counter-group">
            <span class="counter">{activeSwarm.postCount} posts</span>
            <span class="counter-sep" aria-hidden="true">·</span>
            <span class="counter">{activeSwarm.workingCount} working</span>
            <span class="counter-sep" aria-hidden="true">·</span>
            <span class="counter">{activeSwarm.waitingCount} waiting</span>
          </span>
        {/if}
      </div>

      <div class="header-actions">
        {#if !rootThreadId && availableSwarms.length > 1}
          <ApexSelect
            bind:value={selectedSwarmThreadId}
            ariaLabel="Active Antigravity swarm"
            compact={true}
            options={swarmSelectOptions}
          />
        {/if}
        {#if activeSwarm}
          <button
            type="button"
            class="hdr-btn"
            title={`Open coordinator thread: ${activeThreadTitle}`}
            onclick={() => onOpenThreadInPane(paneId, activeSwarm.threadId)}
          >
            Open Chat
          </button>
          <button
            type="button"
            class="hdr-btn icon-btn"
            disabled={refreshing}
            title="Refresh swarm snapshot"
            aria-label="Refresh swarm snapshot"
            onclick={() => void handleRefresh()}
          >
            <svg
              class="btn-icon"
              class:spinning={refreshing}
              viewBox="0 0 16 16"
              width="13"
              height="13"
              fill="none"
              stroke="currentColor"
              stroke-width="1.5"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <path d="M13.5 8a5.5 5.5 0 1 1-1.4-3.65" />
              <path d="M13.5 2.75v2.75h-2.75" />
            </svg>
          </button>
        {/if}
      </div>
    </div>

    {#if activeSwarm}
      <div class="view-tabs" role="tablist" aria-label="Swarm views">
        <button
          type="button"
          role="tab"
          aria-selected={activeView === 'overview'}
          class="view-tab"
          class:active={activeView === 'overview'}
          onclick={() => (activeView = 'overview')}
        >
          Overview
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeView === 'board'}
          class="view-tab"
          class:active={activeView === 'board'}
          onclick={() => (activeView = 'board')}
        >
          Board
          <span class="tab-count">{activeSwarm.postCount}</span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeView === 'members'}
          class="view-tab"
          class:active={activeView === 'members'}
          onclick={() => (activeView = 'members')}
        >
          Members
          <span class="tab-count">{activeSwarm.members.length}</span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeView === 'graph'}
          class="view-tab"
          class:active={activeView === 'graph'}
          onclick={() => (activeView = 'graph')}
        >
          Graph
        </button>
      </div>
    {/if}

    {#if paneError}
      <div class="err-line" role="alert">{paneError}</div>
    {/if}
  </header>

  {#if !activeSwarm}
    <div class="empty-root">
      <div class="empty-card">
        <div class="empty-title">No swarm detected</div>
        <p class="empty-copy">
          No swarm detected on this thread yet. Run <code translate="no">/swarm &lt;task&gt;</code> in an
          Antigravity thread to start one.
        </p>
      </div>
    </div>
  {:else if activeView === 'overview'}
    <div class="tab-scroll overview-view" role="tabpanel" aria-label="Swarm Overview">
      <section class="goal-card">
        <span class="goal-card-label">Goal</span>
        <h2 class="goal-card-title">
          {activeSwarm.plan?.goal?.title || activeSwarm.title || 'Antigravity Swarm'}
        </h2>
        <p class="goal-card-line">
          {activeSwarm.plan?.goal?.line ||
            `${activeSwarm.members.length} members · ${activeSwarm.postCount} posts · ${activeSwarm.workingCount} working`}
        </p>
      </section>

      <section class="overview-section">
        <div class="section-head">
          <span class="section-title">Work Groups</span>
          <span class="section-count">{overviewGroups.length}</span>
        </div>
        <div class="groups-grid">
          {#each overviewGroups as group (group.id)}
            <article class="group-card">
              <div class="group-head">
                <span class="group-title truncate">{group.title}</span>
                <span class="section-count">{group.members.length}</span>
              </div>
              {#if group.goal}
                <p class="group-goal">{group.goal}</p>
              {/if}
              <div class="group-members">
                {#each group.members as m (m.name)}
                  {@const st = effectiveMemberState(m)}
                  {@const mod = memberModel(m)}
                  {@const tsk = memberTask(m)}
                  <div class="group-member-item">
                    <div class="group-member-row">
                      <span class="member-dot state-{st}" aria-hidden="true"></span>
                      <button
                        type="button"
                        class="member-link"
                        translate="no"
                        onclick={() => filterBoardFor(m.name)}
                      >
                        @{m.name}
                      </button>
                      <span class="state-pill compact state-{st}">{st}</span>
                      {#if mod}
                        <span class="meta model-meta truncate" title={mod} translate="no">{mod}</span>
                      {/if}
                      {#if m.lastPostSeq}
                        <span class="seq-badge push-right" translate="no">#{m.lastPostSeq}</span>
                      {/if}
                    </div>
                    {#if tsk}
                      <div class="group-member-task truncate" title={tsk}>{tsk}</div>
                    {/if}
                  </div>
                {/each}
              </div>
            </article>
          {/each}
        </div>
      </section>

      {#if activeSwarm.screenshots && activeSwarm.screenshots.length > 0}
        <section class="overview-section">
          <div class="section-head">
            <span class="section-title">Screenshot Timeline</span>
            <span class="section-count">{activeSwarm.screenshots.length}</span>
          </div>
          <div class="shots-strip">
            {#each activeSwarm.screenshots as shot (`${shot.seq}:${shot.path}`)}
              <figure class="shot-card">
                <div class="shot-media">
                  {#if shot.dataUrl}
                    <img
                      src={shot.dataUrl}
                      alt={shot.caption || shot.path}
                      class="shot-img"
                      width="280"
                      height="175"
                      loading="lazy"
                    />
                  {:else}
                    <div class="shot-placeholder" translate="no">{shot.path}</div>
                  {/if}
                </div>
                <figcaption class="shot-cap">
                  <div class="shot-meta">
                    <span class="seq-badge" translate="no">#{shot.seq}</span>
                    <span class="member-name truncate" translate="no">@{shot.agent}</span>
                    {#if shot.time}
                      <span class="meta time-meta push-right">{formatShortTime(shot.time)}</span>
                    {/if}
                  </div>
                  {#if shot.caption}
                    <div class="shot-text">{shot.caption}</div>
                  {/if}
                </figcaption>
              </figure>
            {/each}
          </div>
        </section>
      {/if}
    </div>
  {:else if activeView === 'board'}
    <div class="board-view" role="tabpanel" aria-label="Swarm Message Board">
      <div class="board-controls">
        <div class="search-wrap">
          <svg class="search-icon" viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="7" cy="7" r="4.5" />
            <path d="m10.5 10.5 3 3" />
          </svg>
          <input
            type="text"
            name="swarm-board-search"
            autocomplete="off"
            spellcheck="false"
            class="ctrl-input"
            bind:value={boardQuery}
            placeholder="Filter posts, @agent, #seq, kind…"
            aria-label="Search swarm posts"
          />
        </div>
        {#if boardChannels.length > 0}
          <ApexSelect
            bind:value={boardChannel}
            ariaLabel="Filter by channel"
            compact={true}
            options={channelSelectOptions}
          />
        {/if}
        <button
          type="button"
          class="ctrl-btn pill-toggle"
          class:selected={boardFollow}
          aria-pressed={boardFollow}
          onclick={() => (boardFollow = !boardFollow)}
        >
          <span class="follow-dot" class:on={boardFollow} aria-hidden="true"></span>
          Follow
        </button>
      </div>

      <div class="member-chips" role="group" aria-label="Filter posts by member">
        <button
          type="button"
          class="chip"
          class:selected={boardMember === ''}
          onclick={() => (boardMember = '')}
        >
          All
        </button>
        {#each activeSwarm.members as m (m.name)}
          <button
            type="button"
            class="chip"
            class:selected={boardMember === m.name}
            onclick={() => (boardMember = boardMember === m.name ? '' : m.name)}
          >
            <span class="member-dot small state-{effectiveMemberState(m)}" aria-hidden="true"></span>
            <span translate="no">@{m.name}</span>
          </button>
        {/each}
      </div>

      <div class="board-split">
        <div class="posts-list" bind:this={postsListEl} role="list" aria-label="Board posts">
          {#if filteredPosts.length === 0}
            <div class="empty-inline">No posts match the current filter.</div>
          {:else}
            {#each filteredPosts as post (post.seq)}
              {@const isSel = selectedPost?.seq === post.seq}
              <button
                type="button"
                class="post-row"
                class:selected={isSel}
                data-state={isSel ? 'selected' : 'idle'}
                onclick={() => {
                  selectedPostSeq = post.seq;
                  boardFollow = false;
                }}
              >
                <div class="post-row-top">
                  <span class="seq-badge" translate="no">#{post.seq}</span>
                  <span class="member-name truncate" translate="no">@{post.agent}</span>
                  {#if post.kind === 'brief'}
                    <span class="kind-pill">brief</span>
                  {:else if post.kind}
                    <span class="kind-pill muted">{post.kind}</span>
                  {/if}
                  {#if post.channel}
                    <span class="meta" translate="no">#{post.channel}</span>
                  {/if}
                  {#if post.time}
                    <span class="meta time-meta push-right">{formatShortTime(post.time)}</span>
                  {/if}
                </div>
                <div class="post-row-preview truncate">{firstLinePreview(post.text)}</div>
                {#if post.mentions && post.mentions.length > 0}
                  <div class="mention-row">
                    {#each post.mentions as mention (mention)}
                      <span class="mention-tag" translate="no">@{mention.replace(/^@+/, '')}</span>
                    {/each}
                  </div>
                {/if}
              </button>
            {/each}
          {/if}
        </div>

        <div class="post-detail" aria-label="Selected message">
          {#if selectedPost}
            <div class="detail-head">
              <div class="detail-head-left">
                <span class="seq-badge" translate="no">#{selectedPost.seq}</span>
                <span class="member-name" translate="no">@{selectedPost.agent}</span>
                {#if selectedPost.kind}
                  <span class="kind-pill" class:muted={selectedPost.kind !== 'brief'}>
                    {selectedPost.kind}
                  </span>
                {/if}
                {#if selectedPost.channel}
                  <span class="meta" translate="no">#{selectedPost.channel}</span>
                {/if}
                {#if selectedPost.time}
                  <span class="meta time-meta">{formatShortTime(selectedPost.time)}</span>
                {/if}
              </div>
              <button
                type="button"
                class="ctrl-btn"
                onclick={() => focusSteerFor(selectedPost.agent)}
              >
                Reply to @{selectedPost.agent}
              </button>
            </div>
            {#if selectedPost.mentions && selectedPost.mentions.length > 0}
              <div class="detail-mentions">
                <span class="meta">Mentions</span>
                {#each selectedPost.mentions as mention (mention)}
                  <span class="mention-tag" translate="no">@{mention.replace(/^@+/, '')}</span>
                {/each}
              </div>
            {/if}
            <pre class="detail-body">{selectedPost.text}</pre>
          {:else}
            <div class="empty-inline">Select a post to inspect the full message.</div>
          {/if}
        </div>
      </div>

      <form class="steer-bar" onsubmit={handleSteer}>
        <ApexSelect
          bind:value={steerTarget}
          ariaLabel="Steer target"
          compact={true}
          disabled={steering}
          options={steerTargetOptions}
        />
        <input
          bind:this={steerInputEl}
          type="text"
          name="swarm-steer-message"
          autocomplete="off"
          class="steer-input"
          bind:value={steerText}
          disabled={steering}
          placeholder={steerTarget === 'coordinator'
            ? 'Send guidance to swarm coordinator…'
            : `Message @${steerTarget} via coordinator…`}
          aria-label="Steer swarm message"
        />
        <button type="submit" class="launch-btn" disabled={steering || !steerText.trim()}>
          {steering ? 'Sending…' : 'Send'}
        </button>
      </form>
      {#if steerError}
        <div class="err-line steer-err" role="alert">{steerError}</div>
      {/if}
    </div>
  {:else if activeView === 'members'}
    <div class="members-view" role="tabpanel" aria-label="Swarm Members">
      <div class="board-controls">
        <div class="search-wrap">
          <svg class="search-icon" viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="7" cy="7" r="4.5" />
            <path d="m10.5 10.5 3 3" />
          </svg>
          <input
            type="text"
            name="swarm-member-search"
            autocomplete="off"
            spellcheck="false"
            class="ctrl-input"
            bind:value={memberQuery}
            placeholder="Search members, model, role, task…"
            aria-label="Search swarm members"
          />
        </div>
      </div>

      <div class="members-split">
        <div class="members-list">
          {#snippet memberRow(m: AgySwarmMember)}
            {@const st = effectiveMemberState(m)}
            {@const mod = memberModel(m)}
            {@const tsk = memberTask(m)}
            <article class="member-card" class:selected={inspectedMemberName === m.name}>
              <div class="member-card-top">
                <span class="member-dot state-{st}" aria-hidden="true"></span>
                <span class="member-name" translate="no">@{m.name}</span>
                <span class="state-pill state-{st}" data-state={st}>{st}</span>
                {#if mod}
                  <span class="meta model-meta truncate" title={mod} translate="no">{mod}</span>
                {/if}
                {#if m.workspaceMode}
                  <span class="ws-pill">{m.workspaceMode}</span>
                {/if}
                <span class="meta seq-meta push-right" translate="no">
                  {#if m.lastReadSeq !== undefined}read #{m.lastReadSeq}{/if}
                  {#if m.lastPostSeq !== undefined}{' · '}last #{m.lastPostSeq}{/if}
                </span>
              </div>
              {#if tsk}
                <div class="member-task">{tsk}</div>
              {/if}
              <div class="member-actions">
                <button
                  type="button"
                  class="ctrl-btn"
                  class:selected={inspectedMemberName === m.name}
                  onclick={() => void inspectMemberLog(m.name)}
                >
                  Inspect Log
                </button>
                <button type="button" class="ctrl-btn" onclick={() => filterBoardFor(m.name)}>
                  Filter Board
                </button>
                {#if !m.killed}
                  <button type="button" class="ctrl-btn" onclick={() => focusSteerFor(m.name)}>
                    @Message
                  </button>
                {/if}
              </div>
            </article>
          {/snippet}

          {#if coordinatorMembers.length > 0}
            <section class="member-group">
              <div class="section-head">
                <span class="section-title">Coordinator</span>
                <span class="section-count">{coordinatorMembers.length}</span>
              </div>
              {#each coordinatorMembers as m (m.name)}{@render memberRow(m)}{/each}
            </section>
          {/if}

          {#if workingMembers.length > 0}
            <section class="member-group">
              <div class="section-head">
                <span class="section-title">Active</span>
                <span class="section-count">{workingMembers.length}</span>
              </div>
              {#each workingMembers as m (m.name)}{@render memberRow(m)}{/each}
            </section>
          {/if}

          {#if standingByMembers.length > 0}
            <section class="member-group">
              <div class="section-head">
                <span class="section-title">Standing By</span>
                <span class="section-count">{standingByMembers.length}</span>
              </div>
              {#each standingByMembers as m (m.name)}{@render memberRow(m)}{/each}
            </section>
          {/if}

          {#if killedMembers.length > 0}
            <section class="member-group">
              <button
                type="button"
                class="section-toggle"
                aria-expanded={showKilledMembers}
                onclick={() => (showKilledMembers = !showKilledMembers)}
              >
                <span class="section-toggle-left">
                  <svg
                    class="toggle-chevron"
                    class:expanded={showKilledMembers}
                    viewBox="0 0 16 16"
                    width="11"
                    height="11"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="1.6"
                    stroke-linecap="round"
                    stroke-linejoin="round"
                    aria-hidden="true"
                  >
                    <path d="m6 4 4 4-4 4" />
                  </svg>
                  <span class="section-title">Retired</span>
                </span>
                <span class="section-count">{killedMembers.length}</span>
              </button>
              {#if showKilledMembers}
                {#each killedMembers as m (m.name)}{@render memberRow(m)}{/each}
              {/if}
            </section>
          {/if}

          {#if filteredMembers.length === 0}
            <div class="empty-inline">No members match the search query.</div>
          {/if}
        </div>

        {#if inspectedMemberName}
          <aside class="log-drawer" aria-label={`Transcript for @${inspectedMemberName}`}>
            <div class="detail-head">
              <div class="detail-head-left">
                <span class="section-title">Transcript</span>
                <span class="member-name" translate="no">@{inspectedMemberName}</span>
              </div>
              <button
                type="button"
                class="ctrl-btn"
                onclick={() => {
                  inspectedMemberName = '';
                  memberLogEntries = [];
                  memberLogError = null;
                }}
              >
                Close
              </button>
            </div>
            <div class="log-entries">
              {#if memberLogLoading}
                <div class="empty-inline">Loading transcript…</div>
              {:else if memberLogError}
                <div class="err-line" role="alert">{memberLogError}</div>
              {:else if memberLogEntries.length === 0}
                <div class="empty-inline">No transcript steps recorded yet.</div>
              {:else}
                {#each memberLogEntries as entry (entry.stepIndex)}
                  <article class="log-step">
                    <div class="log-step-head">
                      <span class="seq-badge" translate="no">#{entry.stepIndex}</span>
                      <span class="log-type">{entry.type}</span>
                      {#if entry.status}
                        <span class="kind-pill muted">{entry.status}</span>
                      {/if}
                      {#if entry.model}
                        <span class="meta model-meta truncate" translate="no">{entry.model}</span>
                      {/if}
                      {#if entry.createdAt}
                        <span class="meta time-meta push-right">{formatShortTime(entry.createdAt)}</span>
                      {/if}
                    </div>
                    {#if entry.toolNames && entry.toolNames.length > 0}
                      <div class="mention-row">
                        {#each entry.toolNames as tool (tool)}
                          <span class="tool-tag" translate="no">{tool}</span>
                        {/each}
                      </div>
                    {/if}
                    {#if entry.content}
                      <pre class="log-content">{entry.content}</pre>
                    {/if}
                  </article>
                {/each}
              {/if}
            </div>
          </aside>
        {/if}
      </div>
    </div>
  {:else}
    <div class="graph-view" role="tabpanel" aria-label="Mention Graph and Replay">
      <div class="replay-bar">
        <button
          type="button"
          class="ctrl-btn pill-toggle"
          class:selected={graphLive}
          onclick={() => {
            graphLive = true;
            replaySeq = fullMaxSeq;
          }}
        >
          <span class="follow-dot" class:on={graphLive} aria-hidden="true"></span>
          Live
        </button>
        <button
          type="button"
          class="ctrl-btn step-btn"
          disabled={fullMaxSeq === 0 || replaySeq <= 1}
          aria-label="Step back"
          onclick={() => {
            graphLive = false;
            replaySeq = Math.max(1, replaySeq - 1);
          }}
        >
          <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M10 3.5 5.5 8 10 12.5" />
          </svg>
        </button>
        <input
          type="range"
          class="replay-slider"
          min={fullMaxSeq > 0 ? 1 : 0}
          max={fullMaxSeq}
          disabled={fullMaxSeq === 0}
          value={graphLive ? fullMaxSeq : replaySeq}
          aria-label="Replay sequence position"
          oninput={(e) => {
            graphLive = false;
            replaySeq = Number((e.currentTarget as HTMLInputElement).value);
          }}
        />
        <button
          type="button"
          class="ctrl-btn step-btn"
          disabled={fullMaxSeq === 0 || replaySeq >= fullMaxSeq}
          aria-label="Step forward"
          onclick={() => {
            const next = Math.min(fullMaxSeq, replaySeq + 1);
            replaySeq = next;
            if (next >= fullMaxSeq) graphLive = true;
          }}
        >
          <svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M6 3.5 10.5 8 6 12.5" />
          </svg>
        </button>
        <span class="replay-readout" translate="no">
          {graphLive ? `Live (#${fullMaxSeq})` : `#${replaySeq} / #${fullMaxSeq}`}
        </span>
      </div>

      <div class="graph-canvas-wrap">
        {#if positionedNodes.length === 0}
          <div class="empty-inline">No members or posts to graph yet.</div>
        {:else}
          <svg
            class="swarm-graph-svg"
            viewBox={`0 0 ${GRAPH_W} ${GRAPH_H}`}
            role="img"
            aria-label="Directed mention communication graph"
          >
            <defs>
              <marker
                id="swarm-arrow"
                viewBox="0 0 10 10"
                refX="8"
                refY="5"
                markerWidth="6"
                markerHeight="6"
                orient="auto-start-reverse"
              >
                <path d="M 0 1.5 L 10 5 L 0 8.5 z" fill="var(--accent)" />
              </marker>
            </defs>

            {#each graph.edges as edge (`${edge.from}->${edge.to}`)}
              {@const fromNode = nodePosMap[edge.from]}
              {@const toNode = nodePosMap[edge.to]}
              {#if fromNode && toNode}
                {@const geom = edgePath(fromNode, toNode)}
                <g class="graph-edge">
                  <path
                    d={geom.d}
                    fill="none"
                    stroke="var(--accent)"
                    stroke-opacity="0.55"
                    stroke-width={Math.min(4, 1.2 + edge.count * 0.7)}
                    marker-end="url(#swarm-arrow)"
                  />
                  <rect
                    x={geom.labelX - 11}
                    y={geom.labelY - 8.5}
                    width="22"
                    height="17"
                    rx="8.5"
                    fill="var(--bg-elevated)"
                    stroke="var(--border)"
                    stroke-width="1"
                  />
                  <text
                    x={geom.labelX}
                    y={geom.labelY + 3.5}
                    text-anchor="middle"
                    fill="var(--fg)"
                    font-size="10"
                    font-family="var(--font-mono)"
                  >
                    {edge.count}
                  </text>
                </g>
              {/if}
            {/each}

            {#each positionedNodes as node (node.name)}
              {@const isCoord = node.name === 'coordinator' || node.role === 'coordinator'}
              <g class="graph-node" transform={`translate(${node.x.toFixed(1)}, ${node.y.toFixed(1)})`}>
                <circle
                  r={isCoord ? 25 : 20}
                  fill="var(--bg-elevated)"
                  stroke={stateDotColor(node.state)}
                  stroke-width={isCoord ? 2.25 : 1.75}
                />
                <circle
                  cx={isCoord ? 17 : 14}
                  cy={isCoord ? -17 : -14}
                  r="4"
                  fill={stateDotColor(node.state)}
                />
                <text
                  y="3.5"
                  text-anchor="middle"
                  fill="var(--fg)"
                  font-size="10"
                  font-weight="600"
                  font-family="var(--font-mono)"
                >
                  {node.postCount}p
                </text>
                <text
                  y={isCoord ? 40 : 35}
                  text-anchor="middle"
                  fill="var(--fg)"
                  font-size="11.5"
                  font-weight={isCoord ? '600' : '500'}
                >
                  @{node.name}
                </text>
              </g>
            {/each}
          </svg>
        {/if}
      </div>
    </div>
  {/if}
</div>

<style>
  .swarm-pane {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 13px;
  }

  .swarm-header {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 9px 14px 0;
    background: var(--bg-elevated);
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    flex-shrink: 0;
    min-width: 0;
  }

  .header-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
    padding-bottom: 6px;
    min-width: 0;
  }

  .header-left,
  .header-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .header-left {
    flex: 1 1 auto;
    overflow: hidden;
  }

  .header-actions {
    flex-shrink: 0;
    flex-wrap: wrap;
  }

  .brand-badge {
    width: 24px;
    height: 24px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }

  .brand-icon {
    display: block;
    object-fit: contain;
    flex-shrink: 0;
  }

  .header-title {
    font-size: 13.5px;
    font-weight: 600;
    color: var(--fg);
    min-width: 0;
  }

  .live-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: 10.5px;
    font-weight: 600;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    flex-shrink: 0;
  }

  .live-dot {
    width: 6px;
    height: 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--ok);
    animation: swarm-pulse 1.8s var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)) infinite;
  }

  @keyframes swarm-pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.4;
    }
  }

  .counter-group {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    flex-shrink: 0;
  }

  .counter {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-muted);
    font-variant-numeric: tabular-nums;
    flex-shrink: 0;
  }

  .counter-sep {
    color: var(--fg-dim);
    opacity: 0.65;
    flex-shrink: 0;
  }

  .hdr-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    padding: 4px 10px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .hdr-btn.icon-btn {
    width: 28px;
    height: 28px;
    padding: 0;
    background: transparent;
    border-color: transparent;
  }

  .hdr-btn:hover:not(:disabled) {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .hdr-btn:disabled {
    opacity: 0.45;
    cursor: default;
  }

  .btn-icon {
    flex-shrink: 0;
  }

  .btn-icon.spinning {
    animation: swarm-spin 0.9s linear infinite;
  }

  @keyframes swarm-spin {
    from {
      transform: rotate(0deg);
    }
    to {
      transform: rotate(360deg);
    }
  }

  .view-tabs {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .view-tab {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 6px 10px;
    font-size: 12px;
    font-weight: 500;
    background: transparent;
    color: var(--fg-muted);
    border: none;
    border-bottom: 2px solid transparent;
    border-radius: var(--radius-xs, 4px) var(--radius-xs, 4px) 0 0;
    cursor: pointer;
    touch-action: manipulation;
    transition:
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .view-tab:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .view-tab.active {
    color: var(--fg);
    border-bottom-color: var(--accent);
    font-weight: 600;
  }

  .tab-count {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 0 6px;
    border-radius: var(--radius-pill, 999px);
    font-variant-numeric: tabular-nums;
  }

  .view-tab.active .tab-count {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .ctrl-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    padding: 4px 10px;
    font-size: 11.5px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .ctrl-btn.pill-toggle {
    border-radius: var(--radius-pill, 999px);
    padding: 4px 11px;
  }

  .ctrl-btn.step-btn {
    width: 28px;
    height: 28px;
    padding: 0;
  }

  .ctrl-btn:hover:not(:disabled) {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .ctrl-btn.selected {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 35%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .ctrl-btn:disabled {
    opacity: 0.4;
    cursor: default;
  }

  .follow-dot {
    width: 6px;
    height: 6px;
    border-radius: var(--radius-pill, 999px);
    background: var(--fg-dim);
  }

  .follow-dot.on {
    background: var(--accent);
  }

  .search-wrap {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 7px;
    padding: 3px 9px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg);
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .search-wrap:focus-within {
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .search-icon {
    color: var(--fg-dim);
    flex-shrink: 0;
  }

  .ctrl-input {
    flex: 1;
    min-width: 0;
    padding: 2px 0;
    font: inherit;
    font-size: 12px;
    color: var(--fg);
    background: transparent;
    border: none;
  }

  .ctrl-input:focus,
  .ctrl-input:focus-visible {
    outline: 2px solid transparent;
    border-color: transparent;
    background: transparent;
    box-shadow: none;
  }

  .steer-input {
    flex: 1;
    min-width: 0;
    padding: 6px 10px;
    font: inherit;
    font-size: 12.5px;
    color: var(--fg);
    background: var(--bg);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    transition:
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .steer-input:focus-visible {
    outline: 2px solid transparent;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .launch-btn {
    padding: 6px 14px;
    font-size: 12px;
    font-weight: 600;
    border-radius: var(--radius-sm, 6px);
    color: var(--accent-fg, #fff);
    background: var(--accent);
    border: 1px solid transparent;
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .launch-btn:hover:not(:disabled) {
    opacity: 0.9;
  }

  .launch-btn:disabled {
    opacity: 0.4;
    cursor: default;
  }

  .hdr-btn:focus-visible,
  .view-tab:focus-visible,
  .ctrl-btn:focus-visible,
  .launch-btn:focus-visible,
  .chip:focus-visible,
  .post-row:focus-visible,
  .member-link:focus-visible,
  .section-toggle:focus-visible,
  .replay-slider:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: -1px;
  }

  .err-line {
    font-size: 12px;
    color: var(--err);
    padding: 6px 10px;
    border-radius: var(--radius-sm, 6px);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    margin-bottom: 6px;
  }

  .steer-err {
    margin: 0 12px 8px;
  }

  .empty-root {
    flex: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 28px;
  }

  .empty-card {
    max-width: 460px;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    padding: 24px 26px;
    text-align: center;
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .empty-title {
    font-size: 14.5px;
    font-weight: 600;
    margin-bottom: 8px;
    text-wrap: balance;
  }

  .empty-copy {
    margin: 0;
    font-size: 12.5px;
    color: var(--fg-muted);
    line-height: 1.55;
    text-wrap: pretty;
  }

  .empty-copy code {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    padding: 1px 6px;
    border-radius: var(--radius-xs, 4px);
  }

  .empty-inline {
    padding: 20px 16px;
    font-size: 12.5px;
    color: var(--fg-dim);
    text-align: center;
  }

  /* Overview Tab */
  .tab-scroll {
    flex: 1;
    min-height: 0;
    min-width: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 16px 18px;
    display: flex;
    flex-direction: column;
    gap: 20px;
  }

  .goal-card {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    padding: 16px 18px;
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .goal-card-label {
    display: inline-block;
    font-size: 10.5px;
    font-weight: 600;
    letter-spacing: 0.03em;
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    margin-bottom: 8px;
  }

  .goal-card-title {
    margin: 0 0 6px;
    font-size: 16px;
    font-weight: 600;
    color: var(--fg);
    text-wrap: balance;
  }

  .goal-card-line {
    margin: 0;
    font-size: 13px;
    color: var(--fg-muted);
    line-height: 1.55;
    text-wrap: pretty;
  }

  .overview-section {
    display: flex;
    flex-direction: column;
    gap: 10px;
    min-width: 0;
  }

  .section-head,
  .section-toggle {
    display: flex;
    align-items: center;
    justify-content: space-between;
    border: none;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    padding: 0 0 6px;
    background: transparent;
    width: 100%;
    text-align: left;
  }

  .section-toggle {
    cursor: pointer;
    touch-action: manipulation;
  }

  .section-toggle-left {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }

  .toggle-chevron {
    color: var(--fg-dim);
    transition: transform var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .toggle-chevron.expanded {
    transform: rotate(90deg);
  }

  .section-title {
    font-size: 12px;
    font-weight: 600;
    color: var(--fg-muted);
  }

  .section-count {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-dim);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    font-variant-numeric: tabular-nums;
  }

  .groups-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
    gap: 12px;
  }

  .group-card {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    padding: 14px;
    display: flex;
    flex-direction: column;
    gap: 10px;
    min-width: 0;
  }

  .group-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    min-width: 0;
  }

  .group-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--fg);
    min-width: 0;
  }

  .group-goal {
    margin: 0;
    font-size: 12px;
    color: var(--fg-muted);
    line-height: 1.45;
  }

  .group-members {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .group-member-item {
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding: 6px 8px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    min-width: 0;
  }

  .group-member-row {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .group-member-task {
    font-size: 11.5px;
    color: var(--fg-muted);
    padding-left: 13px;
    line-height: 1.4;
  }

  .member-link {
    background: transparent;
    border: none;
    padding: 0;
    color: var(--accent);
    font-family: var(--font-mono);
    font-size: 12px;
    font-weight: 600;
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
  }

  .member-link:hover {
    text-decoration: underline;
  }

  /* Refined Screenshot Timeline Strip */
  .shots-strip {
    display: flex;
    gap: 12px;
    overflow-x: auto;
    overscroll-behavior: contain;
    padding-bottom: 4px;
  }

  .shot-card {
    margin: 0;
    flex: 0 0 264px;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    padding: 8px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .shot-card:hover {
    border-color: var(--border);
  }

  .shot-media {
    border-radius: var(--radius-md, 8px);
    overflow: hidden;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-code);
  }

  .shot-img {
    display: block;
    width: 100%;
    height: 154px;
    object-fit: cover;
    background: var(--bg-code);
  }

  .shot-placeholder {
    height: 124px;
    padding: 10px;
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--fg-dim);
    background: var(--bg-code);
    word-break: break-all;
  }

  .shot-cap {
    padding: 0 2px 2px;
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 0;
  }

  .shot-meta {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .shot-text {
    font-size: 12px;
    color: var(--fg-muted);
    line-height: 1.4;
  }

  /* Board View */
  .board-view,
  .members-view,
  .graph-view {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }

  .board-controls {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 8px 14px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    flex-shrink: 0;
  }

  .member-chips {
    display: flex;
    align-items: center;
    gap: 5px;
    padding: 7px 14px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    overflow-x: auto;
    overscroll-behavior: contain;
    flex-shrink: 0;
  }

  .chip {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 10px;
    font-size: 11.5px;
    font-weight: 500;
    border-radius: var(--radius-pill, 999px);
    background: var(--bg-elevated);
    color: var(--fg-muted);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .chip:hover {
    color: var(--fg);
    background: var(--bg-hover);
  }

  .chip.selected {
    color: var(--accent);
    border-color: color-mix(in srgb, var(--accent) 35%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .board-split {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: grid;
    grid-template-columns: minmax(250px, 40%) minmax(0, 1fr);
    overflow: hidden;
  }

  .posts-list {
    overflow-y: auto;
    overscroll-behavior: contain;
    border-right: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    display: flex;
    flex-direction: column;
    padding: 6px;
    gap: 4px;
    min-width: 0;
  }

  .post-row {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 9px 11px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg);
    text-align: left;
    cursor: pointer;
    min-width: 0;
    touch-action: manipulation;
    transition:
      background-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1)),
      border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .post-row:hover {
    background: var(--bg-hover);
  }

  .post-row.selected {
    background: var(--bg-surface, var(--bg-elevated));
    border-color: color-mix(in srgb, var(--accent) 32%, var(--border-subtle, var(--border)));
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .post-row-top {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .post-row-preview {
    font-size: 12.5px;
    color: var(--fg-muted);
    line-height: 1.4;
  }

  .mention-row {
    display: flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
    margin-top: 2px;
  }

  .mention-tag,
  .tool-tag {
    font-family: var(--font-mono);
    font-size: 10.5px;
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .tool-tag {
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .post-detail {
    display: flex;
    flex-direction: column;
    min-height: 0;
    min-width: 0;
    overflow: hidden;
    background: var(--bg);
  }

  .detail-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    padding: 10px 14px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    flex-shrink: 0;
    min-width: 0;
  }

  .detail-head-left {
    display: flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
    flex-wrap: wrap;
  }

  .detail-mentions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
    padding: 7px 14px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    flex-shrink: 0;
  }

  .detail-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    margin: 0;
    padding: 16px 18px;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', system-ui, sans-serif);
    font-size: 13px;
    line-height: 1.62;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--fg);
  }

  .steer-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 9px 14px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    flex-shrink: 0;
  }

  /* Members View */
  .members-split {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    overflow: hidden;
  }

  .members-list {
    flex: 1;
    min-width: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 14px 16px;
    display: flex;
    flex-direction: column;
    gap: 18px;
  }

  .member-group {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .member-card {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-elevated);
    padding: 12px 14px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, cubic-bezier(0.22, 1, 0.36, 1));
  }

  .member-card.selected {
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    box-shadow: var(--shadow-sm, 0 2px 8px rgba(0, 0, 0, 0.2));
  }

  .member-card-top {
    display: flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
    flex-wrap: wrap;
  }

  .member-task {
    font-size: 12.5px;
    color: var(--fg-muted);
    line-height: 1.5;
  }

  .member-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .log-drawer {
    width: min(44%, 460px);
    min-width: 280px;
    border-left: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    display: flex;
    flex-direction: column;
    background: var(--bg);
    min-height: 0;
  }

  .log-entries {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .log-step {
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg-elevated);
    padding: 9px 11px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .log-step-head {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
  }

  .log-type {
    font-size: 12px;
    font-weight: 600;
    color: var(--fg);
  }

  .log-content {
    margin: 0;
    font-family: var(--font-mono);
    font-size: 11.5px;
    line-height: 1.5;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--fg-muted);
    background: var(--bg-code);
    padding: 8px 10px;
    border-radius: var(--radius-sm, 6px);
    max-height: 220px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  /* Graph View */
  .replay-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 8px 14px;
    border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    flex-shrink: 0;
  }

  .replay-slider {
    flex: 1;
    min-width: 120px;
    accent-color: var(--accent);
  }

  .replay-readout {
    font-family: var(--font-mono);
    font-size: 11.5px;
    color: var(--fg-muted);
    font-variant-numeric: tabular-nums;
    min-width: 88px;
    text-align: right;
    flex-shrink: 0;
  }

  .graph-canvas-wrap {
    flex: 1;
    min-height: 0;
    min-width: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 16px;
    overflow: auto;
    overscroll-behavior: contain;
    background-image: radial-gradient(
      color-mix(in srgb, var(--fg-dim) 22%, transparent) 1px,
      transparent 1px
    );
    background-size: 20px 20px;
  }

  .swarm-graph-svg {
    width: 100%;
    height: 100%;
    max-width: 860px;
    max-height: 520px;
  }

  /* Shared Micro-Elements */
  .seq-badge {
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-weight: 600;
    color: var(--accent);
    font-variant-numeric: tabular-nums;
    flex-shrink: 0;
  }

  .member-name {
    font-family: var(--font-mono);
    font-size: 12px;
    font-weight: 600;
    color: var(--fg);
    min-width: 0;
    flex-shrink: 0;
  }

  .kind-pill,
  .ws-pill,
  .state-pill {
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 8px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .state-pill.compact {
    font-size: 10px;
    padding: 0 6px;
  }

  .kind-pill {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .kind-pill.muted,
  .ws-pill {
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .state-pill.state-working {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
  }

  .state-pill.state-waiting {
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
  }

  .state-pill.state-stopped {
    color: var(--warn);
    background: var(--warn-soft, color-mix(in srgb, var(--warn) 12%, transparent));
  }

  .state-pill.state-killed {
    color: var(--fg-dim);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .member-dot {
    width: 7px;
    height: 7px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .member-dot.small {
    width: 6px;
    height: 6px;
  }

  .member-dot.state-working {
    background: var(--ok);
  }

  .member-dot.state-waiting {
    background: var(--fg-muted);
  }

  .member-dot.state-stopped {
    background: var(--warn);
  }

  .member-dot.state-killed {
    background: var(--fg-dim);
  }

  .meta {
    color: var(--fg-dim);
    font-size: 11px;
    flex-shrink: 0;
  }

  .model-meta {
    font-family: var(--font-mono);
    font-size: 10.5px;
    min-width: 0;
    flex-shrink: 1;
  }

  .time-meta,
  .seq-meta {
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    font-size: 10.5px;
  }

  .push-right {
    margin-left: auto;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (max-width: 760px) {
    .board-split {
      grid-template-columns: 1fr;
      grid-template-rows: 45% 55%;
    }
    .posts-list {
      border-right: none;
      border-bottom: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    }
    .members-split {
      flex-direction: column;
    }
    .log-drawer {
      width: 100%;
      max-height: 45%;
      border-left: none;
      border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .live-dot,
    .btn-icon.spinning {
      animation: none;
    }

    .hdr-btn,
    .view-tab,
    .ctrl-btn,
    .search-wrap,
    .steer-input,
    .launch-btn,
    .toggle-chevron,
    .shot-card,
    .chip,
    .post-row,
    .member-card {
      transition: none;
    }
  }
</style>
