<script lang="ts">
  import { tick } from 'svelte';
  import antigravityIcon from '../assets/icons/antigravity.svg';
  import claudeIcon from '../assets/icons/claude.svg';
  import codexIcon from '../assets/icons/codex.svg';
  import ApexSelect, { type ApexSelectOption } from './ApexSelect.svelte';
  import { isApexAgentSkill } from './apex';
  import { formatError, harnessBadge, type BackendClient } from './backend';
  import { shouldSubmitPrompt } from './commands';
  import { buildAgySwarmCommand, isSwarmBoardCommand } from './swarm';
  import { copyText, openContextMenu } from './contextMenu';
  import { findSpatialNeighbor, listFocusableElements } from './tuiNav';
  import { createPTTController, type PTTController, type PTTStateSnapshot } from './voice';
  import {
    defaultEffortForHarness,
    defaultModelForAccount,
    effortsForAccountModel,
    modelsForAccount,
    providerAccountOptions,
    splitModelAndEffort,
    type EffortLevel,
  } from './models';
  import type { ThreadsState } from './threads';
  import type {
    ACPUIPrefs,
    AddWorkspaceRequest,
    AgentInfo,
    ModelRepositorySnapshot,
    ProjectDefaultsConfig,
    QuickLaunchOptions,
    SkillSummary,
    VoiceStatus,
    Workspace,
  } from './types';

  interface Props {
    paneId: string;
    focused?: boolean;
    client?: BackendClient;
    workspaces: Workspace[];
    activeWorkspaceId: string;
    threads: ThreadsState;
    agents: AgentInfo[];
    defaultHarness?: string;
    acpPrefs?: Record<string, ACPUIPrefs>;
    modelRepo?: ModelRepositorySnapshot | null;
    voiceStatus?: VoiceStatus | null;
    onSelectWorkspace: (id: string) => void;
    onAddWorkspace?: (req: AddWorkspaceRequest) => Promise<boolean>;
    onOpenOnboarding?: () => void;
    onOpenSettings?: () => void;
    onOpenVoiceSettings?: () => void;
    onOpenEnv?: (workspaceId?: string) => void;
    onOpenFilesInPane?: (paneId: string, rootPath: string) => void;
    onOpenVault?: (paneId: string) => void;
    onOpenBrowser?: (paneId: string, url?: string) => void;
    onOpenThreadInPane: (paneId: string, threadId: string) => void;
    onQuickLaunchInPane: (paneId: string, opts: QuickLaunchOptions) => Promise<void>;
    onArchiveThread?: (threadId: string) => Promise<void>;
    onCloseThread?: (threadId: string) => Promise<void>;
  }

  let {
    paneId,
    focused = false,
    client,
    workspaces,
    activeWorkspaceId,
    threads,
    agents,
    defaultHarness = '',
    acpPrefs,
    modelRepo = null,
    voiceStatus = null,
    onSelectWorkspace,
    onAddWorkspace,
    onOpenOnboarding,
    onOpenSettings,
    onOpenVoiceSettings,
    onOpenEnv,
    onOpenFilesInPane,
    onOpenVault,
    onOpenBrowser,
    onOpenThreadInPane,
    onQuickLaunchInPane,
    onArchiveThread,
    onCloseThread,
  }: Props = $props();

  let launcherEl = $state<HTMLDivElement | null>(null);
  let promptEl = $state<HTMLTextAreaElement | null>(null);
  let promptText = $state('');
  let launchMode = $state<'workspace' | 'scratch'>('workspace');
  let selectedWorkspaceId = $state('');
  let selectedHarness = $state('agy');
  let selectedAccountId = $state('');
  let selectedModel = $state('');
  let selectedEffort = $state<EffortLevel>('');
  let ultracodeEnabled = $state(false);
  let swarmEnabled = $state(false);
  let launching = $state(false);
  let launchError = $state<string | null>(null);

  // Push-to-talk local Voice Mode state (100% local whisper.cpp)
  let pttSnapshot = $state<PTTStateSnapshot>({
    state: 'idle',
    level: 0,
    durationMs: 0,
    previewText: '',
    error: null,
  });
  let voiceError = $state<string | null>(null);
  let pttController: PTTController | null = null;
  let manualMicHeld = false;

  function insertVoiceTranscript(text: string): void {
    const clean = text.trim();
    if (!clean) return;
    if (promptText.trim().length === 0) {
      promptText = clean;
    } else {
      const sep = /\s$/.test(promptText) ? '' : ' ';
      promptText = `${promptText}${sep}${clean}`;
    }
    voiceError = null;
    void tick().then(() => {
      promptEl?.focus();
    });
    if (voiceStatus?.config.autoSend) {
      void submitLaunch();
    }
  }

  $effect(() => {
    if (!client) return;
    const ctrl = createPTTController({
      getHoldDelayMs: () => voiceStatus?.config.holdDelayMs ?? 300,
      isLivePreviewEnabled: () => voiceStatus?.config.livePreview ?? true,
      getContext: () => ({
        voiceEnabled: voiceStatus?.config.enabled ?? true,
        modalOpen:
          wsMenuOpen ||
          (typeof document !== 'undefined' &&
            Boolean(document.querySelector('[aria-modal="true"]'))),
        composerElement: promptEl ?? null,
        composerValue: promptText,
      }),
      transcribe: async (req) => {
        const res = await client.transcribeAudio({
          audioBase64: req.audioBase64,
          isPreview: req.isPreview,
          language: voiceStatus?.config.language || 'en',
        });
        return { text: res.text };
      },
      onStateChange: (snap) => {
        pttSnapshot = snap;
        if (snap.state === 'recording') {
          voiceError = null;
        }
      },
      onClearEmptySpace: () => {
        if (promptText.trim() === '') {
          promptText = '';
        }
      },
      onFinalTranscript: (text) => {
        insertVoiceTranscript(text);
      },
      onError: (msg) => {
        voiceError = msg;
      },
    });
    pttController = ctrl;
    return () => {
      ctrl.destroy();
      if (pttController === ctrl) {
        pttController = null;
      }
    };
  });

  function formatVoiceDuration(ms: number): string {
    const totalSec = Math.max(0, Math.floor(ms / 1000));
    const min = Math.floor(totalSec / 60);
    const sec = totalSec % 60;
    return `${min}:${String(sec).padStart(2, '0')}`;
  }

  function handleLauncherWindowKeydown(event: KeyboardEvent): void {
    if (!focused || !pttController) return;
    if (event.key === 'Escape' && (pttSnapshot.state === 'recording' || pttSnapshot.state === 'holding')) {
      event.preventDefault();
      event.stopPropagation();
      pttController.cancel();
      return;
    }
    pttController.handleKeyDown(event);
  }

  function handleLauncherWindowKeyup(event: KeyboardEvent): void {
    if (!focused || !pttController) return;
    pttController.handleKeyUp(event);
  }

  function handleMicPointerDown(event: PointerEvent): void {
    if (event.button !== 0 || !pttController) return;
    event.preventDefault();
    manualMicHeld = true;
    voiceError = null;
    void pttController.startManualRecording();
  }

  function handleMicPointerUp(): void {
    if (!manualMicHeld || !pttController) return;
    manualMicHeld = false;
    void pttController.stopAndTranscribe();
  }

  // Pre-launch Apex skills loaded directly from the selected repository before ACP starts.
  let repoSkills = $state<SkillSummary[]>([]);
  let selectedSkills = $state<string[]>([]);
  let skillsSeq = 0;

  // Per-repo static config defaults (`.apex/config.json` / `apex.config.json`)
  let repoConfigDefaults = $state<ProjectDefaultsConfig | null>(null);
  let userOverrodeHarness = $state(false);
  let userOverrodeModel = $state(false);
  let userOverrodeEffort = $state(false);
  let repoCfgSeq = 0;

  // Owned "+ New" workspace dropdown menu state
  let wsMenuOpen = $state(false);
  let wsMenuView = $state<'menu' | 'path' | 'clone'>('menu');
  let wsMenuActiveIdx = $state(0);
  let wsMenuRootEl = $state<HTMLDivElement | null>(null);
  let wsMenuTriggerEl = $state<HTMLButtonElement | null>(null);
  let newWsName = $state('');
  let newWsRoots = $state('');
  let cloneUrl = $state('');
  let cloneParentDir = $state('');
  let cloneName = $state('');
  let wsCreatorBusy = $state(false);
  let wsCreatorError = $state<string | null>(null);

  // Interactive "/" in-tab slash menu state
  let slashMenuDismissed = $state(false);
  let slashActiveIdx = $state(0);

  let selectedWorkspace = $derived(
    workspaces.find((w) => w.id === selectedWorkspaceId) ?? null,
  );
  let selectedRepoRoot = $derived(
    launchMode === 'workspace'
      ? (selectedWorkspace?.repos[0]?.path ?? selectedWorkspace?.roots[0] ?? '')
      : '',
  );

  // Auto-focus prompt when New Tab mounts or becomes active.
  let wasFocused = false;
  $effect(() => {
    const nowFocused = focused;
    if (nowFocused && promptEl && !wsMenuOpen) {
      const active = document.activeElement;
      const focusLost = !active || active === document.body || active === document.documentElement;
      const justActivated = !wasFocused && !(launcherEl && active && launcherEl.contains(active));
      if (focusLost || justActivated) {
        promptEl.focus();
      }
    }
    wasFocused = nowFocused;
  });

  // Sync selected workspace from activeWorkspaceId.
  $effect(() => {
    if (activeWorkspaceId && workspaces.some((w) => w.id === activeWorkspaceId)) {
      selectedWorkspaceId = activeWorkspaceId;
    } else if (!workspaces.some((w) => w.id === selectedWorkspaceId)) {
      selectedWorkspaceId = workspaces[0]?.id ?? '';
    }
  });

  // Sync default harness.
  $effect(() => {
    if (defaultHarness && agents.some((a) => a.id === defaultHarness)) {
      selectedHarness = defaultHarness;
    } else if (agents.length > 0 && !agents.some((a) => a.id === selectedHarness)) {
      selectedHarness = agents[0].id;
    }
  });

  // Load repository Apex skills and static project config defaults whenever selectedRepoRoot changes.
  $effect(() => {
    const repoRoot = selectedRepoRoot;
    userOverrodeHarness = false;
    userOverrodeModel = false;
    userOverrodeEffort = false;
    if (!client || !repoRoot) {
      repoSkills = [];
      selectedSkills = [];
      repoConfigDefaults = null;
      return;
    }
    const seq = ++skillsSeq;
    void client
      .listSkills(repoRoot, '', 0)
      .then((res) => {
        if (seq !== skillsSeq) return;
        repoSkills = (res.skills ?? []).filter(isApexAgentSkill);
        selectedSkills = selectedSkills.filter((name) =>
          repoSkills.some((s) => s.name === name),
        );
      })
      .catch(() => {
        if (seq !== skillsSeq) return;
        repoSkills = [];
      });

    const cfgSeq = ++repoCfgSeq;
    void client
      .getProjectConfig(repoRoot)
      .then((snap) => {
        if (cfgSeq !== repoCfgSeq) return;
        const defs = snap.exists && snap.config?.defaults ? snap.config.defaults : null;
        repoConfigDefaults =
          defs && (defs.harness || defs.model || defs.effort) ? defs : null;
      })
      .catch(() => {
        if (cfgSeq !== repoCfgSeq) return;
        repoConfigDefaults = null;
      });
  });

  // Close workspace dropdown when clicking outside.
  $effect(() => {
    if (!wsMenuOpen) return;
    const onPointerDown = (e: PointerEvent): void => {
      if (wsMenuRootEl && e.target instanceof Node && wsMenuRootEl.contains(e.target)) return;
      wsMenuOpen = false;
      wsMenuView = 'menu';
    };
    window.addEventListener('pointerdown', onPointerDown, true);
    return () => window.removeEventListener('pointerdown', onPointerDown, true);
  });

  let providerEntries = $derived(providerAccountOptions(agents, modelRepo));

  $effect(() => {
    const entries = providerEntries;
    if (entries.length === 0) return;
    const exact = entries.find(
      (e) => e.harnessId === selectedHarness && e.accountId === selectedAccountId,
    );
    if (exact) return;
    const sameHarness = entries.find((e) => e.harnessId === selectedHarness);
    if (sameHarness) {
      selectedAccountId = sameHarness.accountId;
    }
  });

  let modelOptions = $derived.by(() => {
    const base = [...modelsForAccount(selectedHarness, selectedAccountId, modelRepo)];
    const configured = acpPrefs?.[selectedHarness]?.defaultModel?.trim();
    if (configured && !base.some((m) => m.value === configured)) {
      base.unshift({ value: configured, label: configured });
    }
    const repoModel = repoConfigDefaults?.model?.trim();
    if (repoModel && !base.some((m) => m.value === repoModel)) {
      base.unshift({ value: repoModel, label: repoModel });
    }
    return base;
  });
  let effortOptions = $derived(
    effortsForAccountModel(selectedHarness, selectedAccountId, selectedModel, modelRepo),
  );

  let modelSelectOptions = $derived<ApexSelectOption[]>(
    modelOptions.length > 0
      ? modelOptions.map((m) => ({ value: m.value, label: m.label }))
      : [{ value: '', label: 'Discovering models…', disabled: true }],
  );
  let effortSelectOptions = $derived<ApexSelectOption[]>(
    effortOptions.map((ef) => ({ value: ef.value, label: ef.label })),
  );

  let lastAppliedHarness = $state('');
  let lastAppliedPrefSig = $state('');

  let repoDefaultsMatchHarness = $derived.by(() => {
    const defs = repoConfigDefaults;
    if (!defs) return false;
    return !defs.harness || selectedHarness === defs.harness;
  });

  // Apply per-repo static config defaults if user has not explicitly overridden them.
  $effect(() => {
    const defs = repoConfigDefaults;
    if (!defs) return;
    if (defs.harness && !userOverrodeHarness && agents.some((a) => a.id === defs.harness)) {
      selectedHarness = defs.harness;
    }
    if (defs.model && !userOverrodeModel && (!defs.harness || selectedHarness === defs.harness)) {
      selectedModel = defs.model;
    }
    if (defs.effort && !userOverrodeEffort && (!defs.harness || selectedHarness === defs.harness)) {
      selectedEffort = defs.effort as EffortLevel;
    }
  });

  let repoConfigActive = $derived.by(() => {
    const defs = repoConfigDefaults;
    if (!defs || launchMode !== 'workspace') return false;
    return Boolean(
      (defs.harness && selectedHarness === defs.harness) ||
        (repoDefaultsMatchHarness && defs.model && selectedModel === defs.model) ||
        (repoDefaultsMatchHarness && defs.effort && selectedEffort === defs.effort),
    );
  });

  $effect(() => {
    const defModel =
      (!userOverrodeModel && repoDefaultsMatchHarness && repoConfigDefaults?.model?.trim()) ||
      defaultModelForAccount(selectedHarness, selectedAccountId, acpPrefs, modelRepo);
    const defEffort =
      ((!userOverrodeEffort && repoDefaultsMatchHarness && repoConfigDefaults?.effort?.trim()) as EffortLevel) ||
      defaultEffortForHarness(selectedHarness, acpPrefs, defModel, modelRepo);
    const defUltra = selectedHarness === 'claude' && Boolean(acpPrefs?.claude?.ultracode);
    if (selectedHarness !== 'agy' && swarmEnabled) {
      swarmEnabled = false;
    }
    const sig = `${selectedHarness}:${selectedAccountId}:${defModel}:${defEffort}:${defUltra}`;
    if (selectedHarness !== lastAppliedHarness || sig !== lastAppliedPrefSig) {
      lastAppliedHarness = selectedHarness;
      lastAppliedPrefSig = sig;
      selectedModel = defModel;
      selectedEffort = defEffort;
      ultracodeEnabled = defUltra;
      return;
    }
    if (modelOptions.length > 0 && !modelOptions.some((m) => m.value === selectedModel)) {
      selectedModel = defModel;
    }
    if (!effortOptions.some((e) => e.value === selectedEffort)) {
      selectedEffort = defEffort;
    }
  });

  let workspaceNameById = $derived.by(() => {
    const map: Record<string, string> = {};
    for (const w of workspaces) map[w.id] = w.name;
    return map;
  });

  let orderedThreads = $derived(
    threads.order
      .map((id) => threads.byId[id])
      .filter((r): r is NonNullable<typeof r> => Boolean(r) && !r.info.archived),
  );

  interface ThreadProjectGroup {
    key: string;
    workspaceId: string;
    label: string;
    scratch: boolean;
    threads: typeof orderedThreads;
  }

  let collapsedThreadGroups = $state<Record<string, boolean>>({});

  let groupedThreads = $derived.by<ThreadProjectGroup[]>(() => {
    if (orderedThreads.length === 0) return [];
    const byWorkspace = new Map<string, typeof orderedThreads>();
    const scratchList: typeof orderedThreads = [];

    for (const rec of orderedThreads) {
      if (rec.info.scratch || !rec.info.workspaceId) {
        scratchList.push(rec);
      } else {
        const arr = byWorkspace.get(rec.info.workspaceId);
        if (arr) {
          arr.push(rec);
        } else {
          byWorkspace.set(rec.info.workspaceId, [rec]);
        }
      }
    }

    const groups: ThreadProjectGroup[] = [];
    const emitted = new Set<string>();

    for (const ws of workspaces) {
      const list = byWorkspace.get(ws.id);
      if (list && list.length > 0) {
        groups.push({
          key: `ws:${ws.id}`,
          workspaceId: ws.id,
          label: ws.name,
          scratch: false,
          threads: list,
        });
        emitted.add(ws.id);
      }
    }

    for (const [wsId, list] of byWorkspace.entries()) {
      if (emitted.has(wsId) || list.length === 0) continue;
      groups.push({
        key: `ws:${wsId}`,
        workspaceId: wsId,
        label: workspaceNameById[wsId] || wsId,
        scratch: false,
        threads: list,
      });
    }

    if (scratchList.length > 0) {
      groups.push({
        key: 'scratch',
        workspaceId: '',
        label: 'Scratch',
        scratch: true,
        threads: scratchList,
      });
    }

    return groups;
  });

  function toggleThreadGroup(key: string): void {
    collapsedThreadGroups = {
      ...collapsedThreadGroups,
      [key]: !collapsedThreadGroups[key],
    };
  }

  function addAgentSkill(name: string): void {
    const clean = name.trim();
    if (!clean) return;
    if (!selectedSkills.includes(clean)) {
      selectedSkills = [...selectedSkills, clean];
    }
    launchError = null;
  }

  function removeAgentSkill(name: string): void {
    selectedSkills = selectedSkills.filter((s) => s !== name);
    void tick().then(() => promptEl?.focus());
  }

  function consumeInlineSkillTrigger(): boolean {
    if (repoSkills.length === 0 || !promptText.startsWith('/')) return false;
    let changed = false;

    while (promptText.startsWith('/')) {
      const withSpace = /^\/([a-zA-Z0-9_-]+)\s+([\s\S]*)$/.exec(promptText);
      if (withSpace) {
        const token = withSpace[1].toLowerCase();
        const match = repoSkills.find((s) => s.name.toLowerCase() === token);
        if (match) {
          addAgentSkill(match.name);
          promptText = withSpace[2];
          changed = true;
          continue;
        }
        break;
      }

      const exact = /^\/([a-zA-Z0-9_-]+)$/.exec(promptText);
      if (exact) {
        const token = exact[1].toLowerCase();
        const match = repoSkills.find((s) => s.name.toLowerCase() === token);
        if (match) {
          const hasLongerPrefix = repoSkills.some(
            (s) =>
              s.name.toLowerCase() !== match.name.toLowerCase() &&
              s.name.toLowerCase().startsWith(token),
          );
          if (!hasLongerPrefix) {
            addAgentSkill(match.name);
            promptText = '';
            changed = true;
          }
        }
      }
      break;
    }

    if (changed) {
      slashMenuDismissed = false;
      slashActiveIdx = 0;
      void tick().then(() => promptEl?.focus());
    }
    return changed;
  }

  // --- Interactive "/" in-tab slash command menu ---

  interface SlashMenuItem {
    id: string;
    label: string;
    detail: string;
    completion: string;
    isSkill?: boolean;
    execute: () => void;
  }

  let slashMenuItems = $derived.by((): SlashMenuItem[] => {
    const raw = promptText;
    if (slashMenuDismissed || !raw.startsWith('/') || raw.includes('\n')) return [];

    const trimmed = raw.trimStart();
    const spaceIdx = trimmed.indexOf(' ');
    const cmd = (spaceIdx >= 0 ? trimmed.slice(0, spaceIdx) : trimmed).toLowerCase();
    const arg = spaceIdx >= 0 ? trimmed.slice(spaceIdx + 1).trim().toLowerCase() : '';

    if (spaceIdx >= 0) {
      if (cmd === '/acp' || cmd === '/harness') {
        return agents
          .filter(
            (a) =>
              !arg ||
              a.id.toLowerCase().includes(arg) ||
              a.name.toLowerCase().includes(arg),
          )
          .map((a) => ({
            id: `acp:${a.id}`,
            label: `/acp ${a.id}`,
            detail: a.available ? a.name : `${a.name} (not installed)`,
            completion: `/acp ${a.id}`,
            execute: () => {
              userOverrodeHarness = true;
              selectedHarness = a.id;
              promptText = '';
              launchError = null;
            },
          }));
      }
      if (cmd === '/model') {
        return modelOptions
          .filter(
            (m) =>
              !arg ||
              m.value.toLowerCase().includes(arg) ||
              m.label.toLowerCase().includes(arg),
          )
          .slice(0, 12)
          .map((m) => ({
            id: `model:${m.value}`,
            label: `/model ${m.label}`,
            detail: m.value !== m.label ? m.value : selectedHarness,
            completion: `/model ${m.value}`,
            execute: () => {
              userOverrodeModel = true;
              selectedModel = m.value;
              promptText = '';
              launchError = null;
            },
          }));
      }
      if (cmd === '/effort') {
        return effortOptions
          .filter(
            (ef) =>
              !arg ||
              ef.value.toLowerCase().includes(arg) ||
              ef.label.toLowerCase().includes(arg),
          )
          .map((ef) => ({
            id: `effort:${ef.value}`,
            label: `/effort ${ef.label}`,
            detail: ef.value || 'effort',
            completion: `/effort ${ef.value}`,
            execute: () => {
              userOverrodeEffort = true;
              selectedEffort = ef.value;
              promptText = '';
              launchError = null;
            },
          }));
      }
      if (cmd === '/ultracode') {
        const opts: Array<{ value: 'on' | 'off'; detail: string }> = [
          { value: 'on', detail: 'Enable Claude Ultracode mode' },
          { value: 'off', detail: 'Disable Claude Ultracode mode' },
        ];
        return opts
          .filter((o) => !arg || o.value.includes(arg))
          .map((o) => ({
            id: `ultracode:${o.value}`,
            label: `/ultracode ${o.value}`,
            detail: o.detail,
            completion: `/ultracode ${o.value}`,
            execute: () => {
              if (selectedHarness !== 'claude') {
                selectedHarness = 'claude';
              }
              ultracodeEnabled = o.value === 'on';
              promptText = '';
              launchError = null;
            },
          }));
      }
      if (cmd === '/swarm') {
        const opts: Array<{
          value: 'on' | 'off';
          detail: string;
          execute: () => void;
        }> = [
          {
            value: 'on',
            detail: 'Enable native Antigravity /swarm (switches to agy)',
            execute: () => {
              selectedHarness = 'agy';
              swarmEnabled = true;
              promptText = '';
              launchError = null;
            },
          },
          {
            value: 'off',
            detail: 'Disable native Antigravity /swarm',
            execute: () => {
              swarmEnabled = false;
              promptText = '';
              launchError = null;
            },
          },
        ];
        return opts
          .filter((o) => !arg || o.value.includes(arg))
          .map((o) => ({
            id: `swarm:${o.value}`,
            label: `/swarm ${o.value}`,
            detail: o.detail,
            completion: `/swarm ${o.value}`,
            execute: o.execute,
          }));
      }
      if (cmd === '/workspace' || cmd === '/ws') {
        return workspaces
          .filter((w) => !arg || w.name.toLowerCase().includes(arg))
          .map((w) => ({
            id: `ws:${w.id}`,
            label: `/workspace ${w.name}`,
            detail: w.roots[0] ?? '',
            completion: `/workspace ${w.name}`,
            execute: () => {
              launchMode = 'workspace';
              selectedWorkspaceId = w.id;
              onSelectWorkspace(w.id);
              promptText = '';
              launchError = null;
            },
          }));
      }
      return [];
    }

    const base: SlashMenuItem[] = [
      {
        id: 'cmd:acp',
        label: '/acp <provider>',
        detail: `Switch harness (${agents.map((a) => a.id).join(', ')})`,
        completion: '/acp ',
        execute: () => {
          promptText = '/acp ';
        },
      },
      {
        id: 'cmd:model',
        label: '/model <name>',
        detail: 'Switch model without launching',
        completion: '/model ',
        execute: () => {
          promptText = '/model ';
        },
      },
      {
        id: 'cmd:effort',
        label: '/effort <level>',
        detail: 'Set reasoning effort without launching',
        completion: '/effort ',
        execute: () => {
          promptText = '/effort ';
        },
      },
      {
        id: 'cmd:ultracode',
        label: '/ultracode [on|off]',
        detail: 'Toggle Claude Ultracode mode',
        completion: '/ultracode ',
        execute: () => {
          promptText = '/ultracode ';
        },
      },
      {
        id: 'cmd:swarm',
        label: '/swarm [task]',
        detail: 'Start Google Antigravity /swarm (switches to agy)',
        completion: '/swarm ',
        execute: () => {
          promptText = '/swarm ';
        },
      },
      {
        id: 'cmd:workspace',
        label: '/workspace <name>',
        detail: 'Switch target workspace',
        completion: '/workspace ',
        execute: () => {
          promptText = '/workspace ';
        },
      },
      {
        id: 'cmd:scratch',
        label: '/scratch',
        detail: 'Switch to scratch session mode',
        completion: '/scratch',
        execute: () => {
          launchMode = 'scratch';
          promptText = '';
          launchError = null;
        },
      },
      {
        id: 'cmd:onboard',
        label: '/onboard',
        detail: 'Open Guided Project Onboarding wizard (new, clone, offload, config)',
        completion: '/onboard',
        execute: () => {
          promptText = '';
          onOpenOnboarding?.();
        },
      },
      {
        id: 'cmd:env',
        label: '/env',
        detail: 'Open Project Environment & Sandbox controls (WSL / Tart / VM)',
        completion: '/env',
        execute: () => {
          promptText = '';
          onOpenEnv?.(selectedWorkspaceId || activeWorkspaceId || undefined);
        },
      },
      {
        id: 'cmd:settings',
        label: '/settings',
        detail: 'Open Settings tab',
        completion: '/settings',
        execute: () => {
          promptText = '';
          onOpenSettings?.();
        },
      },
      {
        id: 'cmd:browser',
        label: '/browser [url]',
        detail: 'Open Mozilla Agentic Browser tab (with blind Vault autofill)',
        completion: '/browser ',
        execute: () => {
          promptText = '';
          onOpenBrowser?.(paneId);
        },
      },
      {
        id: 'cmd:vault',
        label: '/vault',
        detail: 'Open Credential Vault in Settings (secrets, passwords, 2FA)',
        completion: '/vault',
        execute: () => {
          promptText = '';
          onOpenVault?.(paneId);
        },
      },
      {
        id: 'files',
        label: '/files',
        detail: 'Open File Browser tab (text, images, PDFs)',
        completion: '/files',
        execute: () => {
          promptText = '';
          const ws = workspaces.find((w) => w.id === selectedWorkspaceId) ?? workspaces[0];
          onOpenFilesInPane?.(paneId, ws?.roots[0] ?? '');
        },
      },
    ];

    // Direct `/<skillName>` invocation for installed Apex agent skills (e.g. `/main`, `/orchestrator`).
    const skillDirect: SlashMenuItem[] = repoSkills.map((s) => ({
      id: `direct-skill:${s.name}`,
      label: `/${s.name}`,
      detail: s.description || `Agent caller${s.kind ? ` · ${s.kind}` : ''}`,
      completion: `/${s.name}`,
      isSkill: true,
      execute: () => {
        addAgentSkill(s.name);
        promptText = '';
        slashMenuDismissed = false;
      },
    }));

    const q = cmd.slice(1);
    return [...skillDirect, ...base].filter(
      (item) =>
        !q ||
        item.label.toLowerCase().includes(q) ||
        item.detail.toLowerCase().includes(q),
    );
  });

  $effect(() => {
    if (slashActiveIdx >= slashMenuItems.length) {
      slashActiveIdx = 0;
    }
  });

  function tryExecuteDirectSlashCommand(input: string): boolean {
    const trimmed = input.trim();
    if (!trimmed.startsWith('/')) return false;
    const parts = trimmed.split(/\s+/);
    const cmd = parts[0].toLowerCase();
    const arg = trimmed.slice(parts[0].length).trim();
    const argLower = arg.toLowerCase();

    if (cmd === '/onboard') {
      promptText = '';
      onOpenOnboarding?.();
      return true;
    }
    if (cmd === '/env') {
      promptText = '';
      onOpenEnv?.(selectedWorkspaceId || activeWorkspaceId || undefined);
      return true;
    }
    if (cmd === '/settings') {
      promptText = '';
      onOpenSettings?.();
      return true;
    }
    if (cmd === '/browser') {
      promptText = '';
      onOpenBrowser?.(paneId, arg || undefined);
      return true;
    }
    if (cmd === '/vault') {
      promptText = '';
      onOpenVault?.(paneId);
      return true;
    }
    if (cmd === '/files') {
      promptText = '';
      const ws = workspaces.find((w) => w.id === selectedWorkspaceId) ?? workspaces[0];
      onOpenFilesInPane?.(paneId, arg || ws?.roots[0] || '');
      return true;
    }
    if (cmd === '/scratch') {
      launchMode = 'scratch';
      promptText = '';
      launchError = null;
      return true;
    }
    if (cmd === '/ultracode') {
      if (selectedHarness !== 'claude') {
        selectedHarness = 'claude';
      }
      ultracodeEnabled =
        argLower === 'off' || argLower === 'false'
          ? false
          : argLower === 'on' || argLower === 'true'
            ? true
            : !ultracodeEnabled;
      promptText = '';
      launchError = null;
      return true;
    }
    if (cmd === '/swarm') {
      if (arg && isSwarmBoardCommand(arg)) {
        promptText = '';
        return true;
      }
      if (!arg) {
        if (selectedHarness !== 'agy') {
          selectedHarness = 'agy';
        }
        swarmEnabled = !swarmEnabled;
        promptText = '';
        launchError = null;
        return true;
      }
      if (argLower === 'on' || argLower === 'true') {
        selectedHarness = 'agy';
        swarmEnabled = true;
        promptText = '';
        launchError = null;
        return true;
      }
      if (argLower === 'off' || argLower === 'false') {
        swarmEnabled = false;
        promptText = '';
        launchError = null;
        return true;
      }
      selectedHarness = 'agy';
      swarmEnabled = true;
      promptText = arg;
      return false;
    }
    if ((cmd === '/acp' || cmd === '/harness') && arg) {
      const match = agents.find(
        (a) =>
          a.id.toLowerCase() === argLower ||
          a.name.toLowerCase() === argLower ||
          a.id.toLowerCase().includes(argLower) ||
          a.name.toLowerCase().includes(argLower),
      );
      if (match) {
        userOverrodeHarness = true;
        selectedHarness = match.id;
        promptText = '';
        launchError = null;
        return true;
      }
      launchError = `Unknown harness "${arg}". Available: ${agents.map((a) => a.id).join(', ')}`;
      return true;
    }
    if (cmd === '/model' && arg) {
      const match = modelOptions.find(
        (m) =>
          m.value.toLowerCase() === argLower ||
          m.label.toLowerCase() === argLower ||
          m.label.toLowerCase().includes(argLower) ||
          m.value.toLowerCase().includes(argLower),
      );
      if (match) {
        userOverrodeModel = true;
        selectedModel = match.value;
        promptText = '';
        launchError = null;
        return true;
      }
      userOverrodeModel = true;
      selectedModel = arg;
      promptText = '';
      launchError = null;
      return true;
    }
    if (cmd === '/effort' && arg) {
      const match = effortOptions.find(
        (ef) =>
          ef.value.toLowerCase() === argLower ||
          ef.label.toLowerCase() === argLower ||
          ef.label.toLowerCase().includes(argLower),
      );
      if (match) {
        userOverrodeEffort = true;
        selectedEffort = match.value;
        promptText = '';
        launchError = null;
        return true;
      }
      launchError = `Unknown effort "${arg}". Available: ${effortOptions.map((e) => e.label).join(', ')}`;
      return true;
    }
    if ((cmd === '/workspace' || cmd === '/ws') && arg) {
      const match = workspaces.find((w) => w.name.toLowerCase().includes(argLower));
      if (match) {
        launchMode = 'workspace';
        selectedWorkspaceId = match.id;
        onSelectWorkspace(match.id);
        promptText = '';
        launchError = null;
        return true;
      }
      launchError = `Workspace "${arg}" not found.`;
      return true;
    }
    return false;
  }

  // --- Workspace creator menu actions ---

  function openWsMenu(): void {
    wsCreatorError = null;
    wsMenuView = 'menu';
    wsMenuActiveIdx = 0;
    wsMenuOpen = true;
  }

  function closeWsMenu(returnFocus = true): void {
    wsMenuOpen = false;
    wsMenuView = 'menu';
    wsCreatorError = null;
    if (returnFocus) {
      wsMenuTriggerEl?.focus();
    }
  }

  async function handlePickWorkspaceFolder(): Promise<void> {
    if (!client || !onAddWorkspace || wsCreatorBusy) return;
    wsCreatorBusy = true;
    wsCreatorError = null;
    try {
      const picked = (await client.pickFolder('Select Workspace Folder')).trim();
      if (!picked) return;
      const ok = await onAddWorkspace({ roots: [picked] });
      if (ok) {
        launchMode = 'workspace';
        closeWsMenu(false);
        promptEl?.focus();
      }
    } catch (err) {
      wsCreatorError = formatError(err);
    } finally {
      wsCreatorBusy = false;
    }
  }

  async function handleAddWorkspacePath(event: Event): Promise<void> {
    event.preventDefault();
    if (!onAddWorkspace || wsCreatorBusy) return;
    const roots = newWsRoots
      .split(/[\n,]/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (roots.length === 0) {
      wsCreatorError = 'Enter at least one folder path.';
      return;
    }
    wsCreatorBusy = true;
    wsCreatorError = null;
    try {
      const ok = await onAddWorkspace({ name: newWsName.trim() || undefined, roots });
      if (ok) {
        launchMode = 'workspace';
        newWsName = '';
        newWsRoots = '';
        closeWsMenu(false);
        promptEl?.focus();
      }
    } catch (err) {
      wsCreatorError = formatError(err);
    } finally {
      wsCreatorBusy = false;
    }
  }

  async function handlePickCloneParent(): Promise<void> {
    if (!client || wsCreatorBusy) return;
    try {
      const picked = (await client.pickFolder('Select Clone Destination Folder')).trim();
      if (picked) cloneParentDir = picked;
    } catch (err) {
      wsCreatorError = formatError(err);
    }
  }

  async function handleCloneWorkspace(event: Event): Promise<void> {
    event.preventDefault();
    if (!client || wsCreatorBusy) return;
    const url = cloneUrl.trim();
    const parentDir = cloneParentDir.trim();
    if (!url || !parentDir) {
      wsCreatorError = 'Repository URL and destination folder are required.';
      return;
    }
    wsCreatorBusy = true;
    wsCreatorError = null;
    try {
      const created = await client.cloneWorkspace({
        url,
        parentDir,
        name: cloneName.trim() || undefined,
      });
      launchMode = 'workspace';
      selectedWorkspaceId = created.id;
      onSelectWorkspace(created.id);
      cloneUrl = '';
      cloneParentDir = '';
      cloneName = '';
      closeWsMenu(false);
      promptEl?.focus();
    } catch (err) {
      wsCreatorError = formatError(err);
    } finally {
      wsCreatorBusy = false;
    }
  }

  type WsMenuEntry = {
    id: 'onboard' | 'pick' | 'path' | 'clone';
    label: string;
    hint: string;
    run: () => void;
  };

  let wsMenuEntries = $derived.by<WsMenuEntry[]>(() => {
    const list: WsMenuEntry[] = [];
    if (onOpenOnboarding) {
      list.push({
        id: 'onboard',
        label: 'Guided Onboarding…',
        hint: 'wizard',
        run: () => {
          closeWsMenu(false);
          onOpenOnboarding();
        },
      });
    }
    if (client && onAddWorkspace) {
      list.push({
        id: 'pick',
        label: 'Pick Folder…',
        hint: 'browse',
        run: () => {
          void handlePickWorkspaceFolder();
        },
      });
    }
    if (onAddWorkspace) {
      list.push({
        id: 'path',
        label: 'Add Path…',
        hint: 'folder',
        run: () => {
          wsMenuView = 'path';
        },
      });
    }
    if (client) {
      list.push({
        id: 'clone',
        label: 'Clone Git Repo…',
        hint: 'git',
        run: () => {
          wsMenuView = 'clone';
        },
      });
    }
    return list;
  });

  function handleWsMenuKeydown(event: KeyboardEvent): void {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      if (wsMenuView !== 'menu') {
        wsMenuView = 'menu';
      } else {
        closeWsMenu(true);
      }
      return;
    }
    if (wsMenuView !== 'menu' || wsMenuEntries.length === 0) return;
    const count = wsMenuEntries.length;
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      wsMenuActiveIdx = (wsMenuActiveIdx + 1) % count;
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      wsMenuActiveIdx = (wsMenuActiveIdx - 1 + count) % count;
    } else if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      wsMenuEntries[wsMenuActiveIdx]?.run();
    }
  }

  function handleHarnessKeydown(event: KeyboardEvent, index: number): void {
    if (providerEntries.length === 0) return;
    if (event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;
    const targetBtn = event.currentTarget instanceof HTMLElement ? event.currentTarget : null;
    const group = targetBtn?.parentElement;

    if (event.key === 'ArrowRight' && index + 1 < providerEntries.length) {
      event.preventDefault();
      const nextIdx = index + 1;
      const next = providerEntries[nextIdx];
      userOverrodeHarness = true;
      selectedHarness = next.harnessId;
      selectedAccountId = next.accountId;
      const nextBtn = group?.querySelectorAll<HTMLButtonElement>('button')[nextIdx];
      nextBtn?.focus();
    } else if (event.key === 'ArrowLeft' && index - 1 >= 0) {
      event.preventDefault();
      const prevIdx = index - 1;
      const prev = providerEntries[prevIdx];
      userOverrodeHarness = true;
      selectedHarness = prev.harnessId;
      selectedAccountId = prev.accountId;
      const prevBtn = group?.querySelectorAll<HTMLButtonElement>('button')[prevIdx];
      prevBtn?.focus();
    }
  }

  async function submitLaunch(): Promise<void> {
    const trimmed = promptText.trim();
    if (selectedSkills.length === 0 && tryExecuteDirectSlashCommand(trimmed)) {
      return;
    }
    const isScratch = launchMode === 'scratch';
    if (launching || (!isScratch && !selectedWorkspaceId)) return;
    launching = true;
    launchError = null;
    try {
      const { model, effort } = splitModelAndEffort(selectedModel, selectedEffort);
      const skillPrefix = selectedSkills.map((s) => `/${s}`).join(' ');
      const rawCombined = [skillPrefix, promptText.trim()].filter(Boolean).join('\n').trim();
      const combinedPrompt =
        selectedHarness === 'agy' && swarmEnabled
          ? buildAgySwarmCommand(rawCombined)
          : rawCombined;
      await onQuickLaunchInPane(paneId, {
        harness: selectedHarness,
        accountId: selectedAccountId || undefined,
        workspaceId: isScratch ? '' : selectedWorkspaceId,
        scratch: isScratch,
        model: model || undefined,
        effort: effort || undefined,
        ultracode: selectedHarness === 'claude' && ultracodeEnabled ? true : undefined,
        initialPrompt: combinedPrompt || undefined,
      });
      promptText = '';
      selectedSkills = [];
    } catch (err) {
      launchError = err instanceof Error ? err.message : String(err);
    } finally {
      launching = false;
    }
  }

  function handleKeydown(event: KeyboardEvent): void {
    if (
      event.key === 'Backspace' &&
      !event.ctrlKey &&
      !event.metaKey &&
      !event.altKey &&
      selectedSkills.length > 0 &&
      promptEl &&
      (promptEl.selectionStart ?? 0) === 0 &&
      (promptEl.selectionEnd ?? 0) === 0
    ) {
      event.preventDefault();
      selectedSkills = selectedSkills.slice(0, -1);
      return;
    }

    if (slashMenuItems.length > 0) {
      if (event.key === 'ArrowDown') {
        event.preventDefault();
        slashActiveIdx = (slashActiveIdx + 1) % slashMenuItems.length;
        return;
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        slashActiveIdx = (slashActiveIdx - 1 + slashMenuItems.length) % slashMenuItems.length;
        return;
      }
      if (event.key === 'Tab') {
        event.preventDefault();
        const item = slashMenuItems[slashActiveIdx];
        if (item) {
          if (item.isSkill) {
            item.execute();
            promptEl?.focus();
          } else {
            promptText = item.completion;
          }
        }
        return;
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        slashMenuDismissed = true;
        return;
      }
      if (shouldSubmitPrompt(event)) {
        event.preventDefault();
        const item = slashMenuItems[slashActiveIdx];
        if (item) {
          item.execute();
          promptEl?.focus();
          return;
        }
      }
    }

    if (
      slashMenuItems.length === 0 &&
      promptEl &&
      launcherEl &&
      !event.shiftKey &&
      !event.ctrlKey &&
      !event.altKey &&
      !event.metaKey
    ) {
      const selStart = promptEl.selectionStart ?? 0;
      const selEnd = promptEl.selectionEnd ?? 0;
      if (event.key === 'ArrowUp' && selStart === 0 && selEnd === 0) {
        const next = findSpatialNeighbor(promptEl, 'ArrowUp', listFocusableElements(launcherEl));
        if (next) {
          event.preventDefault();
          next.focus();
          next.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
          return;
        }
      } else if (
        event.key === 'ArrowDown' &&
        selStart === promptText.length &&
        selEnd === promptText.length
      ) {
        const next = findSpatialNeighbor(promptEl, 'ArrowDown', listFocusableElements(launcherEl));
        if (next) {
          event.preventDefault();
          next.focus();
          next.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
          return;
        }
      }
    }

    if (shouldSubmitPrompt(event)) {
      event.preventDefault();
      void submitLaunch();
    }
  }
</script>

<svelte:window onkeydown={handleLauncherWindowKeydown} onkeyup={handleLauncherWindowKeyup} />

<div class="launcher" data-slot="launcher-pane" bind:this={launcherEl}>
  <div class="launcher-inner">
    <div class="tab-type-bar" role="tablist" aria-label="New tab type">
      <button type="button" role="tab" aria-selected="true" class="tab-type-btn selected">
        Agent Thread
      </button>
      {#if onOpenBrowser}
        <button
          type="button"
          role="tab"
          aria-selected="false"
          class="tab-type-btn"
          onclick={() => onOpenBrowser(paneId)}
        >
          Browser
        </button>
      {/if}
      {#if onOpenFilesInPane}
        <button
          type="button"
          role="tab"
          aria-selected="false"
          class="tab-type-btn"
          onclick={() => {
            const ws = workspaces.find((w) => w.id === selectedWorkspaceId) ?? workspaces[0];
            onOpenFilesInPane(paneId, ws?.roots[0] ?? '');
          }}
        >
          File Browser
        </button>
      {/if}
      {#if onOpenSettings}
        <button
          type="button"
          role="tab"
          aria-selected="false"
          class="tab-type-btn"
          onclick={() => onOpenSettings()}
        >
          Settings
        </button>
      {/if}
    </div>

    <!-- 3 sleek session-mode option cards -->
    <div class="mode-cards" role="group" aria-label="Session mode">
      <button
        type="button"
        class="mode-card"
        class:selected={launchMode === 'workspace' && !wsMenuOpen}
        aria-pressed={launchMode === 'workspace'}
        onclick={() => {
          launchMode = 'workspace';
          if (wsMenuOpen) closeWsMenu(false);
        }}
      >
        <span class="mode-card-icon" aria-hidden="true">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
            <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"></path>
          </svg>
        </span>
        <span class="mode-card-copy">
          <span class="mode-card-title">Workspace</span>
          <span class="mode-card-sub">Start in a project workspace</span>
        </span>
      </button>

      <button
        type="button"
        class="mode-card"
        class:selected={launchMode === 'scratch' && !wsMenuOpen}
        aria-pressed={launchMode === 'scratch'}
        onclick={() => {
          launchMode = 'scratch';
          if (wsMenuOpen) closeWsMenu(false);
        }}
      >
        <span class="mode-card-icon" aria-hidden="true">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
            <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"></polygon>
          </svg>
        </span>
        <span class="mode-card-copy">
          <span class="mode-card-title">Scratch Thread</span>
          <span class="mode-card-sub">Ephemeral session, no repo bound</span>
        </span>
      </button>

      <div class="ws-menu-anchor mode-card-anchor" bind:this={wsMenuRootEl}>
        <button
          type="button"
          bind:this={wsMenuTriggerEl}
          class="mode-card"
          class:selected={wsMenuOpen}
          disabled={!onAddWorkspace && !client && !onOpenOnboarding}
          aria-haspopup="menu"
          aria-expanded={wsMenuOpen}
          onclick={() => (wsMenuOpen ? closeWsMenu(true) : openWsMenu())}
          onkeydown={(e) => {
            if (!wsMenuOpen && (e.key === 'ArrowDown' || e.key === 'Enter' || e.key === ' ')) {
              e.preventDefault();
              openWsMenu();
            } else if (wsMenuOpen) {
              handleWsMenuKeydown(e);
            }
          }}
        >
          <span class="mode-card-icon" aria-hidden="true">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">
              <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"></path>
              <line x1="12" y1="11" x2="12" y2="17"></line>
              <line x1="9" y1="14" x2="15" y2="14"></line>
            </svg>
          </span>
          <span class="mode-card-copy">
            <span class="mode-card-title">New Workspace</span>
            <span class="mode-card-sub">Open folder, clone, or onboard</span>
          </span>
        </button>

        {#if wsMenuOpen}
          <div
            class="ws-dropdown-menu"
            role="menu"
            tabindex="-1"
            aria-label="Workspace actions"
            onkeydown={handleWsMenuKeydown}
          >
            {#if wsCreatorError}
              <div class="err" role="alert">{wsCreatorError}</div>
            {/if}

            {#if wsMenuView === 'menu'}
              {#each wsMenuEntries as entry, idx (entry.id)}
                <button
                  type="button"
                  role="menuitem"
                  class="ws-menu-item"
                  class:active={wsMenuActiveIdx === idx}
                  disabled={wsCreatorBusy}
                  onmouseenter={() => (wsMenuActiveIdx = idx)}
                  onclick={() => entry.run()}
                >
                  <span>{entry.label}</span>
                  <span class="ws-menu-hint">{entry.hint}</span>
                </button>
              {/each}
            {:else if wsMenuView === 'path' && onAddWorkspace}
              <form class="ws-menu-form" onsubmit={handleAddWorkspacePath}>
                <div class="ws-menu-subhead">
                  <button type="button" class="scope-btn" onclick={() => (wsMenuView = 'menu')}>
                    ← Back
                  </button>
                  <span>Add Folder Path</span>
                </div>
                <input
                  type="text"
                  class="ws-input mono"
                  bind:value={newWsRoots}
                  autocomplete="off"
                  spellcheck="false"
                  placeholder="/path/to/my-repo…"
                  aria-label="Workspace folder path"
                  disabled={wsCreatorBusy}
                  required
                />
                <input
                  type="text"
                  class="ws-input"
                  bind:value={newWsName}
                  autocomplete="off"
                  placeholder="Optional display name…"
                  aria-label="Workspace name"
                  disabled={wsCreatorBusy}
                />
                <button type="submit" class="ws-submit-btn" disabled={wsCreatorBusy}>
                  {wsCreatorBusy ? 'Adding…' : 'Add Workspace'}
                </button>
              </form>
            {:else if wsMenuView === 'clone' && client}
              <form class="ws-menu-form" onsubmit={handleCloneWorkspace}>
                <div class="ws-menu-subhead">
                  <button type="button" class="scope-btn" onclick={() => (wsMenuView = 'menu')}>
                    ← Back
                  </button>
                  <span>Clone Git Repo</span>
                </div>
                <input
                  type="text"
                  class="ws-input mono"
                  bind:value={cloneUrl}
                  autocomplete="off"
                  spellcheck="false"
                  placeholder="https://… or git@…"
                  aria-label="Git repository URL"
                  disabled={wsCreatorBusy}
                  required
                />
                <div class="ws-form-row">
                  <input
                    type="text"
                    class="ws-input mono"
                    bind:value={cloneParentDir}
                    autocomplete="off"
                    spellcheck="false"
                    placeholder="Parent folder…"
                    aria-label="Clone destination folder"
                    disabled={wsCreatorBusy}
                    required
                  />
                  <button
                    type="button"
                    class="scope-btn"
                    aria-label="Browse destination folder"
                    title="Browse destination folder"
                    disabled={wsCreatorBusy}
                    onclick={() => void handlePickCloneParent()}
                  >
                    …
                  </button>
                </div>
                <input
                  type="text"
                  class="ws-input"
                  bind:value={cloneName}
                  autocomplete="off"
                  spellcheck="false"
                  placeholder="Optional folder name…"
                  aria-label="Cloned folder name"
                  disabled={wsCreatorBusy}
                />
                <button type="submit" class="ws-submit-btn" disabled={wsCreatorBusy}>
                  {wsCreatorBusy ? 'Cloning…' : 'Clone & Add'}
                </button>
              </form>
            {/if}
          </div>
        {/if}
      </div>
    </div>

    <!-- Single persistent Workspace Selection Box (0px shift across Workspace ↔ Scratch) -->
    <section
      class="ws-picker-box"
      data-slot="launcher-workspace-picker"
      data-state={launchMode === 'scratch' ? 'muted' : 'active'}
      aria-label="Workspace selection"
    >
      <div class="ws-picker-head">
        <div class="ws-picker-title-row">
          <span class="ws-picker-label">Workspace</span>
          <span class="section-count">{workspaces.length}</span>
        </div>
        {#if launchMode === 'scratch'}
          <span class="ws-picker-status truncate">Scratch mode · click a workspace to switch</span>
        {:else if selectedRepoRoot}
          <span class="ws-picker-status mono truncate" title={selectedRepoRoot} translate="no">
            {selectedRepoRoot}
          </span>
        {:else}
          <span class="ws-picker-status truncate">Select a workspace to begin</span>
        {/if}
      </div>

      {#if workspaces.length === 0}
        <div class="ws-picker-empty">No workspaces yet — choose New Workspace above.</div>
      {:else}
        <div class="ws-picker-list" role="listbox" aria-label="Available workspaces">
          {#each workspaces as ws (ws.id)}
            {@const active = launchMode === 'workspace' && ws.id === selectedWorkspaceId}
            {@const rootPath = ws.repos[0]?.path ?? ws.roots[0] ?? ''}
            <button
              type="button"
              role="option"
              aria-selected={active}
              class="ws-picker-item"
              class:active
              title={rootPath || ws.name}
              onclick={() => {
                launchMode = 'workspace';
                selectedWorkspaceId = ws.id;
                onSelectWorkspace(ws.id);
              }}
              oncontextmenu={(e) => {
                openContextMenu(e, [
                  {
                    label: 'Select Workspace',
                    action: () => {
                      launchMode = 'workspace';
                      selectedWorkspaceId = ws.id;
                      onSelectWorkspace(ws.id);
                    },
                  },
                  ...(ws.roots[0]
                    ? [
                        ...(onOpenFilesInPane
                          ? [
                              {
                                label: 'Browse Files',
                                action: () => onOpenFilesInPane(paneId, ws.roots[0]),
                              },
                            ]
                          : []),
                        {
                          label: 'Copy Path',
                          action: () => copyText(ws.roots[0]),
                        },
                      ]
                    : []),
                ]);
              }}
            >
              <span class="ws-picker-dot" class:active aria-hidden="true"></span>
              <span class="ws-picker-copy">
                <span class="ws-picker-name truncate">{ws.name}</span>
                {#if ws.repos.length > 1}
                  <span class="ws-picker-meta">{ws.repos.length} repos</span>
                {:else if rootPath}
                  <span class="ws-picker-meta mono truncate" translate="no">{rootPath}</span>
                {/if}
              </span>
            </button>
          {/each}
        </div>
      {/if}
    </section>

    <!-- Elevated hero prompt card -->
    <div class="prompt-card" data-slot="launcher-prompt">
      <div class="prompt-input-row">
        {#each selectedSkills as sk (sk)}
          <span
            class="agent-caller-chip"
            data-slot="agent-caller-chip"
            title={`Agent caller (/${sk}) · Backspace to remove`}
          >
            <svg
              class="agent-caller-icon"
              width="11"
              height="11"
              viewBox="0 0 16 16"
              fill="none"
              aria-hidden="true"
            >
              <path
                d="M8 1.5L14.5 8L8 14.5L1.5 8L8 1.5Z"
                stroke="currentColor"
                stroke-width="1.5"
                stroke-linejoin="round"
              />
              <path
                d="M6.75 5.5L9.75 8L6.75 10.5"
                stroke="currentColor"
                stroke-width="1.5"
                stroke-linecap="round"
                stroke-linejoin="round"
              />
            </svg>
            <span class="agent-caller-name" translate="no">{sk}</span>
            <button
              type="button"
              class="agent-caller-rm"
              aria-label={`Remove agent caller ${sk}`}
              title={`Remove /${sk}`}
              onclick={() => removeAgentSkill(sk)}
            >
              ×
            </button>
          </span>
        {/each}
        <textarea
          bind:this={promptEl}
          bind:value={promptText}
          rows="2"
          placeholder={selectedSkills.length > 0
            ? 'Describe the task…'
            : 'Ask anything, or type / for commands…'}
          data-voice-composer="true"
          data-tui-autofocus
          aria-label="Prompt"
          disabled={launching}
          oninput={() => {
            slashMenuDismissed = false;
            slashActiveIdx = 0;
            consumeInlineSkillTrigger();
          }}
          onkeydown={handleKeydown}
        ></textarea>
      </div>

      {#if pttSnapshot.state !== 'idle' || voiceError}
        <div
          class="launcher-voice-bar"
          class:recording={pttSnapshot.state === 'recording'}
          class:has-error={Boolean(voiceError)}
          role="status"
          aria-live="polite"
        >
          {#if pttSnapshot.state === 'recording'}
            <span class="launcher-voice-dot" aria-hidden="true"></span>
            <span class="launcher-voice-tag">REC {formatVoiceDuration(pttSnapshot.durationMs)}</span>
            <span class="launcher-voice-preview truncate">
              {pttSnapshot.previewText || 'Listening locally (whisper.cpp)…'}
            </span>
            <button
              type="button"
              class="scope-btn"
              onclick={() => pttController?.cancel()}
            >
              Cancel
            </button>
          {:else if pttSnapshot.state === 'holding'}
            <span class="launcher-voice-tag">Voice</span>
            <span class="launcher-voice-preview">Hold Spacebar to start dictation…</span>
          {:else if pttSnapshot.state === 'transcribing'}
            <span class="launcher-voice-tag">Transcribing</span>
            <span class="launcher-voice-preview truncate">
              {pttSnapshot.previewText || 'Finalizing local transcript…'}
            </span>
          {:else if voiceError}
            <span class="launcher-voice-err truncate">{voiceError}</span>
            {#if onOpenVoiceSettings}
              <button
                type="button"
                class="scope-btn"
                onclick={() => {
                  voiceError = null;
                  onOpenVoiceSettings();
                }}
              >
                Voice settings
              </button>
            {/if}
            <button
              type="button"
              class="ghost-icon-btn"
              onclick={() => (voiceError = null)}
              aria-label="Dismiss voice error"
            >
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <line x1="18" y1="6" x2="6" y2="18"></line>
                <line x1="6" y1="6" x2="18" y2="18"></line>
              </svg>
            </button>
          {/if}
        </div>
      {/if}

      <div class="controls-bar">
        <div class="controls-left">
          <!-- Per-account Harness selector -->
          <div class="icon-group" role="radiogroup" aria-label="Harness and Account">
            {#each providerEntries as entry, idx (entry.key)}
              {@const isSel = selectedHarness === entry.harnessId && selectedAccountId === entry.accountId}
              {@const fullLabel = entry.accountLabel ? `${entry.providerName} · ${entry.accountLabel}` : entry.providerName}
              <button
                type="button"
                role="radio"
                aria-checked={isSel}
                class="harness-icon-btn"
                class:has-account-label={entry.showLabel}
                class:selected={isSel}
                class:unavail={!entry.available}
                aria-label={fullLabel}
                title={entry.available ? fullLabel : `${fullLabel} (${entry.detail || 'not installed'})`}
                onclick={() => {
                  userOverrodeHarness = true;
                  selectedHarness = entry.harnessId;
                  selectedAccountId = entry.accountId;
                }}
                onkeydown={(e) => handleHarnessKeydown(e, idx)}
              >
                {#if entry.harnessId === 'agy'}
                  <img src={antigravityIcon} alt="" class="brand-icon" width="15" height="15" draggable="false" />
                {:else if entry.harnessId === 'claude'}
                  <img src={claudeIcon} alt="" class="brand-icon" width="15" height="15" draggable="false" />
                {:else}
                  <img src={codexIcon} alt="" class="brand-icon codex-icon" width="15" height="15" draggable="false" />
                {/if}
                {#if entry.showLabel}
                  <span class="harness-acc-label">{entry.accountLabel}</span>
                {/if}
              </button>
            {/each}
          </div>

          <!-- Owned Model dropdown -->
          <ApexSelect
            bind:value={selectedModel}
            ariaLabel="Model"
            compact={true}
            disabled={launching || modelOptions.length === 0}
            placeholder="Discovering models…"
            options={modelSelectOptions}
            onChange={() => {
              userOverrodeModel = true;
            }}
          />

          <!-- Owned Effort dropdown -->
          <ApexSelect
            bind:value={selectedEffort}
            ariaLabel="Effort"
            compact={true}
            disabled={launching}
            options={effortSelectOptions}
            onChange={() => {
              userOverrodeEffort = true;
            }}
          />

          {#if repoConfigActive}
            <span
              class="repo-cfg-badge"
              title="Default harness/model/effort pre-populated from repository static config"
            >
              Repo config
            </span>
          {/if}

          {#if selectedHarness === 'claude'}
            <button
              type="button"
              class="scope-btn"
              class:selected={ultracodeEnabled}
              disabled={launching}
              aria-pressed={ultracodeEnabled}
              title="Toggle Claude Ultracode (standing dynamic-workflow orchestration alongside any effort level)"
              onclick={() => (ultracodeEnabled = !ultracodeEnabled)}
            >
              Ultracode
            </button>
          {/if}

          {#if selectedHarness === 'agy'}
            <button
              type="button"
              class="scope-btn"
              class:selected={swarmEnabled}
              disabled={launching}
              aria-pressed={swarmEnabled}
              title="Start native Google Antigravity /swarm"
              onclick={() => (swarmEnabled = !swarmEnabled)}
            >
              Swarm
            </button>
          {/if}
        </div>

        <div class="controls-right">
          {#if client && (voiceStatus === null || voiceStatus.config.enabled)}
            <button
              type="button"
              class="launcher-mic-btn"
              class:recording={pttSnapshot.state === 'recording'}
              class:transcribing={pttSnapshot.state === 'transcribing'}
              aria-label="Hold to dictate (local whisper.cpp)"
              title="Hold to dictate (or hold Spacebar / Ctrl+Shift+Space)"
              onpointerdown={handleMicPointerDown}
              onpointerup={handleMicPointerUp}
              onpointerleave={handleMicPointerUp}
              onpointercancel={handleMicPointerUp}
            >
              {#if pttSnapshot.state === 'recording'}
                <span class="mic-rec-dot" aria-hidden="true"></span>
                <span>REC</span>
              {:else if pttSnapshot.state === 'transcribing'}
                <span>…</span>
              {:else}
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M12 1a3 3 0 0 0-3 3v8a3 3 0 0 0 6 0V4a3 3 0 0 0-3-3z"></path>
                  <path d="M19 10v2a7 7 0 0 1-14 0v-2"></path>
                  <line x1="12" y1="19" x2="12" y2="23"></line>
                  <line x1="8" y1="23" x2="16" y2="23"></line>
                </svg>
              {/if}
            </button>
          {/if}

          <button
            type="button"
            class="launch-send-btn"
            aria-label="Start session"
            title="Start session (Enter)"
            disabled={launching || (launchMode === 'workspace' && !selectedWorkspaceId)}
            onclick={() => void submitLaunch()}
          >
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <line x1="12" y1="19" x2="12" y2="5"></line>
              <polyline points="5 12 12 5 19 12"></polyline>
            </svg>
          </button>
        </div>
      </div>

      {#if launchError}
        <div class="err" role="alert">{launchError}</div>
      {/if}

      {#if slashMenuItems.length > 0}
        <div class="slash-menu" role="listbox" aria-label="Launcher commands">
          {#each slashMenuItems as item, idx (item.id)}
            <button
              type="button"
              role="option"
              aria-selected={idx === slashActiveIdx}
              class="slash-item"
              class:active={idx === slashActiveIdx}
              tabindex="-1"
              onmouseenter={() => (slashActiveIdx = idx)}
              onclick={() => {
                item.execute();
                promptEl?.focus();
              }}
            >
              <span class="slash-label" translate="no">{item.label}</span>
              <span class="slash-detail truncate">{item.detail}</span>
            </button>
          {/each}
        </div>
      {/if}
    </div>

    <!-- Refined recent threads quick-open list grouped by project -->
    <section class="quick-section" aria-label="Recent threads">
      <div class="section-head">
        <span class="section-title">Recent threads</span>
        {#if orderedThreads.length > 0}
          <span class="section-count">{orderedThreads.length}</span>
        {/if}
      </div>
      {#if groupedThreads.length === 0}
        <div class="empty-list">No active threads yet. Type a prompt above to start one.</div>
      {:else}
        <div class="thread-groups">
          {#each groupedThreads as group (group.key)}
            {@const isCollapsed = Boolean(collapsedThreadGroups[group.key])}
            {@const isActiveProject = !group.scratch && launchMode === 'workspace' && group.workspaceId === selectedWorkspaceId}
            <div class="thread-group" data-slot="thread-group" data-state={isCollapsed ? 'collapsed' : 'expanded'}>
              <button
                type="button"
                class="thread-group-head"
                aria-expanded={!isCollapsed}
                onclick={() => toggleThreadGroup(group.key)}
              >
                <svg
                  class="group-chevron"
                  class:collapsed={isCollapsed}
                  width="12"
                  height="12"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                  stroke-linecap="round"
                  stroke-linejoin="round"
                  aria-hidden="true"
                >
                  <polyline points="6 9 12 15 18 9"></polyline>
                </svg>
                {#if isActiveProject}
                  <span class="group-active-dot" aria-hidden="true"></span>
                {/if}
                <span class="group-name truncate">{group.label}</span>
                <span class="section-count">{group.threads.length}</span>
              </button>

              {#if !isCollapsed}
                <ul class="item-list">
                  {#each group.threads as rec (rec.info.threadId)}
                    {@const tid = rec.info.threadId}
                    {@const state = rec.session.runState}
                    <li class="thread-item">
                      <button
                        type="button"
                        class="list-btn"
                        onclick={() => onOpenThreadInPane(paneId, tid)}
                        oncontextmenu={(e) => {
                          openContextMenu(e, [
                            {
                              label: 'Open in Pane',
                              action: () => onOpenThreadInPane(paneId, tid),
                            },
                            {
                              label: 'Copy Thread ID',
                              action: () => copyText(tid),
                            },
                            ...(onArchiveThread || onCloseThread ? [{ kind: 'separator' as const }] : []),
                            ...(onArchiveThread
                              ? [
                                  {
                                    label: 'Archive Thread',
                                    action: () => void onArchiveThread(tid),
                                  },
                                ]
                              : []),
                            ...(onCloseThread
                              ? [
                                  {
                                    label: 'Delete Thread',
                                    danger: true,
                                    action: () => void onCloseThread(tid),
                                  },
                                ]
                              : []),
                          ]);
                        }}
                      >
                        <span class="dot state-{state}" aria-hidden="true"></span>
                        <span class="truncate item-name">{rec.info.title}</span>
                        <span class="badge" translate="no">{harnessBadge(rec.info.harness, agents)}</span>
                      </button>
                      {#if onArchiveThread || onCloseThread}
                        <div class="thread-item-actions">
                          {#if onArchiveThread}
                            <button
                              type="button"
                              class="row-action-btn"
                              title="Archive thread (keep history)"
                              aria-label={`Archive ${rec.info.title}`}
                              onclick={() => void onArchiveThread(tid)}
                            >
                              <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                                <polyline points="21 8 21 21 3 21 3 8"></polyline>
                                <rect x="1" y="3" width="22" height="5"></rect>
                                <line x1="10" y1="12" x2="14" y2="12"></line>
                              </svg>
                            </button>
                          {/if}
                          {#if onCloseThread}
                            <button
                              type="button"
                              class="row-action-btn danger"
                              title="Delete thread permanently"
                              aria-label={`Delete ${rec.info.title}`}
                              onclick={() => void onCloseThread(tid)}
                            >
                              <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                                <line x1="18" y1="6" x2="6" y2="18"></line>
                                <line x1="6" y1="6" x2="18" y2="18"></line>
                              </svg>
                            </button>
                          {/if}
                        </div>
                      {/if}
                    </li>
                  {/each}
                </ul>
              {/if}
            </div>
          {/each}
        </div>
      {/if}
    </section>
  </div>
</div>

<style>
  .launcher {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    display: flex;
    justify-content: center;
    padding: clamp(20px, 5vh, 52px) 24px 36px;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', 'Inter', system-ui, sans-serif);
  }

  .launcher-inner {
    width: 100%;
    max-width: 760px;
    display: flex;
    flex-direction: column;
    gap: 16px;
  }

  /* ── Segmented tab-type switcher ────────────────────────────────────── */
  .tab-type-bar {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    align-self: center;
    padding: 3px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
  }

  .tab-type-btn {
    padding: 5px 13px;
    font-size: 12px;
    font-weight: 500;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .tab-type-btn:hover:not(.selected) {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: transparent;
  }

  .tab-type-btn.selected {
    color: var(--fg);
    background: var(--bg-surface, var(--bg-elevated));
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    box-shadow: var(--shadow-xs, 0 1px 2px rgba(0, 0, 0, 0.14));
  }

  /* ── Session-mode option cards ──────────────────────────────────────── */
  .mode-cards {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 10px;
  }

  .mode-card-anchor {
    display: flex;
    width: 100%;
    min-width: 0;
  }

  .mode-card {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    width: 100%;
    min-width: 0;
    padding: 12px 12px;
    text-align: left;
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    color: var(--fg);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .mode-card:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .mode-card.selected {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 50%, transparent);
  }

  .mode-card-icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    border-radius: var(--radius-md, 8px);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-muted);
    flex-shrink: 0;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .mode-card.selected .mode-card-icon {
    background: color-mix(in srgb, var(--accent) 18%, transparent);
    color: var(--accent);
  }

  .mode-card-copy {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
    flex: 1;
  }

  .mode-card-title {
    font-size: 13px;
    font-weight: 550;
    line-height: 1.3;
    color: var(--fg);
  }

  .mode-card-sub {
    font-size: 11px;
    line-height: 1.35;
    color: var(--fg-muted);
  }

  /* ── Persistent Workspace Selection Box (0px shift across modes) ────── */
  .ws-picker-box {
    border-radius: var(--radius-lg, 12px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    padding: 10px 12px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      opacity var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .ws-picker-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    min-height: 18px;
  }

  .ws-picker-title-row {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .ws-picker-label {
    font-size: 11.5px;
    font-weight: 500;
    line-height: 18px;
    color: var(--fg-muted);
  }

  .ws-picker-status {
    font-size: 11px;
    line-height: 18px;
    color: var(--fg-dim);
    min-width: 0;
  }

  .ws-picker-status.mono {
    font-family: var(--font-mono);
  }

  .ws-picker-empty {
    font-size: 12px;
    line-height: 20px;
    color: var(--fg-dim);
    padding: 4px 2px;
  }

  .ws-picker-list {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(210px, 1fr));
    gap: 6px;
    max-height: 120px;
    overflow-y: auto;
    overscroll-behavior: contain;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .ws-picker-box[data-state='muted'] .ws-picker-list {
    opacity: 0.48;
  }

  .ws-picker-box[data-state='muted']:hover .ws-picker-list,
  .ws-picker-box[data-state='muted']:focus-within .ws-picker-list {
    opacity: 0.92;
  }

  .ws-picker-item {
    display: flex;
    align-items: center;
    gap: 9px;
    width: 100%;
    min-width: 0;
    padding: 7px 10px;
    text-align: left;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-elevated);
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .ws-picker-item:hover {
    background: var(--bg-hover);
    border-color: var(--border);
    color: var(--fg);
  }

  .ws-picker-item.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    color: var(--fg);
  }

  .ws-picker-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--fg-dim);
    opacity: 0.45;
    flex-shrink: 0;
  }

  .ws-picker-dot.active {
    background: var(--accent);
    opacity: 1;
  }

  .ws-picker-copy {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
    flex: 1;
  }

  .ws-picker-name {
    font-size: 12.5px;
    font-weight: 500;
    line-height: 1.3;
    color: var(--fg);
  }

  .ws-picker-meta {
    font-size: 10.5px;
    line-height: 1.3;
    color: var(--fg-dim);
  }

  .ws-picker-meta.mono {
    font-family: var(--font-mono);
  }

  /* ── Elevated hero prompt card ──────────────────────────────────────── */
  .prompt-card {
    position: relative;
    border: 1px solid var(--border);
    border-radius: var(--radius-xl, 14px);
    background: var(--bg-surface, var(--bg-elevated));
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
    padding: 14px 16px 12px;
    display: flex;
    flex-direction: column;
    gap: 10px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .prompt-card:focus-within {
    border-color: color-mix(in srgb, var(--accent) 55%, var(--border));
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent)),
      var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
  }

  .prompt-input-row {
    display: flex;
    flex-wrap: wrap;
    align-items: flex-start;
    gap: 6px;
  }

  /* Custom-shaped inline Agent-Caller boxed badge */
  .agent-caller-chip {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    height: 22px;
    padding: 0 5px 0 7px;
    border-radius: 5px;
    border: 1px solid color-mix(in srgb, var(--accent) 45%, transparent);
    border-left: 2.5px solid var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    color: var(--accent);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', 'Inter', system-ui, sans-serif);
    font-size: 12px;
    font-weight: 600;
    line-height: 1;
    letter-spacing: -0.01em;
    flex-shrink: 0;
    user-select: none;
  }

  .agent-caller-icon {
    flex-shrink: 0;
    color: var(--accent);
  }

  .agent-caller-name {
    color: var(--fg);
  }

  .agent-caller-rm {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 15px;
    height: 15px;
    padding: 0;
    border: 0;
    border-radius: var(--radius-xs, 4px);
    background: transparent;
    color: var(--fg-muted);
    font-size: 13px;
    line-height: 1;
    cursor: pointer;
    opacity: 0.65;
    touch-action: manipulation;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, ease),
      background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .agent-caller-chip:hover .agent-caller-rm,
  .agent-caller-rm:focus-visible {
    opacity: 1;
  }

  .agent-caller-rm:hover {
    background: color-mix(in srgb, var(--accent) 18%, transparent);
    color: var(--fg);
  }

  textarea {
    flex: 1 1 180px;
    min-width: 140px;
    min-height: 44px;
    max-height: 180px;
    resize: none;
    border: none;
    background: transparent;
    color: var(--fg);
    padding: 0;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', 'Inter', system-ui, sans-serif);
    font-size: 14px;
    line-height: 22px;
    outline: none;
  }

  textarea:focus,
  textarea:focus-visible {
    outline: none;
    border-color: transparent;
    background: transparent;
    box-shadow: none;
  }

  /* Floating non-shifting slash menu */
  .slash-menu {
    position: absolute;
    left: 0;
    right: 0;
    top: calc(100% + 6px);
    z-index: 40;
    display: flex;
    flex-direction: column;
    gap: 1px;
    border: 1px solid var(--border);
    border-radius: var(--radius-lg, 12px);
    background: var(--bg-surface, var(--bg-elevated));
    box-shadow: var(--shadow-lg, 0 16px 40px rgba(0, 0, 0, 0.42));
    padding: 4px;
    max-height: 230px;
    overflow-y: auto;
    overscroll-behavior: contain;
  }

  .slash-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    width: 100%;
    padding: 6px 9px;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg);
    text-align: left;
    font-size: 12.5px;
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .slash-item.active,
  .slash-item:hover {
    background: var(--bg-hover);
    border-color: transparent;
  }

  .slash-label {
    font-family: var(--font-mono);
    font-size: 12px;
    color: var(--accent);
    font-weight: 500;
    flex-shrink: 0;
  }

  .slash-detail {
    color: var(--fg-muted);
    font-size: 12px;
  }

  /* Rock-solid single-row controls toolbar */
  .controls-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding-top: 10px;
    border-top: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .controls-left {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
    flex: 1 1 auto;
    min-width: 0;
  }

  .controls-right {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .icon-group {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-wrap: wrap;
  }

  .harness-icon-btn {
    width: 28px;
    height: 28px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    background: transparent;
    border: 1px solid transparent;
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      opacity var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .harness-icon-btn:hover {
    background: var(--bg-hover);
    border-color: transparent;
  }

  .harness-icon-btn.selected {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 40%, transparent);
  }

  .harness-icon-btn.unavail {
    opacity: 0.45;
  }

  .harness-icon-btn.has-account-label {
    width: auto;
    padding: 0 8px;
    gap: 5px;
  }

  .harness-acc-label {
    font-size: 11.5px;
    font-weight: 500;
    color: var(--fg);
    max-width: 82px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .brand-icon {
    display: block;
    object-fit: contain;
  }

  :global(:root:not([data-color-scheme='light']):not([data-theme='light-tui']):not([data-theme='solarized-light']))
    .codex-icon {
    filter: invert(1) opacity(0.92);
  }

  .scope-btn {
    padding: 3px 9px;
    font-size: 11.5px;
    font-weight: 500;
    border-radius: var(--radius-pill, 999px);
    background: transparent;
    color: var(--fg-muted);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .scope-btn:hover:not(:disabled) {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: var(--border);
  }

  .scope-btn.selected {
    color: var(--accent);
    border-color: transparent;
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .repo-cfg-badge {
    font-size: 10.5px;
    font-weight: 500;
    padding: 2px 8px;
    border-radius: var(--radius-pill, 999px);
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    flex-shrink: 0;
  }

  /* Floating New Workspace dropdown menu */
  .ws-menu-anchor {
    position: relative;
  }

  .ws-dropdown-menu {
    position: absolute;
    right: 0;
    top: calc(100% + 6px);
    min-width: 280px;
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid var(--border);
    border-radius: var(--radius-lg, 12px);
    box-shadow: var(--shadow-lg, 0 16px 40px rgba(0, 0, 0, 0.42));
    padding: 5px;
    display: flex;
    flex-direction: column;
    gap: 2px;
    overscroll-behavior: contain;
    z-index: 70;
  }

  .ws-menu-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    width: 100%;
    padding: 7px 10px;
    background: transparent;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    color: var(--fg);
    text-align: left;
    font-size: 12.5px;
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .ws-menu-item.active,
  .ws-menu-item:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: transparent;
  }

  .ws-menu-hint {
    font-family: var(--font-mono);
    color: var(--fg-dim);
    font-size: 11px;
  }

  .ws-menu-form {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 6px;
  }

  .ws-menu-subhead {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 12px;
    font-weight: 500;
    color: var(--fg);
  }

  .ws-form-row {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .ws-input {
    flex: 1;
    min-width: 0;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm, 6px);
    background: var(--bg);
    color: var(--fg);
    padding: 6px 9px;
    font-family: inherit;
    font-size: 12.5px;
    transition: border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      box-shadow var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .ws-input.mono {
    font-family: var(--font-mono);
    font-size: 12px;
  }

  .ws-input:focus-visible {
    outline: none;
    border-color: var(--accent);
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .ws-submit-btn {
    padding: 6px 12px;
    font-size: 12px;
    font-weight: 500;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: var(--accent);
    color: var(--accent-fg, #fff);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      opacity var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .ws-submit-btn:hover:not(:disabled) {
    opacity: 0.9;
    border-color: transparent;
  }

  /* Mic & Launch action buttons */
  .launcher-mic-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    min-width: 28px;
    height: 28px;
    padding: 0 7px;
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-weight: 600;
    border-radius: var(--radius-pill, 999px);
    color: var(--fg-muted);
    border: 1px solid transparent;
    background: transparent;
    flex-shrink: 0;
    user-select: none;
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .launcher-mic-btn:hover {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: transparent;
  }

  .launcher-mic-btn.recording {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .launcher-mic-btn.transcribing {
    color: var(--accent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .mic-rec-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--err);
    animation: launcher-pulse 1s ease-in-out infinite;
  }

  @keyframes launcher-pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.35;
    }
  }

  .launch-send-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border: 1px solid transparent;
    border-radius: var(--radius-pill, 999px);
    background: var(--accent);
    color: var(--accent-fg, #fff);
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      opacity var(--dur-fast, 120ms) var(--ease-out, ease),
      transform var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .launch-send-btn:hover:not(:disabled) {
    opacity: 0.9;
    border-color: transparent;
  }

  .launch-send-btn:active:not(:disabled) {
    transform: scale(0.96);
  }

  .launch-send-btn:disabled {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    color: var(--fg-dim);
    opacity: 0.6;
    cursor: default;
  }

  .ghost-icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    padding: 0;
    border: 1px solid transparent;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    color: var(--fg-dim);
    cursor: pointer;
    flex-shrink: 0;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .ghost-icon-btn:hover {
    background: var(--bg-hover);
    border-color: transparent;
    color: var(--fg);
  }

  .launcher-voice-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 11px;
    border-radius: var(--radius-md, 8px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    font-size: 12px;
  }

  .launcher-voice-bar.recording {
    border-color: color-mix(in srgb, var(--accent) 40%, transparent);
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
  }

  .launcher-voice-bar.has-error {
    border-color: color-mix(in srgb, var(--err) 40%, transparent);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .launcher-voice-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--err);
    flex-shrink: 0;
    animation: launcher-pulse 1s ease-in-out infinite;
  }

  .launcher-voice-tag {
    font-family: var(--font-mono);
    font-size: 11px;
    color: var(--accent);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    flex-shrink: 0;
  }

  .launcher-voice-preview {
    flex: 1 1 auto;
    min-width: 0;
    color: var(--fg);
    font-style: italic;
  }

  .launcher-voice-err {
    flex: 1 1 auto;
    min-width: 0;
    color: var(--err);
  }

  .err {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    padding: 5px 10px;
    border-radius: var(--radius-sm, 6px);
    font-size: 12px;
  }

  /* ── Serene quick-open section ──────────────────────────────────────── */
  .quick-section {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .section-head {
    display: flex;
    align-items: center;
    gap: 7px;
    padding: 0 4px;
  }

  .section-title {
    color: var(--fg-muted);
    font-size: 11.5px;
    font-weight: 500;
  }

  .section-count {
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-variant-numeric: tabular-nums;
    color: var(--fg-dim);
  }

  .empty-list {
    padding: 12px 6px;
    color: var(--fg-dim);
    font-size: 12.5px;
  }

  .thread-groups {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .thread-group {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .thread-group-head {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    align-self: flex-start;
    max-width: 100%;
    padding: 3px 6px;
    border-radius: var(--radius-sm, 6px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    font-size: 11.5px;
    font-weight: 500;
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .thread-group-head:hover {
    background: var(--bg-hover);
    border-color: transparent;
    color: var(--fg);
  }

  .group-chevron {
    flex-shrink: 0;
    color: var(--fg-dim);
    transition: transform var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .group-chevron.collapsed {
    transform: rotate(-90deg);
  }

  .group-active-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--accent);
    flex-shrink: 0;
  }

  .group-name {
    min-width: 0;
  }

  .item-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  .thread-item {
    display: flex;
    align-items: center;
    gap: 4px;
    border-radius: var(--radius-md, 8px);
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .thread-item:hover {
    background: var(--bg-hover);
  }

  .list-btn {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 9px;
    text-align: left;
    padding: 8px 10px;
    border-radius: var(--radius-md, 8px);
    background: transparent;
    border: 1px solid transparent;
    cursor: pointer;
    touch-action: manipulation;
  }

  .list-btn:hover {
    background: transparent;
    border-color: transparent;
  }

  .item-name {
    color: var(--fg);
    font-size: 13px;
    font-weight: 450;
    flex: 1 1 auto;
    min-width: 0;
  }

  .thread-item-actions {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    padding-right: 6px;
    opacity: 0;
    transition: opacity var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .thread-item:hover .thread-item-actions,
  .thread-item:focus-within .thread-item-actions {
    opacity: 1;
  }

  @media (hover: none) {
    .thread-item-actions {
      opacity: 1;
    }
  }

  .row-action-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    padding: 0;
    border-radius: var(--radius-sm, 6px);
    background: transparent;
    border: 1px solid transparent;
    color: var(--fg-dim);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .row-action-btn:hover {
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    border-color: transparent;
    color: var(--fg);
  }

  .row-action-btn.danger:hover {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
  }

  .badge {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-muted);
    background: var(--bg-active, color-mix(in srgb, var(--fg) 8%, transparent));
    padding: 1px 7px;
    border-radius: var(--radius-pill, 999px);
    flex-shrink: 0;
  }

  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
    background: var(--fg-dim);
  }

  .dot.state-running,
  .dot.state-starting {
    background: var(--accent);
  }

  .dot.state-idle {
    background: var(--ok);
  }

  .dot.state-waiting-permission {
    background: var(--warn);
  }

  .dot.state-error {
    background: var(--err);
  }

  /* Focus-visible rings */
  .tab-type-btn:focus-visible,
  .mode-card:focus-visible,
  .ws-picker-item:focus-visible,
  .agent-caller-rm:focus-visible,
  .slash-item:focus-visible,
  .harness-icon-btn:focus-visible,
  .scope-btn:focus-visible,
  .ws-menu-item:focus-visible,
  .ws-submit-btn:focus-visible,
  .launcher-mic-btn:focus-visible,
  .launch-send-btn:focus-visible,
  .ghost-icon-btn:focus-visible,
  .thread-group-head:focus-visible,
  .list-btn:focus-visible,
  .row-action-btn:focus-visible {
    outline: none;
    box-shadow: var(--ring, 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent));
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  @media (prefers-reduced-motion: reduce) {
    .mic-rec-dot,
    .launcher-voice-dot {
      animation: none;
    }

    .tab-type-btn,
    .mode-card,
    .mode-card-icon,
    .ws-picker-box,
    .ws-picker-list,
    .ws-picker-item,
    .prompt-card,
    .agent-caller-rm,
    .slash-item,
    .harness-icon-btn,
    .scope-btn,
    .ws-menu-item,
    .ws-input,
    .ws-submit-btn,
    .launcher-mic-btn,
    .launch-send-btn,
    .ghost-icon-btn,
    .thread-group-head,
    .group-chevron,
    .thread-item,
    .thread-item-actions,
    .row-action-btn {
      transition: none;
    }
  }
</style>
