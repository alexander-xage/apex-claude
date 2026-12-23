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
  let commandNotice = $state<string | null>(null);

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
  let workspaceSelectOptions = $derived<ApexSelectOption[]>(
    workspaces.map((ws) => ({ value: ws.id, label: ws.name })),
  );
  let skillSelectOptions = $derived<ApexSelectOption[]>(
    repoSkills.map((s) => ({
      value: s.name,
      label: selectedSkills.includes(s.name) ? `✓ /${s.name}` : `/${s.name}`,
      detail: s.kind || undefined,
    })),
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

  function showNotice(msg: string): void {
    commandNotice = msg;
    launchError = null;
  }

  function toggleSkill(name: string): void {
    if (!name) return;
    if (selectedSkills.includes(name)) {
      selectedSkills = selectedSkills.filter((s) => s !== name);
      showNotice(`Skill − /${name}`);
    } else {
      selectedSkills = [...selectedSkills, name];
      showNotice(`Skill + /${name}`);
    }
  }

  // --- Interactive "/" in-tab slash command menu ---

  interface SlashMenuItem {
    id: string;
    label: string;
    detail: string;
    completion: string;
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
              showNotice(`Harness → ${a.name}`);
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
              showNotice(`Model → ${m.label}`);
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
              showNotice(`Effort → ${ef.label}`);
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
              showNotice(`Ultracode → ${ultracodeEnabled ? 'ON' : 'OFF'}`);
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
              showNotice('Swarm → ON');
            },
          },
          {
            value: 'off',
            detail: 'Disable native Antigravity /swarm',
            execute: () => {
              swarmEnabled = false;
              promptText = '';
              showNotice('Swarm → OFF');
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
      if (cmd === '/skill') {
        return repoSkills
          .filter(
            (s) =>
              !arg ||
              s.name.toLowerCase().includes(arg) ||
              (s.description ?? '').toLowerCase().includes(arg),
          )
          .slice(0, 12)
          .map((s) => ({
            id: `skill:${s.name}`,
            label: `/skill ${s.name}`,
            detail: selectedSkills.includes(s.name)
              ? 'selected · remove'
              : s.kind || 'pre-launch skill',
            completion: `/skill ${s.name}`,
            execute: () => {
              toggleSkill(s.name);
              promptText = '';
            },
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
              showNotice(`Workspace → ${w.name}`);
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
        id: 'cmd:skill',
        label: '/skill <name>',
        detail:
          repoSkills.length > 0
            ? `Pre-launch with Apex skill (${repoSkills.length} in repo)`
            : 'Pre-launch with Apex skill',
        completion: '/skill ',
        execute: () => {
          promptText = '/skill ';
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
          showNotice('Mode → Scratch');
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

    // Also allow typing `/<skillName>` directly for installed repo skills (e.g. `/orchestrator`, `/main`).
    const skillDirect: SlashMenuItem[] = repoSkills.map((s) => ({
      id: `direct-skill:${s.name}`,
      label: `/${s.name}`,
      detail: selectedSkills.includes(s.name)
        ? 'pre-selected skill (Enter to remove)'
        : `Apex skill${s.kind ? ` · ${s.kind}` : ''}`,
      completion: `/${s.name}`,
      execute: () => {
        toggleSkill(s.name);
        promptText = '';
      },
    }));

    const q = cmd.slice(1);
    return [...base, ...skillDirect].filter(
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
      showNotice('Mode → Scratch');
      return true;
    }
    if (cmd === '/ultracode') {
      if (selectedHarness !== 'claude') {
        selectedHarness = 'claude';
      }
      ultracodeEnabled = argLower === 'off' || argLower === 'false' ? false : argLower === 'on' || argLower === 'true' ? true : !ultracodeEnabled;
      promptText = '';
      showNotice(`Ultracode → ${ultracodeEnabled ? 'ON' : 'OFF'}`);
      return true;
    }
    if (cmd === '/swarm') {
      if (arg && isSwarmBoardCommand(arg)) {
        promptText = '';
        showNotice('Swarm tab opens automatically when an Antigravity thread starts a swarm.');
        return true;
      }
      if (!arg) {
        if (selectedHarness !== 'agy') {
          selectedHarness = 'agy';
        }
        swarmEnabled = !swarmEnabled;
        promptText = '';
        showNotice(`Swarm → ${swarmEnabled ? 'ON' : 'OFF'}`);
        return true;
      }
      if (argLower === 'on' || argLower === 'true') {
        selectedHarness = 'agy';
        swarmEnabled = true;
        promptText = '';
        showNotice('Swarm → ON');
        return true;
      }
      if (argLower === 'off' || argLower === 'false') {
        swarmEnabled = false;
        promptText = '';
        showNotice('Swarm → OFF');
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
        showNotice(`Harness → ${match.name}`);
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
        showNotice(`Model → ${match.label}`);
        return true;
      }
      userOverrodeModel = true;
      selectedModel = arg;
      promptText = '';
      showNotice(`Model → ${arg}`);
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
        showNotice(`Effort → ${match.label}`);
        return true;
      }
      launchError = `Unknown effort "${arg}". Available: ${effortOptions.map((e) => e.label).join(', ')}`;
      return true;
    }
    if (cmd === '/skill' && arg) {
      const match = repoSkills.find(
        (s) => s.name.toLowerCase() === argLower || s.name.toLowerCase().includes(argLower),
      );
      if (match) {
        toggleSkill(match.name);
        promptText = '';
        return true;
      }
      toggleSkill(arg);
      promptText = '';
      return true;
    }
    if ((cmd === '/workspace' || cmd === '/ws') && arg) {
      const match = workspaces.find((w) => w.name.toLowerCase().includes(argLower));
      if (match) {
        launchMode = 'workspace';
        selectedWorkspaceId = match.id;
        onSelectWorkspace(match.id);
        promptText = '';
        showNotice(`Workspace → ${match.name}`);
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
    if (tryExecuteDirectSlashCommand(trimmed)) {
      return;
    }
    const isScratch = launchMode === 'scratch';
    if (launching || (!isScratch && !selectedWorkspaceId)) return;
    launching = true;
    launchError = null;
    commandNotice = null;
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
        if (item) promptText = item.completion;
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

    <div class="launcher-hero">
      <h1 class="launcher-heading">
        {#if launchMode === 'scratch'}
          New scratch session
        {:else if selectedWorkspace}
          {selectedWorkspace.name}
        {:else}
          Start a session
        {/if}
      </h1>
      {#if launchMode === 'scratch'}
        <p class="launcher-subtitle">Ephemeral session without a bound workspace</p>
      {:else if selectedRepoRoot}
        <p class="launcher-subtitle mono truncate" title={selectedRepoRoot} translate="no">
          {selectedRepoRoot}
        </p>
      {:else}
        <p class="launcher-subtitle">Select or add a workspace to begin</p>
      {/if}
    </div>

    <!-- Elevated hero prompt card -->
    <div class="prompt-card" data-slot="launcher-prompt">
      {#if selectedSkills.length > 0}
        <div class="skill-chips" aria-label="Pre-launch skills">
          <span class="chips-label">Pre-launch</span>
          {#each selectedSkills as sk (sk)}
            <button
              type="button"
              class="skill-chip"
              title={`Remove /${sk}`}
              onclick={() => toggleSkill(sk)}
            >
              <span translate="no">/{sk}</span>
              <span class="chip-x" aria-hidden="true">×</span>
            </button>
          {/each}
        </div>
      {/if}

      <div class="prompt-input-row">
        <textarea
          bind:this={promptEl}
          bind:value={promptText}
          rows="2"
          placeholder="Ask anything, or type / for commands…"
          data-voice-composer="true"
          data-tui-autofocus
          aria-label="Prompt"
          disabled={launching}
          oninput={() => {
            slashMenuDismissed = false;
            slashActiveIdx = 0;
            commandNotice = null;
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

          <!-- Pre-launch Apex Skill picker -->
          {#if repoSkills.length > 0}
            <ApexSelect
              value=""
              ariaLabel="Pre-launch Apex skill"
              compact={true}
              disabled={launching}
              placeholder={selectedSkills.length > 0 ? `Skills (${selectedSkills.length})` : '+ Skill'}
              options={skillSelectOptions}
              onChange={(val) => toggleSkill(val)}
            />
          {/if}

          <span class="controls-sep" aria-hidden="true"></span>

          <!-- Scope & Workspace selector + owned "+ New" dropdown menu -->
          <div class="scope-group">
            <div class="scope-segment" role="group" aria-label="Session scope">
              <button
                type="button"
                class="scope-seg-btn"
                class:selected={launchMode === 'workspace'}
                aria-pressed={launchMode === 'workspace'}
                onclick={() => (launchMode = 'workspace')}
              >
                Workspace
              </button>
              <button
                type="button"
                class="scope-seg-btn"
                class:selected={launchMode === 'scratch'}
                aria-pressed={launchMode === 'scratch'}
                onclick={() => (launchMode = 'scratch')}
              >
                Scratch
              </button>
            </div>
            {#if launchMode === 'workspace' && workspaces.length > 0}
              <ApexSelect
                bind:value={selectedWorkspaceId}
                ariaLabel="Workspace"
                compact={true}
                disabled={launching}
                options={workspaceSelectOptions}
                onChange={(id) => {
                  if (id) onSelectWorkspace(id);
                }}
              />
            {/if}
            {#if onAddWorkspace || client || onOpenOnboarding}
              <div class="ws-menu-anchor" bind:this={wsMenuRootEl}>
                <button
                  type="button"
                  bind:this={wsMenuTriggerEl}
                  class="scope-btn"
                  class:selected={wsMenuOpen}
                  aria-haspopup="menu"
                  aria-expanded={wsMenuOpen}
                  title="Add or clone workspace"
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
                  + New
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
            {/if}
          </div>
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

      {#if commandNotice}
        <div class="cmd-notice" role="status" aria-live="polite">{commandNotice}</div>
      {/if}
      {#if launchError}
        <div class="err" role="alert">{launchError}</div>
      {/if}
    </div>

    <!-- Calm quick-switch workspaces strip -->
    {#if workspaces.length > 0}
      <section class="quick-section" aria-label="Workspaces">
        <div class="section-head">
          <span class="section-title">Workspaces</span>
          <span class="section-count">{workspaces.length}</span>
        </div>
        <div class="ws-chip-list">
          {#each workspaces as ws (ws.id)}
            {@const active = launchMode === 'workspace' && ws.id === selectedWorkspaceId}
            <button
              type="button"
              class="ws-chip"
              class:active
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
              <span class="ws-chip-dot" class:active aria-hidden="true"></span>
              <span class="truncate">{ws.name}</span>
            </button>
          {/each}
        </div>
      </section>
    {/if}

    <!-- Refined recent threads quick-open list -->
    <section class="quick-section" aria-label="Recent threads">
      <div class="section-head">
        <span class="section-title">Recent threads</span>
        {#if orderedThreads.length > 0}
          <span class="section-count">{orderedThreads.length}</span>
        {/if}
      </div>
      {#if orderedThreads.length === 0}
        <div class="empty-list">No active threads yet. Type a prompt above to start one.</div>
      {:else}
        <ul class="item-list">
          {#each orderedThreads as rec (rec.info.threadId)}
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
                {#if rec.info.scratch}
                  <span class="meta">scratch</span>
                {:else if workspaceNameById[rec.info.workspaceId]}
                  <span class="meta truncate">{workspaceNameById[rec.info.workspaceId]}</span>
                {/if}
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
    padding: clamp(28px, 7vh, 76px) 24px 40px;
    background: var(--bg);
    color: var(--fg);
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', 'Inter', system-ui, sans-serif);
  }

  .launcher-inner {
    width: 100%;
    max-width: 760px;
    display: flex;
    flex-direction: column;
    gap: 22px;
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

  /* ── Calm editorial hero header ─────────────────────────────────────── */
  .launcher-hero {
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    gap: 4px;
    min-width: 0;
  }

  .launcher-heading {
    margin: 0;
    font-size: 20px;
    font-weight: 500;
    letter-spacing: -0.02em;
    line-height: 1.25;
    color: var(--fg);
    text-wrap: balance;
  }

  .launcher-subtitle {
    margin: 0;
    max-width: 100%;
    font-size: 12px;
    color: var(--fg-dim);
  }

  .launcher-subtitle.mono {
    font-family: var(--font-mono);
    font-size: 11.5px;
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
    align-items: flex-start;
    gap: 8px;
  }

  textarea {
    flex: 1;
    min-width: 0;
    min-height: 54px;
    max-height: 180px;
    resize: none;
    border: none;
    background: transparent;
    color: var(--fg);
    padding: 2px 0;
    font-family: var(--font-sans, -apple-system, BlinkMacSystemFont, 'SF Pro Text', 'Inter', system-ui, sans-serif);
    font-size: 14px;
    line-height: 1.55;
    outline: none;
  }

  textarea:focus,
  textarea:focus-visible {
    outline: none;
    border-color: transparent;
    background: transparent;
  }

  /* Slash menu */
  .slash-menu {
    display: flex;
    flex-direction: column;
    gap: 1px;
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    border-radius: var(--radius-md, 8px);
    background: var(--bg-elevated);
    padding: 4px;
    max-height: 220px;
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

  /* Quiet pre-launch skill chips */
  .skill-chips {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .chips-label {
    font-size: 11px;
    font-weight: 500;
    color: var(--fg-dim);
  }

  .skill-chip {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 2px 9px;
    font-family: var(--font-mono);
    font-size: 11px;
    border-radius: var(--radius-pill, 999px);
    color: var(--accent);
    border: 1px solid transparent;
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .skill-chip:hover {
    background: color-mix(in srgb, var(--accent) 20%, transparent);
    border-color: transparent;
  }

  .chip-x {
    opacity: 0.7;
    font-size: 12px;
  }

  /* Controls toolbar */
  .controls-bar {
    display: flex;
    align-items: flex-end;
    justify-content: space-between;
    gap: 10px;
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

  .controls-sep {
    width: 1px;
    height: 16px;
    background: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    margin: 0 2px;
    flex-shrink: 0;
  }

  .controls-right {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .icon-group,
  .scope-group {
    display: inline-flex;
    align-items: center;
    gap: 5px;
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

  .scope-segment {
    display: inline-flex;
    align-items: center;
    padding: 2px;
    border-radius: var(--radius-sm, 6px);
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
  }

  .scope-seg-btn {
    padding: 2px 8px;
    font-size: 11.5px;
    font-weight: 500;
    border-radius: var(--radius-xs, 4px);
    border: 1px solid transparent;
    background: transparent;
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .scope-seg-btn:hover:not(.selected) {
    color: var(--fg);
    background: var(--bg-hover);
    border-color: transparent;
  }

  .scope-seg-btn.selected {
    color: var(--fg);
    background: var(--bg-surface, var(--bg-elevated));
    border-color: var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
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

  /* "+ New" workspace dropdown menu */
  .ws-menu-anchor {
    position: relative;
    display: inline-flex;
  }

  .ws-dropdown-menu {
    position: absolute;
    right: 0;
    top: calc(100% + 6px);
    min-width: 270px;
    background: var(--bg-surface, var(--bg-elevated));
    border: 1px solid var(--border);
    border-radius: var(--radius-lg, 12px);
    box-shadow: var(--shadow-md, 0 8px 24px rgba(0, 0, 0, 0.32));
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

  .cmd-notice {
    color: var(--ok);
    background: var(--ok-soft, color-mix(in srgb, var(--ok) 12%, transparent));
    padding: 5px 10px;
    border-radius: var(--radius-sm, 6px);
    font-size: 12px;
  }

  .err {
    color: var(--err);
    background: var(--err-soft, color-mix(in srgb, var(--err) 12%, transparent));
    padding: 5px 10px;
    border-radius: var(--radius-sm, 6px);
    font-size: 12px;
  }

  /* ── Serene quick-open sections (no boxy control-panel grid) ────────── */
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

  .ws-chip-list {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
  }

  .ws-chip {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    max-width: 220px;
    padding: 5px 12px;
    font-size: 12.5px;
    font-weight: 450;
    border-radius: var(--radius-pill, 999px);
    border: 1px solid var(--border-subtle, color-mix(in srgb, var(--border) 55%, transparent));
    background: var(--bg-subtle, color-mix(in srgb, var(--bg-elevated) 55%, var(--bg)));
    color: var(--fg-muted);
    cursor: pointer;
    touch-action: manipulation;
    transition: background-color var(--dur-fast, 120ms) var(--ease-out, ease),
      border-color var(--dur-fast, 120ms) var(--ease-out, ease),
      color var(--dur-fast, 120ms) var(--ease-out, ease);
  }

  .ws-chip:hover {
    background: var(--bg-hover);
    border-color: var(--border);
    color: var(--fg);
  }

  .ws-chip.active {
    background: var(--accent-soft, color-mix(in srgb, var(--accent) 12%, transparent));
    border-color: color-mix(in srgb, var(--accent) 35%, transparent);
    color: var(--fg);
  }

  .ws-chip-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--fg-dim);
    opacity: 0.45;
    flex-shrink: 0;
  }

  .ws-chip-dot.active {
    background: var(--accent);
    opacity: 1;
  }

  .empty-list {
    padding: 12px 6px;
    color: var(--fg-dim);
    font-size: 12.5px;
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

  .meta {
    color: var(--fg-dim);
    font-size: 11.5px;
    max-width: 130px;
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
  .slash-item:focus-visible,
  .skill-chip:focus-visible,
  .harness-icon-btn:focus-visible,
  .scope-seg-btn:focus-visible,
  .scope-btn:focus-visible,
  .ws-menu-item:focus-visible,
  .ws-submit-btn:focus-visible,
  .launcher-mic-btn:focus-visible,
  .launch-send-btn:focus-visible,
  .ghost-icon-btn:focus-visible,
  .ws-chip:focus-visible,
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
    .prompt-card,
    .slash-item,
    .skill-chip,
    .harness-icon-btn,
    .scope-seg-btn,
    .scope-btn,
    .ws-menu-item,
    .ws-input,
    .ws-submit-btn,
    .launcher-mic-btn,
    .launch-send-btn,
    .ghost-icon-btn,
    .ws-chip,
    .thread-item,
    .thread-item-actions,
    .row-action-btn {
      transition: none;
    }
  }
</style>
