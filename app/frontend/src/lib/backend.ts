import type {
  AddWorkspaceRequest,
  AgentInfo,
  AgentLedger,
  AgySwarmLogEntry,
  AgySwarmMember,
  AgySwarmMemberState,
  AgySwarmPlan,
  AgySwarmPlanThread,
  AgySwarmPost,
  AgySwarmScreenshot,
  AgySwarmSnapshot,
  ApexChangedEvent,
  ApexChangedScope,
  ApexErrorCode,
  ApexRepoOverview,
  BrowserConsoleEntry,
  BrowserDOMRef,
  BrowserFileImportRequest,
  BrowserFillAuthCodeResult,
  BrowserFillLoginResult,
  BrowserHumanEvent,
  BrowserImportPreview,
  BrowserImportPreviewEntry,
  BrowserImportRequest,
  BrowserImportResult,
  BrowserInputMode,
  BrowserMCPConfig,
  BrowserMCPStatus,
  BrowserNavigateResult,
  BrowserNetworkEntry,
  BrowserOpenEvent,
  BrowserRect,
  BrowserScreenshotResult,
  BrowserSnapshotResult,
  BrowserStatus,
  BrowserTabInfo,
  BrowserVaultMatch,
  BundledHelperBinary,
  CloneWorkspaceRequest,
  CreateThreadRequest,
  DetectedBrowser,
  DiffFileStat,
  DirEntry,
  DirListing,
  DiscoveredBrowserCSV,
  DiscoveredDotEnvFile,
  DotEnvImportPreview,
  DotEnvImportRequest,
  DotEnvImportResult,
  DotEnvPreviewEntry,
  EnvAttachResult,
  EnvGitStatus,
  EnvGitStatusEntry,
  EnvironmentDiscovery,
  EnvironmentMountSpec,
  EnvironmentProbeResult,
  EnvironmentState,
  EnvironmentStatus,
  EnvPathMapResult,
  FileEntryKind,
  FileMatch,
  FilePreview,
  GitPolicy,
  GitPolicyRow,
  GlobalMCPServer,
  HarnessAccount,
  HarnessHealth,
  HarnessHealthStatus,
  HelperBootstrapResult,
  HelperBundleInfo,
  HelperMode,
  HostKeyPolicy,
  LaunchBrowserExportResult,
  ManagedHarnessStatus,
  MCPTransport,
  ModelRepositorySnapshot,
  OpenFileEvent,
  SignInResult,
  LedgerCounts,
  LedgerItem,
  LedgerItemDetail,
  LedgerItemList,
  MergeWorkerRequest,
  MergeWorkerResult,
  OffloadApexStateRequest,
  OffloadApexStateResult,
  OnboardProjectRequest,
  OnboardProjectResult,
  ParsedApexError,
  PermissionResponse,
  ProjectConfig,
  ProjectConfigSnapshot,
  ProjectDefaultsConfig,
  ProjectDirectoriesConfig,
  ProjectEnvTarget,
  ProjectEnvironmentConfig,
  ProjectInspection,
  ProjectMeta,
  ProjectSandboxConfig,
  ProjectWorkflowMode,
  PromptDeliveryMode,
  PruneWorkersResult,
  QueuedPromptItem,
  RedockEvent,
  RedockReason,
  RelocateMode,
  RelocateWorkspaceRequest,
  RelocateWorkspaceResult,
  RemoveWorkerRequest,
  ResolveVaultRequestInput,
  ResolveVaultRequestResult,
  RunState,
  SandboxCapabilities,
  SandboxMode,
  SandboxNetworkPolicy,
  SaveProjectConfigRequest,
  SessionEvent,
  SessionSnapshot,
  SettingsNavigateEvent,
  ShellCommandResult,
  SkillDetail,
  SkillListResult,
  SkillSummary,
  SpawnWorkerRequest,
  SubmitPromptResult,
  TartVMInfo,
  ThreadHistoryPage,
  ThreadInfo,
  ThreadRoster,
  TiersDoc,
  TiersTable,
  TranscribeAudioRequest,
  TranscriptResult,
  UIPrefs,
  UIState,
  VaultAuditEntry,
  VaultAuthCodeResult,
  VaultCredentialDetail,
  VaultCredentialInput,
  VaultCredentialKind,
  VaultCredentialSummary,
  VaultEntryRequest,
  VaultMCPConfig,
  VaultMCPStatus,
  VaultOTPAuthParams,
  VaultStatus,
  VoiceConfig,
  VoiceModelInfo,
  VoiceStatus,
  WindowInfo,
  WindowKind,
  WorkerCounts,
  WorkerDiff,
  WorkerInfo,
  WorkerListResult,
  WorkingTreeDiff,
  WorkingTreeFile,
  WorktreeState,
  Workspace,
  WorkspaceInfo,
  WorkspaceKind,
  WorkspaceRepoInfo,
  WSLDistroInfo,
} from './types';
import { normalizeUIPrefsValue } from './prefs';

export const APP_SERVICE_FQN = 'apex/app/internal/shell.AppService';
export const SESSION_SERVICE_FQN = 'apex/app/internal/shell.SessionService';
export const WORKSPACE_SERVICE_FQN = 'apex/app/internal/shell.WorkspaceService';
export const APEX_SERVICE_FQN = 'apex/app/internal/shell.ApexService';
export const HARNESS_SERVICE_FQN = 'apex/app/internal/shell.HarnessService';
export const VAULT_SERVICE_FQN = 'apex/app/internal/shell.VaultService';
export const BROWSER_SERVICE_FQN = 'apex/app/internal/shell.BrowserService';
export const ENV_SERVICE_FQN = 'apex/app/internal/shell.EnvService';
export const VOICE_SERVICE_FQN = 'apex/app/internal/shell.VoiceService';

export const VOICE_METHODS = {
  status: `${VOICE_SERVICE_FQN}.Status`,
  updateConfig: `${VOICE_SERVICE_FQN}.UpdateConfig`,
  installEngine: `${VOICE_SERVICE_FQN}.InstallEngine`,
  downloadModel: `${VOICE_SERVICE_FQN}.DownloadModel`,
  warmUp: `${VOICE_SERVICE_FQN}.WarmUp`,
  transcribeAudio: `${VOICE_SERVICE_FQN}.TranscribeAudio`,
} as const;

export const ENV_METHODS = {
  discoverEnvironments: `${ENV_SERVICE_FQN}.DiscoverEnvironments`,
  getEnvironmentStatus: `${ENV_SERVICE_FQN}.GetEnvironmentStatus`,
  listEnvironmentStatuses: `${ENV_SERVICE_FQN}.ListEnvironmentStatuses`,
  startEnvironment: `${ENV_SERVICE_FQN}.StartEnvironment`,
  stopEnvironment: `${ENV_SERVICE_FQN}.StopEnvironment`,
  probeEnvironment: `${ENV_SERVICE_FQN}.ProbeEnvironment`,
  attachEnvironmentShell: `${ENV_SERVICE_FQN}.AttachEnvironmentShell`,
  mapEnvironmentPath: `${ENV_SERVICE_FQN}.MapEnvironmentPath`,
  getEnvironmentGitStatus: `${ENV_SERVICE_FQN}.GetEnvironmentGitStatus`,
  getHelperBundleStatus: `${ENV_SERVICE_FQN}.GetHelperBundleStatus`,
  bootstrapEnvironmentHelper: `${ENV_SERVICE_FQN}.BootstrapEnvironmentHelper`,
  getSandboxCapabilities: `${ENV_SERVICE_FQN}.GetSandboxCapabilities`,
} as const;

export const BROWSER_METHODS = {
  getBrowserStatus: `${BROWSER_SERVICE_FQN}.GetBrowserStatus`,
  getBrowserMCPStatus: `${BROWSER_SERVICE_FQN}.GetBrowserMCPStatus`,
  updateBrowserMCPConfig: `${BROWSER_SERVICE_FQN}.UpdateBrowserMCPConfig`,
  rotateBrowserExternalToken: `${BROWSER_SERVICE_FQN}.RotateBrowserExternalToken`,
  listTabs: `${BROWSER_SERVICE_FQN}.ListTabs`,
  openTab: `${BROWSER_SERVICE_FQN}.OpenTab`,
  closeTab: `${BROWSER_SERVICE_FQN}.CloseTab`,
  navigate: `${BROWSER_SERVICE_FQN}.Navigate`,
  getSnapshot: `${BROWSER_SERVICE_FQN}.GetSnapshot`,
  getConsole: `${BROWSER_SERVICE_FQN}.GetConsole`,
  getNetwork: `${BROWSER_SERVICE_FQN}.GetNetwork`,
  setInputMode: `${BROWSER_SERVICE_FQN}.SetInputMode`,
  resumeAgent: `${BROWSER_SERVICE_FQN}.ResumeAgent`,
  fillVaultLoginUI: `${BROWSER_SERVICE_FQN}.FillVaultLoginUI`,
  fillVaultAuthCodeUI: `${BROWSER_SERVICE_FQN}.FillVaultAuthCodeUI`,
  captureScreenshot: `${BROWSER_SERVICE_FQN}.CaptureScreenshot`,
  setNativeWindowVisible: `${BROWSER_SERVICE_FQN}.SetNativeWindowVisible`,
  syncEmbeddedBounds: `${BROWSER_SERVICE_FQN}.SyncEmbeddedBounds`,
  toggleDevTools: `${BROWSER_SERVICE_FQN}.ToggleDevTools`,
} as const;

export const VAULT_METHODS = {
  listCredentials: `${VAULT_SERVICE_FQN}.ListCredentials`,
  revealCredential: `${VAULT_SERVICE_FQN}.RevealCredential`,
  saveCredential: `${VAULT_SERVICE_FQN}.SaveCredential`,
  deleteCredential: `${VAULT_SERVICE_FQN}.DeleteCredential`,
  parseOTPAuthURI: `${VAULT_SERVICE_FQN}.ParseOTPAuthURI`,
  getLiveAuthCode: `${VAULT_SERVICE_FQN}.GetLiveAuthCode`,
  listAudit: `${VAULT_SERVICE_FQN}.ListAudit`,
  getVaultStatus: `${VAULT_SERVICE_FQN}.GetVaultStatus`,
  getVaultMCPStatus: `${VAULT_SERVICE_FQN}.GetVaultMCPStatus`,
  updateVaultMCPConfig: `${VAULT_SERVICE_FQN}.UpdateVaultMCPConfig`,
  rotateExternalToken: `${VAULT_SERVICE_FQN}.RotateExternalToken`,
  previewBrowserImport: `${VAULT_SERVICE_FQN}.PreviewBrowserImport`,
  importBrowserPasswords: `${VAULT_SERVICE_FQN}.ImportBrowserPasswords`,
  detectBrowsers: `${VAULT_SERVICE_FQN}.DetectBrowsers`,
  scanBrowserExports: `${VAULT_SERVICE_FQN}.ScanBrowserExports`,
  launchBrowserExport: `${VAULT_SERVICE_FQN}.LaunchBrowserExport`,
  previewBrowserImportFile: `${VAULT_SERVICE_FQN}.PreviewBrowserImportFile`,
  importBrowserPasswordFile: `${VAULT_SERVICE_FQN}.ImportBrowserPasswordFile`,
  scanDotEnvFiles: `${VAULT_SERVICE_FQN}.ScanDotEnvFiles`,
  previewDotEnv: `${VAULT_SERVICE_FQN}.PreviewDotEnv`,
  previewDotEnvFile: `${VAULT_SERVICE_FQN}.PreviewDotEnvFile`,
  importDotEnv: `${VAULT_SERVICE_FQN}.ImportDotEnv`,
  listPendingRequests: `${VAULT_SERVICE_FQN}.ListPendingRequests`,
  resolvePendingRequest: `${VAULT_SERVICE_FQN}.ResolvePendingRequest`,
} as const;

export const HARNESS_METHODS = {
  listHarnesses: `${HARNESS_SERVICE_FQN}.ListHarnesses`,
  installHarness: `${HARNESS_SERVICE_FQN}.InstallHarness`,
  uninstallHarness: `${HARNESS_SERVICE_FQN}.UninstallHarness`,
  addAccount: `${HARNESS_SERVICE_FQN}.AddAccount`,
  setActiveAccount: `${HARNESS_SERVICE_FQN}.SetActiveAccount`,
  removeAccount: `${HARNESS_SERVICE_FQN}.RemoveAccount`,
  setAccountAPIKey: `${HARNESS_SERVICE_FQN}.SetAccountAPIKey`,
  launchAccountSignIn: `${HARNESS_SERVICE_FQN}.LaunchAccountSignIn`,
  listModels: `${HARNESS_SERVICE_FQN}.ListModels`,
  discoverModels: `${HARNESS_SERVICE_FQN}.DiscoverModels`,
  setModelEnabled: `${HARNESS_SERVICE_FQN}.SetModelEnabled`,
  addCustomModel: `${HARNESS_SERVICE_FQN}.AddCustomModel`,
  removeCustomModel: `${HARNESS_SERVICE_FQN}.RemoveCustomModel`,
} as const;

export const METHODS = {
  getWorkspaceInfo: `${APP_SERVICE_FQN}.GetWorkspaceInfo`,
  listWindows: `${APP_SERVICE_FQN}.ListWindows`,
  spawnSecondaryWindow: `${APP_SERVICE_FQN}.SpawnSecondaryWindow`,
  openSettingsWindow: `${APP_SERVICE_FQN}.OpenSettingsWindow`,
  focusWindow: `${APP_SERVICE_FQN}.FocusWindow`,
  closeWindow: `${APP_SERVICE_FQN}.CloseWindow`,
  minimizeWindow: `${APP_SERVICE_FQN}.MinimizeWindow`,
  toggleMaximizeWindow: `${APP_SERVICE_FQN}.ToggleMaximizeWindow`,
  quitApp: `${APP_SERVICE_FQN}.QuitApp`,
  detachThread: `${APP_SERVICE_FQN}.DetachThread`,
  redockThread: `${APP_SERVICE_FQN}.RedockThread`,
  focusThreadWindow: `${APP_SERVICE_FQN}.FocusThreadWindow`,
  getUIState: `${APP_SERVICE_FQN}.GetUIState`,
  saveLayout: `${APP_SERVICE_FQN}.SaveLayout`,
  saveWindowLayout: `${APP_SERVICE_FQN}.SaveWindowLayout`,
  saveUIPrefs: `${APP_SERVICE_FQN}.SaveUIPrefs`,
  listMCPServers: `${APP_SERVICE_FQN}.ListMCPServers`,
  saveMCPServer: `${APP_SERVICE_FQN}.SaveMCPServer`,
  toggleMCPServer: `${APP_SERVICE_FQN}.ToggleMCPServer`,
  deleteMCPServer: `${APP_SERVICE_FQN}.DeleteMCPServer`,
} as const;

export const SESSION_METHODS = {
  listAgents: `${SESSION_SERVICE_FQN}.ListAgents`,
  checkHarnessHealth: `${SESSION_SERVICE_FQN}.CheckHarnessHealth`,
  listThreads: `${SESSION_SERVICE_FQN}.ListThreads`,
  createThread: `${SESSION_SERVICE_FQN}.CreateThread`,
  resumeThread: `${SESSION_SERVICE_FQN}.ResumeThread`,
  restartThread: `${SESSION_SERVICE_FQN}.RestartThread`,
  stopThread: `${SESSION_SERVICE_FQN}.StopThread`,
  archiveThread: `${SESSION_SERVICE_FQN}.ArchiveThread`,
  unarchiveThread: `${SESSION_SERVICE_FQN}.UnarchiveThread`,
  closeThread: `${SESSION_SERVICE_FQN}.CloseThread`,
  renameThread: `${SESSION_SERVICE_FQN}.RenameThread`,
  sendPrompt: `${SESSION_SERVICE_FQN}.SendPrompt`,
  sendPromptWithFiles: `${SESSION_SERVICE_FQN}.SendPromptWithFiles`,
  submitPrompt: `${SESSION_SERVICE_FQN}.SubmitPrompt`,
  runShellCommand: `${SESSION_SERVICE_FQN}.RunShellCommand`,
  cancelShellCommand: `${SESSION_SERVICE_FQN}.CancelShellCommand`,
  updateQueuedPrompt: `${SESSION_SERVICE_FQN}.UpdateQueuedPrompt`,
  removeQueuedPrompt: `${SESSION_SERVICE_FQN}.RemoveQueuedPrompt`,
  clearPromptQueue: `${SESSION_SERVICE_FQN}.ClearPromptQueue`,
  resumePromptQueue: `${SESSION_SERVICE_FQN}.ResumePromptQueue`,
  listThreadFiles: `${SESSION_SERVICE_FQN}.ListThreadFiles`,
  cancelTurn: `${SESSION_SERVICE_FQN}.CancelTurn`,
  respondPermission: `${SESSION_SERVICE_FQN}.RespondPermission`,
  setMode: `${SESSION_SERVICE_FQN}.SetMode`,
  setModel: `${SESSION_SERVICE_FQN}.SetModel`,
  setConfigOption: `${SESSION_SERVICE_FQN}.SetConfigOption`,
  setUltracode: `${SESSION_SERVICE_FQN}.SetUltracode`,
  clearEvents: `${SESSION_SERVICE_FQN}.ClearEvents`,
  getThreadSnapshot: `${SESSION_SERVICE_FQN}.GetThreadSnapshot`,
  loadThreadHistory: `${SESSION_SERVICE_FQN}.LoadThreadHistory`,
  getAgySwarm: `${SESSION_SERVICE_FQN}.GetAgySwarm`,
  listAgySwarms: `${SESSION_SERVICE_FQN}.ListAgySwarms`,
  getAgySwarmMemberLog: `${SESSION_SERVICE_FQN}.GetAgySwarmMemberLog`,
  getAgyConversationLog: `${SESSION_SERVICE_FQN}.GetAgyConversationLog`,
} as const;

export const WORKSPACE_METHODS = {
  listWorkspaces: `${WORKSPACE_SERVICE_FQN}.ListWorkspaces`,
  addWorkspace: `${WORKSPACE_SERVICE_FQN}.AddWorkspace`,
  pickFolder: `${WORKSPACE_SERVICE_FQN}.PickFolder`,
  cloneWorkspace: `${WORKSPACE_SERVICE_FQN}.CloneWorkspace`,
  inspectProjectPath: `${WORKSPACE_SERVICE_FQN}.InspectProjectPath`,
  onboardProject: `${WORKSPACE_SERVICE_FQN}.OnboardProject`,
  relocateWorkspace: `${WORKSPACE_SERVICE_FQN}.RelocateWorkspace`,
  removeWorkspace: `${WORKSPACE_SERVICE_FQN}.RemoveWorkspace`,
  pinWorkspace: `${WORKSPACE_SERVICE_FQN}.PinWorkspace`,
  renameWorkspace: `${WORKSPACE_SERVICE_FQN}.RenameWorkspace`,
  setActiveWorkspace: `${WORKSPACE_SERVICE_FQN}.SetActiveWorkspace`,
  getActiveWorkspace: `${WORKSPACE_SERVICE_FQN}.GetActiveWorkspace`,
  listDirectory: `${WORKSPACE_SERVICE_FQN}.ListDirectory`,
  readFilePreview: `${WORKSPACE_SERVICE_FQN}.ReadFilePreview`,
  listWorkspaceDirectory: `${WORKSPACE_SERVICE_FQN}.ListWorkspaceDirectory`,
  readWorkspaceFilePreview: `${WORKSPACE_SERVICE_FQN}.ReadWorkspaceFilePreview`,
} as const;

export const APEX_METHODS = {
  getRepoOverview: `${APEX_SERVICE_FQN}.GetRepoOverview`,
  getProjectConfig: `${APEX_SERVICE_FQN}.GetProjectConfig`,
  saveProjectConfig: `${APEX_SERVICE_FQN}.SaveProjectConfig`,
  offloadApexState: `${APEX_SERVICE_FQN}.OffloadApexState`,
  listLedgerItems: `${APEX_SERVICE_FQN}.ListLedgerItems`,
  getLedgerItem: `${APEX_SERVICE_FQN}.GetLedgerItem`,
  addLedgerItem: `${APEX_SERVICE_FQN}.AddLedgerItem`,
  startLedgerItem: `${APEX_SERVICE_FQN}.StartLedgerItem`,
  closeLedgerItem: `${APEX_SERVICE_FQN}.CloseLedgerItem`,
  reopenLedgerItem: `${APEX_SERVICE_FQN}.ReopenLedgerItem`,
  retitleLedgerItem: `${APEX_SERVICE_FQN}.RetitleLedgerItem`,
  listWorkers: `${APEX_SERVICE_FQN}.ListWorkers`,
  getWorker: `${APEX_SERVICE_FQN}.GetWorker`,
  spawnWorker: `${APEX_SERVICE_FQN}.SpawnWorker`,
  getWorkerDiff: `${APEX_SERVICE_FQN}.GetWorkerDiff`,
  mergeWorker: `${APEX_SERVICE_FQN}.MergeWorker`,
  removeWorker: `${APEX_SERVICE_FQN}.RemoveWorker`,
  pruneWorkers: `${APEX_SERVICE_FQN}.PruneWorkers`,
  listSkills: `${APEX_SERVICE_FQN}.ListSkills`,
  getSkill: `${APEX_SERVICE_FQN}.GetSkill`,
  watchRepo: `${APEX_SERVICE_FQN}.WatchRepo`,
  unwatchRepo: `${APEX_SERVICE_FQN}.UnwatchRepo`,
} as const;

export const EVENT_AGY_SWARM_CHANGED = 'swarm:changed';
export const EVENT_VAULT_CHANGED = 'vault:changed';
export const EVENT_VAULT_CONFIG_CHANGED = 'vault:config-changed';
export const EVENT_VAULT_REQUESTS_CHANGED = 'vault:requests-changed';
export const EVENT_BROWSER_CHANGED = 'browser:changed';
export const EVENT_BROWSER_OPEN = 'browser:open';
export const EVENT_BROWSER_HUMAN_REQUIRED = 'browser:human-required';
export const EVENT_BROWSER_CONFIG_CHANGED = 'browser:config-changed';
export const EVENT_ENVIRONMENT_CHANGED = 'env:changed';
export const EVENT_VOICE_STATUS = 'voice:status';
export const EVENT_SETTINGS_NAVIGATE = 'settings:navigate';

export const EVENTS = {
  windowsChanged: 'windows:changed',
  windowRedocked: 'window:redocked',
  settingsNavigate: EVENT_SETTINGS_NAVIGATE,
  sessionEvent: 'session:event',
  threadsChanged: 'threads:changed',
  workspacesChanged: 'workspaces:changed',
  apexChanged: 'apex:changed',
  uiPrefsChanged: 'ui:prefs-changed',
  openFile: 'ui:open-file',
  harnessesChanged: 'harnesses:changed',
  modelsChanged: 'models:changed',
  mcpServersChanged: 'mcp:servers-changed',
  swarmChanged: EVENT_AGY_SWARM_CHANGED,
  vaultChanged: EVENT_VAULT_CHANGED,
  vaultConfigChanged: EVENT_VAULT_CONFIG_CHANGED,
  vaultRequestsChanged: EVENT_VAULT_REQUESTS_CHANGED,
  browserChanged: EVENT_BROWSER_CHANGED,
  browserOpen: EVENT_BROWSER_OPEN,
  browserHumanRequired: EVENT_BROWSER_HUMAN_REQUIRED,
  browserConfigChanged: EVENT_BROWSER_CONFIG_CHANGED,
  environmentChanged: EVENT_ENVIRONMENT_CHANGED,
  voiceStatus: EVENT_VOICE_STATUS,
} as const;

export interface ApexRPCConfig {
  rpcUrl: string;
  wsUrl: string;
  token: string;
}

declare global {
  interface Window {
    __APEX_RPC__?: Readonly<ApexRPCConfig>;
  }
}

export interface WailsAdapter {
  callByName(methodName: string, ...args: unknown[]): Promise<unknown>;
  onEvent(eventName: string, callback: (event: { data: unknown }) => void): () => void;
}

export interface RPCTransport {
  call(methodName: string, ...args: unknown[]): Promise<unknown>;
  onEvent(eventName: string, callback: (event: { data: unknown }) => void): () => void;
}

export type BackendAdapterInput = WailsAdapter | RPCTransport;

export interface BackendClient {
  // AppService (CP0 + CP3)
  getWorkspaceInfo(): Promise<WorkspaceInfo>;
  listWindows(): Promise<WindowInfo[]>;
  spawnSecondaryWindow(title: string): Promise<WindowInfo>;
  openSettingsWindow(tab?: string): Promise<WindowInfo>;
  focusWindow(id: string): Promise<void>;
  closeWindow(id: string): Promise<void>;
  minimizeWindow(id: string): Promise<void>;
  toggleMaximizeWindow(id: string): Promise<void>;
  quitApp(): Promise<void>;
  detachThread(threadId: string): Promise<WindowInfo>;
  redockThread(threadId: string): Promise<void>;
  focusThreadWindow(threadId: string): Promise<void>;
  getUIState(): Promise<UIState>;
  saveLayout(layoutJson: string): Promise<void>;
  saveWindowLayout(windowId: string, layoutJson: string): Promise<void>;
  saveUIPrefs(prefs: UIPrefs): Promise<void>;
  listMCPServers(): Promise<GlobalMCPServer[]>;
  saveMCPServer(server: GlobalMCPServer): Promise<GlobalMCPServer[]>;
  toggleMCPServer(id: string, enabled: boolean): Promise<GlobalMCPServer[]>;
  deleteMCPServer(id: string): Promise<GlobalMCPServer[]>;
  onWindowsChanged(handler: (windows: WindowInfo[]) => void): () => void;
  onWindowRedocked(handler: (event: RedockEvent) => void): () => void;
  onSettingsNavigate(handler: (event: SettingsNavigateEvent) => void): () => void;
  onUIPrefsChanged(handler: (prefs: UIPrefs) => void): () => void;
  onOpenFile(handler: (event: OpenFileEvent) => void): () => void;
  onMCPServersChanged(handler: (servers: GlobalMCPServer[]) => void): () => void;

  // WorkspaceService (CP2 + CP6)
  listWorkspaces(): Promise<Workspace[]>;
  addWorkspace(req: AddWorkspaceRequest): Promise<Workspace>;
  pickFolder(title?: string): Promise<string>;
  cloneWorkspace(req: CloneWorkspaceRequest): Promise<Workspace>;
  inspectProjectPath(path: string): Promise<ProjectInspection>;
  onboardProject(req: OnboardProjectRequest): Promise<OnboardProjectResult>;
  relocateWorkspace(req: RelocateWorkspaceRequest): Promise<RelocateWorkspaceResult>;
  listDirectory(dirPath?: string, showHidden?: boolean): Promise<DirListing>;
  readFilePreview(filePath: string): Promise<FilePreview>;
  listWorkspaceDirectory(
    workspaceId: string,
    dirPath?: string,
    showHidden?: boolean,
    scope?: 'auto' | 'host' | 'guest',
  ): Promise<DirListing>;
  readWorkspaceFilePreview(
    workspaceId: string,
    filePath: string,
    scope?: 'auto' | 'host' | 'guest',
  ): Promise<FilePreview>;
  removeWorkspace(id: string): Promise<void>;
  pinWorkspace(id: string, pinned: boolean): Promise<void>;
  renameWorkspace(id: string, name: string): Promise<void>;
  setActiveWorkspace(id: string): Promise<void>;
  getActiveWorkspace(): Promise<string>;
  onWorkspacesChanged(handler: (workspaces: Workspace[]) => void): () => void;

  // SessionService (CP2 + CP6 multi-thread)
  listAgents(): Promise<AgentInfo[]>;
  checkHarnessHealth(): Promise<HarnessHealth[]>;
  // HarnessService (managed installs & multi-account profiles)
  listHarnesses(): Promise<ManagedHarnessStatus[]>;
  installHarness(id: string, sourcePath?: string): Promise<ManagedHarnessStatus>;
  uninstallHarness(id: string): Promise<void>;
  addAccount(harnessId: string, label: string): Promise<HarnessAccount>;
  setActiveAccount(harnessId: string, accountId: string): Promise<void>;
  removeAccount(harnessId: string, accountId: string): Promise<void>;
  setAccountAPIKey(harnessId: string, accountId: string, value: string): Promise<void>;
  launchAccountSignIn(harnessId: string, accountId: string): Promise<SignInResult>;
  onHarnessesChanged(handler: (list: ManagedHarnessStatus[]) => void): () => void;
  listModels(): Promise<ModelRepositorySnapshot>;
  discoverModels(harnessId?: string, accountId?: string): Promise<ModelRepositorySnapshot>;
  setModelEnabled(
    harnessId: string,
    accountId: string,
    modelId: string,
    enabled: boolean,
  ): Promise<ModelRepositorySnapshot>;
  addCustomModel(
    harnessId: string,
    accountId: string,
    modelId: string,
    name?: string,
  ): Promise<ModelRepositorySnapshot>;
  removeCustomModel(
    harnessId: string,
    accountId: string,
    modelId: string,
  ): Promise<ModelRepositorySnapshot>;
  onModelsChanged(handler: (repo: ModelRepositorySnapshot) => void): () => void;
  listThreads(): Promise<ThreadRoster>;
  createThread(req: CreateThreadRequest): Promise<ThreadInfo>;
  resumeThread(threadId: string): Promise<ThreadInfo>;
  restartThread(threadId: string): Promise<ThreadInfo>;
  stopThread(threadId: string): Promise<void>;
  archiveThread(threadId: string): Promise<void>;
  unarchiveThread(threadId: string): Promise<ThreadInfo>;
  closeThread(threadId: string): Promise<void>;
  renameThread(threadId: string, title: string): Promise<void>;
  sendPrompt(threadId: string, text: string): Promise<void>;
  sendPromptWithFiles(threadId: string, text: string, files: string[]): Promise<void>;
  submitPrompt(
    threadId: string,
    text: string,
    files: string[],
    mode: PromptDeliveryMode,
  ): Promise<SubmitPromptResult>;
  runShellCommand(threadId: string, command: string): Promise<ShellCommandResult>;
  cancelShellCommand(threadId: string, toolCallId?: string): Promise<void>;
  updateQueuedPrompt(
    threadId: string,
    queueId: string,
    mode: PromptDeliveryMode,
  ): Promise<void>;
  removeQueuedPrompt(threadId: string, queueId: string): Promise<QueuedPromptItem>;
  clearPromptQueue(threadId: string): Promise<void>;
  resumePromptQueue(threadId: string): Promise<void>;
  listThreadFiles(threadId: string, query: string): Promise<FileMatch[]>;
  cancelTurn(threadId: string): Promise<void>;
  respondPermission(threadId: string, req: PermissionResponse): Promise<void>;
  setMode(threadId: string, modeId: string): Promise<void>;
  setModel(threadId: string, modelId: string): Promise<void>;
  setConfigOption(threadId: string, configId: string, value: string): Promise<void>;
  setUltracode(threadId: string, enabled: boolean): Promise<void>;
  clearEvents(threadId: string): Promise<void>;
  getThreadSnapshot(threadId: string): Promise<SessionSnapshot>;
  loadThreadHistory(
    threadId: string,
    beforeSeq?: number,
    limit?: number,
  ): Promise<ThreadHistoryPage>;
  getAgySwarm(threadId: string): Promise<AgySwarmSnapshot>;
  listAgySwarms(): Promise<AgySwarmSnapshot[]>;
  getAgySwarmMemberLog(threadId: string, memberName: string): Promise<AgySwarmLogEntry[]>;
  getAgyConversationLog(threadId: string, conversationId: string): Promise<AgySwarmLogEntry[]>;
  onAgySwarmChanged(handler: (snap: AgySwarmSnapshot) => void): () => void;
  onSessionEvent(handler: (event: SessionEvent) => void): () => void;
  onThreadsChanged(handler: (roster: ThreadRoster) => void): () => void;

  // ApexService (CP4)
  getRepoOverview(repoPath: string): Promise<ApexRepoOverview>;
  getProjectConfig(repoPath: string): Promise<ProjectConfigSnapshot>;
  saveProjectConfig(req: SaveProjectConfigRequest): Promise<ProjectConfigSnapshot>;
  offloadApexState(req: OffloadApexStateRequest): Promise<OffloadApexStateResult>;
  listLedgerItems(repoPath: string, agent: string): Promise<LedgerItemList>;
  getLedgerItem(repoPath: string, agent: string, id: number): Promise<LedgerItemDetail>;
  addLedgerItem(
    repoPath: string,
    agent: string,
    kind: string,
    title: string,
  ): Promise<LedgerItemDetail>;
  startLedgerItem(repoPath: string, agent: string, id: number): Promise<LedgerItemDetail>;
  closeLedgerItem(
    repoPath: string,
    agent: string,
    id: number,
    reason: string,
  ): Promise<LedgerItemDetail>;
  reopenLedgerItem(repoPath: string, agent: string, id: number): Promise<LedgerItemDetail>;
  retitleLedgerItem(
    repoPath: string,
    agent: string,
    id: number,
    title: string,
  ): Promise<LedgerItemDetail>;
  listWorkers(repoPath: string, states?: string[]): Promise<WorkerListResult>;
  getWorker(repoPath: string, id: string): Promise<WorkerInfo>;
  spawnWorker(req: SpawnWorkerRequest): Promise<WorkerInfo>;
  getWorkerDiff(repoPath: string, id: string): Promise<WorkerDiff>;
  mergeWorker(req: MergeWorkerRequest): Promise<MergeWorkerResult>;
  removeWorker(req: RemoveWorkerRequest): Promise<WorkerInfo>;
  pruneWorkers(repoPath: string): Promise<PruneWorkersResult>;
  listSkills(repoPath: string, query?: string, limit?: number): Promise<SkillListResult>;
  getSkill(repoPath: string, ref: string): Promise<SkillDetail>;
  watchRepo(repoPath: string): Promise<void>;
  unwatchRepo(repoPath: string): Promise<void>;
  onApexChanged(handler: (event: ApexChangedEvent) => void): () => void;

  // VaultService (Encrypted Credential Vault & Built-in MCP)
  listCredentials(kind?: string): Promise<VaultCredentialSummary[]>;
  revealCredential(id: string): Promise<VaultCredentialDetail>;
  saveCredential(input: VaultCredentialInput): Promise<VaultCredentialSummary>;
  deleteCredential(id: string): Promise<void>;
  parseOTPAuthURI(uri: string): Promise<VaultOTPAuthParams>;
  getLiveAuthCode(id: string): Promise<VaultAuthCodeResult>;
  listAudit(limit?: number): Promise<VaultAuditEntry[]>;
  getVaultStatus(): Promise<VaultStatus>;
  getVaultMCPStatus(): Promise<VaultMCPStatus>;
  updateVaultMCPConfig(cfg: VaultMCPConfig): Promise<VaultMCPStatus>;
  rotateExternalToken(): Promise<VaultMCPStatus>;
  previewBrowserImport(csvText: string): Promise<BrowserImportPreview>;
  importBrowserPasswords(req: BrowserImportRequest): Promise<BrowserImportResult>;
  detectBrowsers(): Promise<DetectedBrowser[]>;
  scanBrowserExports(): Promise<DiscoveredBrowserCSV[]>;
  launchBrowserExport(browserId: string): Promise<LaunchBrowserExportResult>;
  previewBrowserImportFile(filePath: string): Promise<BrowserImportPreview>;
  importBrowserPasswordFile(req: BrowserFileImportRequest): Promise<BrowserImportResult>;
  scanDotEnvFiles(extraDirs?: string[]): Promise<DiscoveredDotEnvFile[]>;
  previewDotEnv(envText: string, filenameHint?: string): Promise<DotEnvImportPreview>;
  previewDotEnvFile(filePath: string): Promise<DotEnvImportPreview>;
  importDotEnv(req: DotEnvImportRequest): Promise<DotEnvImportResult>;
  listPendingVaultRequests(): Promise<VaultEntryRequest[]>;
  resolvePendingVaultRequest(input: ResolveVaultRequestInput): Promise<ResolveVaultRequestResult>;
  onVaultChanged(handler: (status: VaultStatus) => void): () => void;
  onVaultConfigChanged(handler: (status: VaultMCPStatus) => void): () => void;
  onVaultRequestsChanged(handler: (requests: VaultEntryRequest[]) => void): () => void;

  // VoiceService (100% Local Open-Source whisper.cpp Voice Mode)
  getVoiceStatus(): Promise<VoiceStatus>;
  updateVoiceConfig(cfg: VoiceConfig): Promise<VoiceStatus>;
  installVoiceEngine(): Promise<VoiceStatus>;
  downloadVoiceModel(modelId: string): Promise<VoiceStatus>;
  warmUpVoice(): Promise<VoiceStatus>;
  transcribeAudio(req: TranscribeAudioRequest): Promise<TranscriptResult>;
  onVoiceStatus(handler: (status: VoiceStatus) => void): () => void;

  // BrowserService (Phase 2: Chromium Agentic Browser & Built-in MCP)
  getBrowserStatus(): Promise<BrowserStatus>;
  getBrowserMCPStatus(): Promise<BrowserMCPStatus>;
  updateBrowserMCPConfig(cfg: BrowserMCPConfig): Promise<BrowserMCPStatus>;
  rotateBrowserExternalToken(): Promise<BrowserMCPStatus>;
  listTabs(): Promise<BrowserTabInfo[]>;
  openTab(url?: string, profile?: string): Promise<BrowserTabInfo>;
  closeTab(tabId: string): Promise<void>;
  navigate(tabId: string, action: string, url?: string): Promise<BrowserNavigateResult>;
  getSnapshot(tabId: string, mode?: string): Promise<BrowserSnapshotResult>;
  getConsole(tabId: string, limit?: number): Promise<BrowserConsoleEntry[]>;
  getNetwork(tabId: string, limit?: number): Promise<BrowserNetworkEntry[]>;
  setInputMode(tabId: string, mode: BrowserInputMode): Promise<BrowserTabInfo>;
  resumeAgent(tabId: string): Promise<BrowserTabInfo>;
  fillVaultLoginUI(tabId: string, credential?: string): Promise<BrowserFillLoginResult>;
  fillVaultAuthCodeUI(tabId: string, credential?: string): Promise<BrowserFillAuthCodeResult>;
  captureScreenshot(tabId: string): Promise<BrowserScreenshotResult>;
  setNativeWindowVisible(tabId: string, visible: boolean): Promise<void>;
  syncEmbeddedBounds(
    tabId: string,
    windowId: string,
    x: number,
    y: number,
    width: number,
    height: number,
    visible: boolean,
  ): Promise<void>;
  toggleDevTools(tabId: string): Promise<void>;
  onBrowserChanged(handler: (tabs: BrowserTabInfo[]) => void): () => void;
  onBrowserOpen(handler: (event: BrowserOpenEvent) => void): () => void;
  onBrowserHumanRequired(handler: (event: BrowserHumanEvent) => void): () => void;
  onBrowserConfigChanged(handler: (status: BrowserMCPStatus) => void): () => void;

  // EnvService (WSL, Tart, VM / Remote Project Environments)
  discoverEnvironments(): Promise<EnvironmentDiscovery>;
  getEnvironmentStatus(workspaceId: string): Promise<EnvironmentStatus>;
  listEnvironmentStatuses(): Promise<EnvironmentStatus[]>;
  startEnvironment(workspaceId: string): Promise<EnvironmentStatus>;
  stopEnvironment(workspaceId: string, force?: boolean): Promise<EnvironmentStatus>;
  probeEnvironment(workspaceId: string): Promise<EnvironmentProbeResult>;
  attachEnvironmentShell(workspaceId: string): Promise<EnvAttachResult>;
  mapEnvironmentPath(
    workspaceId: string,
    rawPath: string,
    direction: 'to-guest' | 'to-host',
  ): Promise<EnvPathMapResult>;
  getEnvironmentGitStatus(workspaceId: string): Promise<EnvGitStatus>;
  getHelperBundleStatus(): Promise<HelperBundleInfo>;
  bootstrapEnvironmentHelper(workspaceId: string): Promise<HelperBootstrapResult>;
  getSandboxCapabilities(workspaceId?: string): Promise<SandboxCapabilities>;
  onEnvironmentChanged(handler: (status: EnvironmentStatus) => void): () => void;
}

const DEFAULT_BADGES: Record<string, string> = {
  agy: 'AGY',
  claude: 'CLD',
  codex: 'CDX',
};

export function harnessBadge(harness: string, agents?: AgentInfo[]): string {
  const matched = agents?.find((a) => a.id === harness);
  if (matched?.badge) {
    return matched.badge;
  }
  const key = harness.toLowerCase();
  if (DEFAULT_BADGES[key]) {
    return DEFAULT_BADGES[key];
  }
  return (harness || 'AGT').slice(0, 3).toUpperCase();
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function isWindowKind(value: unknown): value is WindowKind {
  return value === 'main' || value === 'secondary' || value === 'detached' || value === 'settings';
}

function isRedockReason(value: unknown): value is RedockReason {
  return value === 'redock' || value === 'closed' || value === 'terminated' || value === 'archived';
}

export function normalizeWindowInfo(raw: unknown): WindowInfo | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate)) {
    return null;
  }
  if (
    typeof candidate.id !== 'string' ||
    !isWindowKind(candidate.kind) ||
    typeof candidate.title !== 'string'
  ) {
    return null;
  }
  const win: WindowInfo = {
    id: candidate.id,
    kind: candidate.kind,
    title: candidate.title,
  };
  if (typeof candidate.threadId === 'string' && candidate.threadId.length > 0) {
    win.threadId = candidate.threadId;
  }
  return win;
}

export function normalizeRedockEvent(raw: unknown): RedockEvent | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate)) {
    return null;
  }
  if (
    typeof candidate.threadId !== 'string' ||
    candidate.threadId.length === 0 ||
    typeof candidate.windowId !== 'string' ||
    candidate.windowId.length === 0 ||
    !isRedockReason(candidate.reason)
  ) {
    return null;
  }
  return {
    threadId: candidate.threadId,
    windowId: candidate.windowId,
    reason: candidate.reason,
  };
}

function isRunState(value: unknown): value is RunState {
  return (
    value === 'stopped' ||
    value === 'starting' ||
    value === 'idle' ||
    value === 'running' ||
    value === 'waiting-permission' ||
    value === 'error'
  );
}

function isWorkspaceKind(value: unknown): value is WorkspaceKind {
  return value === 'single-repo' || value === 'multi-repo' || value === 'directory';
}

/**
 * Unwraps a single-element tuple `[payload]` if Wails event dispatch wraps the event data.
 */
export function unwrapEventData(raw: unknown): unknown {
  if (Array.isArray(raw) && raw.length === 1) {
    return raw[0];
  }
  return raw;
}

/**
 * Accepts either a direct WindowInfo[] or a single-element tuple [WindowInfo[]]
 * depending on how Wails event dispatch delivers the payload.
 */
export function normalizeWindowList(raw: unknown): WindowInfo[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate.map(normalizeWindowInfo).filter((w): w is WindowInfo => w !== null);
}

export function normalizeAgentList(raw: unknown): AgentInfo[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const out: AgentInfo[] = [];
  for (const item of raw) {
    if (!isRecord(item)) continue;
    if (typeof item.id !== 'string' || typeof item.name !== 'string') continue;
    const badge =
      typeof item.badge === 'string' && item.badge.length > 0
        ? item.badge
        : harnessBadge(item.id);
    out.push({
      id: item.id,
      name: item.name,
      badge,
      available: Boolean(item.available),
      detail: typeof item.detail === 'string' ? item.detail : undefined,
    });
  }
  return out;
}

function normalizeRepoInfo(raw: unknown): WorkspaceRepoInfo | null {
  if (!isRecord(raw) || typeof raw.path !== 'string') {
    return null;
  }
  return {
    path: raw.path,
    name: typeof raw.name === 'string' ? raw.name : '',
    branch: typeof raw.branch === 'string' ? raw.branch : '',
  };
}

export function normalizeWorkspace(raw: unknown): Workspace | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate) || typeof candidate.id !== 'string') {
    return null;
  }
  const roots = Array.isArray(candidate.roots)
    ? candidate.roots.filter((r): r is string => typeof r === 'string')
    : [];
  const repos = Array.isArray(candidate.repos)
    ? candidate.repos.map(normalizeRepoInfo).filter((r): r is WorkspaceRepoInfo => r !== null)
    : [];
  const ws: Workspace = {
    id: candidate.id,
    name: typeof candidate.name === 'string' ? candidate.name : candidate.id,
    roots,
    kind: isWorkspaceKind(candidate.kind) ? candidate.kind : 'directory',
    pinned: Boolean(candidate.pinned),
    repos,
  };
  if (typeof candidate.configPath === 'string' && candidate.configPath.length > 0) {
    ws.configPath = candidate.configPath;
  }
  if (typeof candidate.stateDir === 'string' && candidate.stateDir.length > 0) {
    ws.stateDir = candidate.stateDir;
  }
  if (candidate.offloaded === true) {
    ws.offloaded = true;
  }
  if (typeof candidate.envTarget === 'string' && candidate.envTarget.length > 0) {
    ws.envTarget = candidate.envTarget;
  }
  if (typeof candidate.envSummary === 'string' && candidate.envSummary.length > 0) {
    ws.envSummary = candidate.envSummary;
  }
  if (typeof candidate.sandboxMode === 'string' && candidate.sandboxMode.length > 0) {
    ws.sandboxMode = candidate.sandboxMode;
  }
  if (candidate.hasApex === true) {
    ws.hasApex = true;
  }
  return ws;
}

export function normalizeWorkspaceList(raw: unknown): Workspace[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate.map(normalizeWorkspace).filter((w): w is Workspace => w !== null);
}

export function normalizeThreadInfo(raw: unknown): ThreadInfo | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate) || typeof candidate.threadId !== 'string' || !candidate.threadId) {
    return null;
  }
  const info: ThreadInfo = {
    threadId: candidate.threadId,
    title: typeof candidate.title === 'string' ? candidate.title : candidate.threadId,
    workspaceId: typeof candidate.workspaceId === 'string' ? candidate.workspaceId : '',
    harness: typeof candidate.harness === 'string' ? candidate.harness : 'agy',
    cwd: typeof candidate.cwd === 'string' ? candidate.cwd : '',
    branch: typeof candidate.branch === 'string' ? candidate.branch : '',
    state: isRunState(candidate.state) ? candidate.state : 'stopped',
    sessionId: typeof candidate.sessionId === 'string' ? candidate.sessionId : '',
    model: typeof candidate.model === 'string' ? candidate.model : '',
    error: typeof candidate.error === 'string' ? candidate.error : '',
    createdAt: typeof candidate.createdAt === 'string' ? candidate.createdAt : '',
  };
  if (
    candidate.titleSource === 'default' ||
    candidate.titleSource === 'auto' ||
    candidate.titleSource === 'user'
  ) {
    info.titleSource = candidate.titleSource;
  }
  if (candidate.scratch === true) {
    info.scratch = true;
  }
  if (typeof candidate.accountId === 'string' && candidate.accountId.length > 0) {
    info.accountId = candidate.accountId;
  }
  if (typeof candidate.effort === 'string' && candidate.effort.length > 0) {
    info.effort = candidate.effort;
  }
  if (candidate.archived === true) {
    info.archived = true;
  }
  if (typeof candidate.archivedAt === 'string' && candidate.archivedAt.length > 0) {
    info.archivedAt = candidate.archivedAt;
  }
  if (typeof candidate.lastActiveAt === 'string' && candidate.lastActiveAt.length > 0) {
    info.lastActiveAt = candidate.lastActiveAt;
  }
  if (typeof candidate.parentThreadId === 'string' && candidate.parentThreadId.length > 0) {
    info.parentThreadId = candidate.parentThreadId;
  }
  if (typeof candidate.workerId === 'string' && candidate.workerId.length > 0) {
    info.workerId = candidate.workerId;
  }
  if (typeof candidate.workerRepoPath === 'string' && candidate.workerRepoPath.length > 0) {
    info.workerRepoPath = candidate.workerRepoPath;
  }
  if (typeof candidate.role === 'string' && candidate.role.length > 0) {
    info.role = candidate.role;
  }
  if (candidate.recovering === true) {
    info.recovering = true;
  }
  if (
    typeof candidate.crashCount === 'number' &&
    Number.isFinite(candidate.crashCount) &&
    candidate.crashCount > 0
  ) {
    info.crashCount = Math.floor(candidate.crashCount);
  }
  if (typeof candidate.envTarget === 'string' && candidate.envTarget.length > 0) {
    info.envTarget = candidate.envTarget;
  }
  if (typeof candidate.envSummary === 'string' && candidate.envSummary.length > 0) {
    info.envSummary = candidate.envSummary;
  }
  if (typeof candidate.guestCwd === 'string' && candidate.guestCwd.length > 0) {
    info.guestCwd = candidate.guestCwd;
  }
  if (typeof candidate.sandboxMode === 'string' && candidate.sandboxMode.length > 0) {
    info.sandboxMode = candidate.sandboxMode;
  }
  if (typeof candidate.sandboxBackend === 'string' && candidate.sandboxBackend.length > 0) {
    info.sandboxBackend = candidate.sandboxBackend;
  }
  return info;
}

export function normalizeThreadRoster(raw: unknown): ThreadRoster | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate) || typeof candidate.version !== 'number') {
    return null;
  }
  const threads = Array.isArray(candidate.threads)
    ? candidate.threads.map(normalizeThreadInfo).filter((t): t is ThreadInfo => t !== null)
    : [];
  return {
    version: candidate.version,
    threads,
  };
}

export function normalizeSessionEvent(raw: unknown): SessionEvent | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate)) {
    return null;
  }
  if (
    typeof candidate.seq !== 'number' ||
    typeof candidate.kind !== 'string' ||
    typeof candidate.threadId !== 'string' ||
    candidate.threadId.length === 0
  ) {
    return null;
  }
  if (candidate.kind === 'a2a_message') {
    const ev: SessionEvent = {
      ...(candidate as unknown as SessionEvent),
      seq: candidate.seq,
      timestamp: typeof candidate.timestamp === 'string' ? candidate.timestamp : '',
      threadId: candidate.threadId,
      kind: 'a2a_message',
    };
    ev.a2aFrom = typeof candidate.a2aFrom === 'string' ? candidate.a2aFrom : undefined;
    ev.a2aFromThreadId =
      typeof candidate.a2aFromThreadId === 'string' && candidate.a2aFromThreadId.length > 0
        ? candidate.a2aFromThreadId
        : undefined;
    ev.a2aTo = typeof candidate.a2aTo === 'string' ? candidate.a2aTo : undefined;
    ev.a2aToThreadId =
      typeof candidate.a2aToThreadId === 'string' && candidate.a2aToThreadId.length > 0
        ? candidate.a2aToThreadId
        : undefined;
    ev.a2aDirection =
      candidate.a2aDirection === 'incoming' || candidate.a2aDirection === 'outgoing'
        ? candidate.a2aDirection
        : undefined;
    ev.a2aSummary = typeof candidate.a2aSummary === 'string' ? candidate.a2aSummary : undefined;
    ev.a2aBody = typeof candidate.a2aBody === 'string' ? candidate.a2aBody : undefined;
    return ev;
  }
  if (candidate.kind === 'state') {
    const ev: SessionEvent = {
      ...(candidate as unknown as SessionEvent),
      seq: candidate.seq,
      timestamp: typeof candidate.timestamp === 'string' ? candidate.timestamp : '',
      threadId: candidate.threadId,
      kind: 'state',
    };
    if (candidate.recovering === true) {
      ev.recovering = true;
    } else {
      delete ev.recovering;
    }
    if (candidate.ultracode === true) {
      ev.ultracode = true;
    } else if (candidate.ultracode === false) {
      ev.ultracode = false;
    } else {
      delete ev.ultracode;
    }
    if (
      typeof candidate.crashCount === 'number' &&
      Number.isFinite(candidate.crashCount) &&
      candidate.crashCount > 0
    ) {
      ev.crashCount = Math.floor(candidate.crashCount);
    } else {
      delete ev.crashCount;
    }
    if (typeof candidate.envTarget === 'string' && candidate.envTarget.length > 0) {
      ev.envTarget = candidate.envTarget;
    } else {
      delete ev.envTarget;
    }
    if (typeof candidate.envSummary === 'string' && candidate.envSummary.length > 0) {
      ev.envSummary = candidate.envSummary;
    } else {
      delete ev.envSummary;
    }
    if (typeof candidate.guestCwd === 'string' && candidate.guestCwd.length > 0) {
      ev.guestCwd = candidate.guestCwd;
    } else {
      delete ev.guestCwd;
    }
    if (typeof candidate.sandboxMode === 'string' && candidate.sandboxMode.length > 0) {
      ev.sandboxMode = candidate.sandboxMode;
    } else {
      delete ev.sandboxMode;
    }
    if (typeof candidate.sandboxBackend === 'string' && candidate.sandboxBackend.length > 0) {
      ev.sandboxBackend = candidate.sandboxBackend;
    } else {
      delete ev.sandboxBackend;
    }
    if (Array.isArray(candidate.queuedPrompts)) {
      ev.queuedPrompts = normalizeQueuedPrompts(candidate.queuedPrompts);
    } else {
      delete ev.queuedPrompts;
    }
    if (
      typeof candidate.activeToolCount === 'number' &&
      Number.isFinite(candidate.activeToolCount) &&
      candidate.activeToolCount > 0
    ) {
      ev.activeToolCount = Math.floor(candidate.activeToolCount);
    } else {
      delete ev.activeToolCount;
    }
    if (candidate.queuePaused === true) {
      ev.queuePaused = true;
    } else {
      delete ev.queuePaused;
    }
    if (candidate.hasEarlierHistory === true) {
      ev.hasEarlierHistory = true;
    } else {
      delete ev.hasEarlierHistory;
    }
    return ev;
  }
  return candidate as unknown as SessionEvent;
}

function normalizeQueuedPrompts(raw: unknown[]): QueuedPromptItem[] {
  const out: QueuedPromptItem[] = [];
  for (const item of raw) {
    if (!isRecord(item)) continue;
    const id = typeof item.id === 'string' ? item.id : '';
    const text = typeof item.text === 'string' ? item.text : '';
    if (!id || !text) continue;
    const mode: PromptDeliveryMode =
      item.mode === 'hard' || item.mode === 'interrupt' ? item.mode : 'soft';
    const entry: QueuedPromptItem = { id, text, mode };
    if (Array.isArray(item.files)) {
      entry.files = item.files.filter((f): f is string => typeof f === 'string');
    }
    if (typeof item.queuedAt === 'string' && item.queuedAt.length > 0) {
      entry.queuedAt = item.queuedAt;
    }
    out.push(entry);
  }
  return out;
}

export function normalizeSessionSnapshot(raw: unknown): SessionSnapshot {
  const src = isRecord(raw) ? raw : {};
  const snap: SessionSnapshot = {
    threadId: typeof src.threadId === 'string' ? src.threadId : '',
    workspaceId: typeof src.workspaceId === 'string' ? src.workspaceId : '',
    title: typeof src.title === 'string' ? src.title : '',
    sessionId: typeof src.sessionId === 'string' ? src.sessionId : '',
    state: isRunState(src.state) ? src.state : 'stopped',
    harness: typeof src.harness === 'string' ? src.harness : '',
    model: typeof src.model === 'string' ? src.model : '',
    branch: typeof src.branch === 'string' ? src.branch : '',
    cwd: typeof src.cwd === 'string' ? src.cwd : '',
    permissionMode: typeof src.permissionMode === 'string' ? src.permissionMode : '',
    error: typeof src.error === 'string' ? src.error : '',
    lastSeq: typeof src.lastSeq === 'number' ? src.lastSeq : 0,
    truncated: Boolean(src.truncated),
    pendingPermissions: Array.isArray(src.pendingPermissions)
      ? (src.pendingPermissions as SessionSnapshot['pendingPermissions'])
      : [],
    events: Array.isArray(src.events)
      ? src.events
          .map(normalizeSessionEvent)
          .filter((ev): ev is SessionEvent => ev !== null)
      : [],
  };
  if (src.scratch === true) {
    snap.scratch = true;
  }
  if (src.titleSource === 'default' || src.titleSource === 'auto' || src.titleSource === 'user') {
    snap.titleSource = src.titleSource;
  }
  if (src.archived === true) {
    snap.archived = true;
  }
  if (typeof src.accountId === 'string' && src.accountId.length > 0) {
    snap.accountId = src.accountId;
  }
  if (typeof src.effort === 'string' && src.effort.length > 0) {
    snap.effort = src.effort;
  }
  if (typeof src.contextUsed === 'number' && Number.isFinite(src.contextUsed) && src.contextUsed > 0) {
    snap.contextUsed = Math.floor(src.contextUsed);
  }
  if (typeof src.contextSize === 'number' && Number.isFinite(src.contextSize) && src.contextSize > 0) {
    snap.contextSize = Math.floor(src.contextSize);
  }
  if (typeof src.costAmount === 'number' && Number.isFinite(src.costAmount) && src.costAmount > 0) {
    snap.costAmount = src.costAmount;
  }
  if (typeof src.costCurrency === 'string' && src.costCurrency.length > 0) {
    snap.costCurrency = src.costCurrency;
  }
  if (Array.isArray(src.availableModes)) {
    snap.availableModes = src.availableModes as SessionSnapshot['availableModes'];
  }
  if (Array.isArray(src.configOptions)) {
    snap.configOptions = src.configOptions as SessionSnapshot['configOptions'];
  }
  if (Array.isArray(src.availableCommands)) {
    snap.availableCommands = src.availableCommands as SessionSnapshot['availableCommands'];
  }
  if (typeof src.lastActiveAt === 'string' && src.lastActiveAt.length > 0) {
    snap.lastActiveAt = src.lastActiveAt;
  }
  if (typeof src.parentThreadId === 'string' && src.parentThreadId.length > 0) {
    snap.parentThreadId = src.parentThreadId;
  }
  if (typeof src.workerId === 'string' && src.workerId.length > 0) {
    snap.workerId = src.workerId;
  }
  if (typeof src.workerRepoPath === 'string' && src.workerRepoPath.length > 0) {
    snap.workerRepoPath = src.workerRepoPath;
  }
  if (typeof src.role === 'string' && src.role.length > 0) {
    snap.role = src.role;
  }
  if (src.recovering === true) {
    snap.recovering = true;
  }
  if (src.ultracode === true) {
    snap.ultracode = true;
  }
  if (typeof src.crashCount === 'number' && Number.isFinite(src.crashCount) && src.crashCount > 0) {
    snap.crashCount = Math.floor(src.crashCount);
  }
  if (typeof src.envTarget === 'string' && src.envTarget.length > 0) {
    snap.envTarget = src.envTarget;
  }
  if (typeof src.envSummary === 'string' && src.envSummary.length > 0) {
    snap.envSummary = src.envSummary;
  }
  if (typeof src.guestCwd === 'string' && src.guestCwd.length > 0) {
    snap.guestCwd = src.guestCwd;
  }
  if (typeof src.sandboxMode === 'string' && src.sandboxMode.length > 0) {
    snap.sandboxMode = src.sandboxMode;
  }
  if (typeof src.sandboxBackend === 'string' && src.sandboxBackend.length > 0) {
    snap.sandboxBackend = src.sandboxBackend;
  }
  if (Array.isArray(src.queuedPrompts) && src.queuedPrompts.length > 0) {
    snap.queuedPrompts = normalizeQueuedPrompts(src.queuedPrompts);
  }
  if (
    typeof src.activeToolCount === 'number' &&
    Number.isFinite(src.activeToolCount) &&
    src.activeToolCount > 0
  ) {
    snap.activeToolCount = Math.floor(src.activeToolCount);
  }
  if (src.queuePaused === true) {
    snap.queuePaused = true;
  }
  if (src.hasEarlierHistory === true) {
    snap.hasEarlierHistory = true;
  }
  return snap;
}

export function formatError(err: unknown): string {
  if (err instanceof Error && err.message) {
    return err.message;
  }
  if (typeof err === 'string' && err.length > 0) {
    return err;
  }
  if (typeof err === 'object' && err !== null && 'message' in err) {
    const msg = (err as { message?: unknown }).message;
    if (typeof msg === 'string' && msg.length > 0) {
      return msg;
    }
  }
  return 'Unexpected backend error';
}

const APEX_ERROR_CODES: ReadonlySet<ApexErrorCode> = new Set<ApexErrorCode>([
  'usage',
  'not-found',
  'transition',
  'corrupt',
  'conflict',
  'env',
  'outside-workspace',
  'not-git',
  'workers-disabled',
  'policy',
]);

/**
 * Parses backend `[code] message` rejection strings from `ApexService`.
 */
export function parseApexError(err: unknown): ParsedApexError {
  const raw = formatError(err);
  const match = /^\[([a-z-]+)\]\s*(.*)$/s.exec(raw.trim());
  if (match && APEX_ERROR_CODES.has(match[1] as ApexErrorCode)) {
    return {
      code: match[1] as ApexErrorCode,
      message: match[2].trim() || raw,
      raw,
    };
  }
  return { code: null, message: raw, raw };
}

function asString(v: unknown, fallback = ''): string {
  return typeof v === 'string' ? v : fallback;
}

function asNumber(v: unknown, fallback = 0): number {
  return typeof v === 'number' && Number.isFinite(v) ? v : fallback;
}

function asStringArray(v: unknown): string[] {
  if (!Array.isArray(v)) return [];
  return v.filter((item): item is string => typeof item === 'string');
}

function isApexChangedScope(value: unknown): value is ApexChangedScope {
  return value === 'ledger' || value === 'workers' || value === 'all';
}

export function normalizeApexChangedEvent(raw: unknown): ApexChangedEvent | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate)) return null;
  if (
    typeof candidate.repoPath !== 'string' ||
    candidate.repoPath.length === 0 ||
    !isApexChangedScope(candidate.scope)
  ) {
    return null;
  }
  return {
    repoPath: candidate.repoPath,
    scope: candidate.scope,
  };
}

function normalizeLedgerCounts(raw: unknown): LedgerCounts {
  const src = isRecord(raw) ? raw : {};
  return {
    open: asNumber(src.open),
    inProgress: asNumber(src.inProgress),
    closed: asNumber(src.closed),
  };
}

function normalizeAgentLedger(raw: unknown): AgentLedger | null {
  if (!isRecord(raw) || typeof raw.agent !== 'string' || !raw.agent) {
    return null;
  }
  const out: AgentLedger = {
    agent: raw.agent,
    layout: asString(raw.layout),
    dir: asString(raw.dir),
    perTicket: Boolean(raw.perTicket),
    concurrent: Boolean(raw.concurrent),
    ticket: asString(raw.ticket),
    counts: normalizeLedgerCounts(raw.counts),
  };
  if (typeof raw.error === 'string' && raw.error.length > 0) {
    out.error = raw.error;
  }
  return out;
}

export function normalizeGitPolicy(raw: unknown): GitPolicy {
  const src = isRecord(raw) ? raw : {};
  const rows: GitPolicyRow[] = Array.isArray(src.rows)
    ? src.rows
        .filter((r): r is Record<string, unknown> => isRecord(r) && typeof r.key === 'string')
        .map((r) => ({ key: asString(r.key), value: asString(r.value) }))
    : [];
  return {
    path: asString(src.path),
    exists: Boolean(src.exists),
    rows,
    workerMerge: asString(src.workerMerge, 'on-request'),
    conventional: Boolean(src.conventional),
    markdown: asString(src.markdown),
  };
}

function normalizeTiersTable(raw: unknown): TiersTable | null {
  if (!isRecord(raw)) return null;
  const columns = asStringArray(raw.columns);
  const rows: string[][] = Array.isArray(raw.rows)
    ? raw.rows
        .filter((r): r is unknown[] => Array.isArray(r))
        .map((r) => r.map((cell) => asString(cell)))
    : [];
  return {
    heading: asString(raw.heading),
    columns,
    rows,
  };
}

export function normalizeTiersDoc(raw: unknown): TiersDoc {
  const src = isRecord(raw) ? raw : {};
  const tables = Array.isArray(src.tables)
    ? src.tables.map(normalizeTiersTable).filter((t): t is TiersTable => t !== null)
    : [];
  return {
    path: asString(src.path),
    exists: Boolean(src.exists),
    tables,
    knownTiers: asStringArray(src.knownTiers),
    markdown: asString(src.markdown),
  };
}

function isProjectWorkflowMode(value: unknown): value is ProjectWorkflowMode {
  return (
    value === '' ||
    value === 'mono-harness' ||
    value === 'multi-harness' ||
    value === 'multi-agent'
  );
}

function isProjectEnvTarget(value: unknown): value is ProjectEnvTarget {
  return (
    value === '' ||
    value === 'local' ||
    value === 'wsl' ||
    value === 'tart' ||
    value === 'vm' ||
    value === 'remote'
  );
}

function isHostKeyPolicy(value: unknown): value is HostKeyPolicy {
  return value === '' || value === 'accept-new' || value === 'strict' || value === 'pinned';
}

function isSandboxMode(value: unknown): value is SandboxMode {
  return value === '' || value === 'off' || value === 'workspace' || value === 'strict';
}

function isSandboxNetworkPolicy(value: unknown): value is SandboxNetworkPolicy {
  return value === '' || value === 'allow' || value === 'loopback' || value === 'deny';
}

function isHelperMode(value: unknown): value is HelperMode {
  return value === '' || value === 'auto' || value === 'required' || value === 'off';
}

export function normalizeProjectSandboxConfig(raw: unknown): ProjectSandboxConfig | undefined {
  if (!isRecord(raw)) return undefined;
  const sbx: ProjectSandboxConfig = {};
  if (isSandboxMode(raw.mode) && raw.mode.length > 0) {
    sbx.mode = raw.mode;
  }
  if (isSandboxNetworkPolicy(raw.network) && raw.network.length > 0) {
    sbx.network = raw.network;
  }
  const ro = asStringArray(raw.readOnlyPaths);
  if (ro.length > 0) sbx.readOnlyPaths = ro;
  const rw = asStringArray(raw.writablePaths);
  if (rw.length > 0) sbx.writablePaths = rw;
  const deny = asStringArray(raw.denyPaths);
  if (deny.length > 0) sbx.denyPaths = deny;
  if (typeof raw.scrubEnv === 'boolean') {
    sbx.scrubEnv = raw.scrubEnv;
  }
  if (typeof raw.allowFallback === 'boolean') {
    sbx.allowFallback = raw.allowFallback;
  }
  return Object.keys(sbx).length > 0 ? sbx : undefined;
}

function isRelocateMode(value: unknown): value is RelocateMode {
  return value === 'move' || value === 'copy' || value === 'relink';
}

function asStringMap(raw: unknown): Record<string, string> | undefined {
  if (!isRecord(raw)) return undefined;
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(raw)) {
    if (typeof v === 'string') {
      out[k] = v;
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

export function normalizeProjectConfig(raw: unknown): ProjectConfig {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const cfg: ProjectConfig = {
    version: typeof src.version === 'number' && Number.isFinite(src.version) && src.version > 0 ? Math.floor(src.version) : 1,
  };
  if (isRecord(src.project)) {
    const p: ProjectMeta = {};
    if (typeof src.project.name === 'string' && src.project.name.length > 0) p.name = src.project.name;
    if (typeof src.project.description === 'string' && src.project.description.length > 0) {
      p.description = src.project.description;
    }
    if (isProjectWorkflowMode(src.project.workflow) && src.project.workflow.length > 0) {
      p.workflow = src.project.workflow;
    }
    const tags = asStringArray(src.project.tags);
    if (tags.length > 0) p.tags = tags;
    if (Object.keys(p).length > 0) cfg.project = p;
  }
  if (isRecord(src.directories)) {
    const d: ProjectDirectoriesConfig = {};
    if (typeof src.directories.projectDir === 'string' && src.directories.projectDir.length > 0) {
      d.projectDir = src.directories.projectDir;
    }
    if (typeof src.directories.stateDir === 'string' && src.directories.stateDir.length > 0) {
      d.stateDir = src.directories.stateDir;
    }
    if (typeof src.directories.workersDir === 'string' && src.directories.workersDir.length > 0) {
      d.workersDir = src.directories.workersDir;
    }
    if (typeof src.directories.skillsDir === 'string' && src.directories.skillsDir.length > 0) {
      d.skillsDir = src.directories.skillsDir;
    }
    if (Object.keys(d).length > 0) cfg.directories = d;
  }
  if (isRecord(src.defaults)) {
    const def: ProjectDefaultsConfig = {};
    if (typeof src.defaults.harness === 'string' && src.defaults.harness.length > 0) {
      def.harness = src.defaults.harness;
    }
    if (typeof src.defaults.model === 'string' && src.defaults.model.length > 0) {
      def.model = src.defaults.model;
    }
    if (typeof src.defaults.effort === 'string' && src.defaults.effort.length > 0) {
      def.effort = src.defaults.effort;
    }
    const tiers = asStringMap(src.defaults.tiers);
    if (tiers) def.tiers = tiers;
    if (Object.keys(def).length > 0) cfg.defaults = def;
  }
  if (isRecord(src.environment)) {
    const env: ProjectEnvironmentConfig = {};
    if (isProjectEnvTarget(src.environment.target) && src.environment.target.length > 0) {
      env.target = src.environment.target;
    }
    if (typeof src.environment.distro === 'string' && src.environment.distro.length > 0) {
      env.distro = src.environment.distro;
    }
    if (typeof src.environment.vmName === 'string' && src.environment.vmName.length > 0) {
      env.vmName = src.environment.vmName;
    }
    if (typeof src.environment.host === 'string' && src.environment.host.length > 0) {
      env.host = src.environment.host;
    }
    if (typeof src.environment.user === 'string' && src.environment.user.length > 0) {
      env.user = src.environment.user;
    }
    if (
      typeof src.environment.port === 'number' &&
      Number.isFinite(src.environment.port) &&
      src.environment.port > 0
    ) {
      env.port = Math.floor(src.environment.port);
    }
    if (typeof src.environment.workDir === 'string' && src.environment.workDir.length > 0) {
      env.workDir = src.environment.workDir;
    }
    const mounts = asStringArray(src.environment.mounts);
    if (mounts.length > 0) env.mounts = mounts;
    if (typeof src.environment.credentialId === 'string' && src.environment.credentialId.length > 0) {
      env.credentialId = src.environment.credentialId;
    }
    if (isHostKeyPolicy(src.environment.hostKeyPolicy) && src.environment.hostKeyPolicy.length > 0) {
      env.hostKeyPolicy = src.environment.hostKeyPolicy;
    }
    if (typeof src.environment.knownHostsPath === 'string' && src.environment.knownHostsPath.length > 0) {
      env.knownHostsPath = src.environment.knownHostsPath;
    }
    if (typeof src.environment.hostFingerprint === 'string' && src.environment.hostFingerprint.length > 0) {
      env.hostFingerprint = src.environment.hostFingerprint;
    }
    if (typeof src.environment.forwardMcp === 'boolean') {
      env.forwardMcp = src.environment.forwardMcp;
    }
    if (src.environment.autoStart === true) {
      env.autoStart = true;
    }
    if (typeof src.environment.headless === 'boolean') {
      env.headless = src.environment.headless;
    }
    const envAllowlist = asStringArray(src.environment.envAllowlist);
    if (envAllowlist.length > 0) env.envAllowlist = envAllowlist;
    const sandbox = normalizeProjectSandboxConfig(src.environment.sandbox);
    if (sandbox) env.sandbox = sandbox;
    if (isHelperMode(src.environment.helperMode) && src.environment.helperMode.length > 0) {
      env.helperMode = src.environment.helperMode;
    }
    if (typeof src.environment.helperPath === 'string' && src.environment.helperPath.length > 0) {
      env.helperPath = src.environment.helperPath;
    }
    if (
      typeof src.environment.remoteDaemonAddr === 'string' &&
      src.environment.remoteDaemonAddr.length > 0
    ) {
      env.remoteDaemonAddr = src.environment.remoteDaemonAddr;
    }
    if (
      typeof src.environment.remoteTlsCaCert === 'string' &&
      src.environment.remoteTlsCaCert.length > 0
    ) {
      env.remoteTlsCaCert = src.environment.remoteTlsCaCert;
    }
    const metadata = asStringMap(src.environment.metadata);
    if (metadata) env.metadata = metadata;
    if (Object.keys(env).length > 0) cfg.environment = env;
  }
  return cfg;
}

export function normalizeProjectInspection(raw: unknown): ProjectInspection {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const out: ProjectInspection = {
    path: asString(src.path),
    root: asString(src.root),
    name: asString(src.name),
    isGit: Boolean(src.isGit),
    branch: asString(src.branch),
    layout: asString(src.layout),
    hasApex: Boolean(src.hasApex),
    agents: asStringArray(src.agents),
    hasConfig: Boolean(src.hasConfig),
    resolvedStateDir: asString(src.resolvedStateDir),
    resolvedWorkersDir: asString(src.resolvedWorkersDir),
    resolvedSkillsDir: asString(src.resolvedSkillsDir),
    offloaded: Boolean(src.offloaded),
    defaultProjectsDir: asString(src.defaultProjectsDir),
  };
  if (typeof src.configPath === 'string' && src.configPath.length > 0) {
    out.configPath = src.configPath;
  }
  if (typeof src.configError === 'string' && src.configError.length > 0) {
    out.configError = src.configError;
  }
  if (isRecord(src.config)) {
    out.config = normalizeProjectConfig(src.config);
  }
  if (typeof src.alreadyRegisteredId === 'string' && src.alreadyRegisteredId.length > 0) {
    out.alreadyRegisteredId = src.alreadyRegisteredId;
  }
  if (typeof src.suggestedOffloadDir === 'string' && src.suggestedOffloadDir.length > 0) {
    out.suggestedOffloadDir = src.suggestedOffloadDir;
  }
  if (typeof src.defaultOffloadRoot === 'string' && src.defaultOffloadRoot.length > 0) {
    out.defaultOffloadRoot = src.defaultOffloadRoot;
  }
  return out;
}

export function normalizeOnboardProjectResult(raw: unknown): OnboardProjectResult {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const workspace = normalizeWorkspace(src.workspace);
  if (!workspace) {
    throw new Error('Invalid onboard project response from backend');
  }
  const out: OnboardProjectResult = {
    workspace,
    root: asString(src.root),
    resolvedStateDir: asString(src.resolvedStateDir),
    offloaded: Boolean(src.offloaded),
    needsApexInit: Boolean(src.needsApexInit),
    apexInitPrompt: asString(src.apexInitPrompt),
  };
  if (typeof src.configPath === 'string' && src.configPath.length > 0) {
    out.configPath = src.configPath;
  }
  if (typeof src.migratedFiles === 'number' && Number.isFinite(src.migratedFiles) && src.migratedFiles > 0) {
    out.migratedFiles = Math.floor(src.migratedFiles);
  }
  return out;
}

export function normalizeRelocateWorkspaceResult(raw: unknown): RelocateWorkspaceResult {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const workspace = normalizeWorkspace(src.workspace);
  if (!workspace) {
    throw new Error('Invalid relocate workspace response from backend');
  }
  return {
    workspace,
    oldRoot: asString(src.oldRoot),
    newRoot: asString(src.newRoot),
    mode: isRelocateMode(src.mode) ? src.mode : 'move',
    moved: Boolean(src.moved),
    updatedThreads: asNumber(src.updatedThreads, 0),
  };
}

export function normalizeProjectConfigSnapshot(raw: unknown): ProjectConfigSnapshot {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const out: ProjectConfigSnapshot = {
    root: asString(src.root),
    exists: Boolean(src.exists),
    useRootFile: Boolean(src.useRootFile),
    config: normalizeProjectConfig(src.config),
    resolvedStateDir: asString(src.resolvedStateDir),
    resolvedWorkersDir: asString(src.resolvedWorkersDir),
    resolvedSkillsDir: asString(src.resolvedSkillsDir),
    offloaded: Boolean(src.offloaded),
  };
  if (typeof src.configPath === 'string' && src.configPath.length > 0) {
    out.configPath = src.configPath;
  }
  if (typeof src.error === 'string' && src.error.length > 0) {
    out.error = src.error;
  }
  return out;
}

export function normalizeOffloadApexStateResult(raw: unknown): OffloadApexStateResult {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const out: OffloadApexStateResult = {
    root: asString(src.root),
    configPath: asString(src.configPath),
    oldStateDir: asString(src.oldStateDir),
    newStateDir: asString(src.newStateDir),
    copiedFiles: asNumber(src.copiedFiles, 0),
    copyOnly: Boolean(src.copyOnly),
    offloaded: Boolean(src.offloaded),
  };
  if (typeof src.oldWorkersDir === 'string' && src.oldWorkersDir.length > 0) {
    out.oldWorkersDir = src.oldWorkersDir;
  }
  if (typeof src.newWorkersDir === 'string' && src.newWorkersDir.length > 0) {
    out.newWorkersDir = src.newWorkersDir;
  }
  return out;
}

export function normalizeRepoOverview(raw: unknown): ApexRepoOverview {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const agents = Array.isArray(src.agents)
    ? src.agents.map(normalizeAgentLedger).filter((a): a is AgentLedger => a !== null)
    : [];
  const overview: ApexRepoOverview = {
    root: asString(src.root),
    name: asString(src.name),
    isGit: Boolean(src.isGit),
    branch: asString(src.branch),
    hasApex: Boolean(src.hasApex),
    layout: asString(src.layout),
    statePath: asString(src.statePath),
    workersEnabled: Boolean(src.workersEnabled),
    agents,
    gitPolicy: normalizeGitPolicy(src.gitPolicy),
    tiers: normalizeTiersDoc(src.tiers),
  };
  if (typeof src.configPath === 'string' && src.configPath.length > 0) {
    overview.configPath = src.configPath;
  }
  if (src.offloaded === true) {
    overview.offloaded = true;
  }
  if (typeof src.envTarget === 'string' && src.envTarget.length > 0) {
    overview.envTarget = src.envTarget;
  }
  if (isRecord(src.config)) {
    overview.config = normalizeProjectConfig(src.config);
  }
  if (typeof src.configError === 'string' && src.configError.length > 0) {
    overview.configError = src.configError;
  }
  return overview;
}

export function normalizeLedgerItem(raw: unknown): LedgerItem | null {
  if (!isRecord(raw) || typeof raw.id !== 'number') {
    return null;
  }
  const out: LedgerItem = {
    id: raw.id,
    title: asString(raw.title),
    kind: asString(raw.kind, 'task'),
    status: asString(raw.status, 'open'),
    created: asString(raw.created),
  };
  if (typeof raw.closed === 'string' && raw.closed.length > 0) {
    out.closed = raw.closed;
  }
  if (typeof raw.reason === 'string' && raw.reason.length > 0) {
    out.reason = raw.reason;
  }
  return out;
}

export function normalizeLedgerItemDetail(raw: unknown): LedgerItemDetail | null {
  const candidate = unwrapEventData(raw);
  const base = normalizeLedgerItem(candidate);
  if (!base || !isRecord(candidate)) {
    return null;
  }
  return {
    ...base,
    agent: asString(candidate.agent),
    path: asString(candidate.path),
    body: asString(candidate.body),
  };
}

export function normalizeLedgerItemList(raw: unknown): LedgerItemList {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const items = Array.isArray(src.items)
    ? src.items.map(normalizeLedgerItem).filter((it): it is LedgerItem => it !== null)
    : [];
  return {
    root: asString(src.root),
    agent: asString(src.agent),
    dir: asString(src.dir),
    ticket: asString(src.ticket),
    items,
    counts: normalizeLedgerCounts(src.counts),
  };
}

function isWorktreeState(v: unknown): v is WorktreeState {
  return v === 'ok' || v === 'missing' || v === 'drift' || v === 'branch' || v === '';
}

export function normalizeWorkerInfo(raw: unknown): WorkerInfo | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate) || typeof candidate.id !== 'string' || !candidate.id) {
    return null;
  }
  const out: WorkerInfo = {
    id: candidate.id,
    slug: asString(candidate.slug),
    state: asString(candidate.state, 'active'),
    branch: asString(candidate.branch),
    base: asString(candidate.base),
    baseSha: asString(candidate.baseSha),
    skills: asStringArray(candidate.skills),
    created: asString(candidate.created),
    external: Boolean(candidate.external),
    worktreePath: asString(candidate.worktreePath),
    worktreeState: isWorktreeState(candidate.worktreeState) ? candidate.worktreeState : '',
    head: asString(candidate.head),
    dirty: asNumber(candidate.dirty),
    ahead: asNumber(candidate.ahead),
    behind: asNumber(candidate.behind),
  };
  if (typeof candidate.item === 'string' && candidate.item.length > 0) {
    out.item = candidate.item;
  }
  if (typeof candidate.merged === 'string' && candidate.merged.length > 0) {
    out.merged = candidate.merged;
  }
  if (typeof candidate.mergedSha === 'string' && candidate.mergedSha.length > 0) {
    out.mergedSha = candidate.mergedSha;
  }
  if (typeof candidate.removed === 'string' && candidate.removed.length > 0) {
    out.removed = candidate.removed;
  }
  if (typeof candidate.liveError === 'string' && candidate.liveError.length > 0) {
    out.liveError = candidate.liveError;
  }
  return out;
}

function normalizeWorkerCounts(raw: unknown): WorkerCounts {
  const src = isRecord(raw) ? raw : {};
  return {
    active: asNumber(src.active),
    merged: asNumber(src.merged),
    removed: asNumber(src.removed),
  };
}

export function normalizeWorkerListResult(raw: unknown): WorkerListResult {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const workers = Array.isArray(src.workers)
    ? src.workers.map(normalizeWorkerInfo).filter((w): w is WorkerInfo => w !== null)
    : [];
  return {
    root: asString(src.root),
    enabled: Boolean(src.enabled),
    workers,
    counts: normalizeWorkerCounts(src.counts),
  };
}

function normalizeDiffFileStat(raw: unknown): DiffFileStat | null {
  if (!isRecord(raw) || typeof raw.path !== 'string') {
    return null;
  }
  const stat: DiffFileStat = {
    path: raw.path,
    status: asString(raw.status, 'M'),
    additions: asNumber(raw.additions),
    deletions: asNumber(raw.deletions),
    binary: Boolean(raw.binary),
  };
  if (typeof raw.oldPath === 'string' && raw.oldPath.length > 0) {
    stat.oldPath = raw.oldPath;
  }
  return stat;
}

function normalizeWorkingTreeDiff(raw: unknown): WorkingTreeDiff {
  const src = isRecord(raw) ? raw : {};
  const files: WorkingTreeFile[] = Array.isArray(src.files)
    ? src.files
        .filter((f): f is Record<string, unknown> => isRecord(f) && typeof f.path === 'string')
        .map((f) => ({ path: asString(f.path), status: asString(f.status) }))
    : [];
  return {
    files,
    diff: asString(src.diff),
    truncated: Boolean(src.truncated),
  };
}

export function normalizeWorkerDiff(raw: unknown): WorkerDiff {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const worker = normalizeWorkerInfo(src.worker) ?? {
    id: '',
    slug: '',
    state: 'active',
    branch: '',
    base: '',
    baseSha: '',
    skills: [],
    created: '',
    external: false,
    worktreePath: '',
    worktreeState: '',
    head: '',
    dirty: 0,
    ahead: 0,
    behind: 0,
  };
  const files = Array.isArray(src.files)
    ? src.files.map(normalizeDiffFileStat).filter((f): f is DiffFileStat => f !== null)
    : [];
  return {
    worker,
    from: asString(src.from),
    to: asString(src.to),
    files,
    diff: asString(src.diff),
    diffBytes: asNumber(src.diffBytes),
    truncated: Boolean(src.truncated),
    filesTruncated: Boolean(src.filesTruncated),
    workingTree: normalizeWorkingTreeDiff(src.workingTree),
  };
}

export function normalizeMergeWorkerResult(raw: unknown): MergeWorkerResult {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const out: MergeWorkerResult = {
    merged: Boolean(src.merged),
    conflict: Boolean(src.conflict),
    conflictFiles: asStringArray(src.conflictFiles),
    policy: normalizeGitPolicy(src.policy),
  };
  const worker = normalizeWorkerInfo(src.worker);
  if (worker) {
    out.worker = worker;
  }
  if (typeof src.mergedSha === 'string' && src.mergedSha.length > 0) {
    out.mergedSha = src.mergedSha;
  }
  return out;
}

export function normalizePruneWorkersResult(raw: unknown): PruneWorkersResult {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  return {
    removed: asStringArray(src.removed),
    skipped: asStringArray(src.skipped),
  };
}

export function normalizeSkillSummary(raw: unknown): SkillSummary | null {
  if (!isRecord(raw) || typeof raw.name !== 'string' || !raw.name) {
    return null;
  }
  const domain = asString(raw.domain);
  const ref = asString(raw.ref) || (domain ? `${domain}/${raw.name}` : raw.name);
  const out: SkillSummary = {
    name: raw.name,
    ref,
    description: asString(raw.description),
    kind: asString(raw.kind, 'skill'),
    tags: asStringArray(raw.tags),
    triggers: asStringArray(raw.triggers),
    inputs: asStringArray(raw.inputs),
    outputs: asStringArray(raw.outputs),
    verify: asStringArray(raw.verify),
    requires: asStringArray(raw.requires),
    path: asString(raw.path),
    source: asString(raw.source),
    domain,
    shadows: asStringArray(raw.shadows),
    issues: asStringArray(raw.issues),
  };
  if (typeof raw.tier === 'string' && raw.tier.length > 0) {
    out.tier = raw.tier;
  }
  if (typeof raw.score === 'number' && Number.isFinite(raw.score)) {
    out.score = raw.score;
  }
  return out;
}

export function normalizeSkillDetail(raw: unknown): SkillDetail | null {
  const candidate = unwrapEventData(raw);
  const base = normalizeSkillSummary(candidate);
  if (!base || !isRecord(candidate)) {
    return null;
  }
  return {
    ...base,
    body: asString(candidate.body),
  };
}

export function normalizeSkillListResult(raw: unknown): SkillListResult {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  const skills = Array.isArray(src.skills)
    ? src.skills.map(normalizeSkillSummary).filter((s): s is SkillSummary => s !== null)
    : [];
  return {
    skills,
    warnings: asStringArray(src.warnings),
  };
}

function isHarnessHealthStatus(value: unknown): value is HarnessHealthStatus {
  return (
    value === 'ready' ||
    value === 'missing' ||
    value === 'auth-needed' ||
    value === 'error'
  );
}

export function normalizeUIPrefs(raw: unknown): UIPrefs {
  return normalizeUIPrefsValue(unwrapEventData(raw));
}

export function normalizeUIState(raw: unknown): UIState {
  const candidate = unwrapEventData(raw);
  const src = isRecord(candidate) ? candidate : {};
  let windowLayouts: Record<string, string> | undefined;
  if (isRecord(src.windowLayouts)) {
    const map: Record<string, string> = {};
    for (const [k, v] of Object.entries(src.windowLayouts)) {
      if (k && typeof v === 'string' && v.trim()) {
        map[k] = v;
      }
    }
    if (Object.keys(map).length > 0) {
      windowLayouts = map;
    }
  }
  return {
    activeWorkspaceId: asString(src.activeWorkspaceId),
    layoutJson: asString(src.layoutJson),
    ...(windowLayouts ? { windowLayouts } : {}),
    prefs: normalizeUIPrefs(src.prefs),
  };
}

export function normalizeGlobalMCPServers(raw: unknown): GlobalMCPServer[] {
  const candidate = unwrapEventData(raw);
  if (!Array.isArray(candidate)) return [];
  const out: GlobalMCPServer[] = [];
  for (const item of candidate) {
    if (!isRecord(item)) continue;
    const id = asString(item.id);
    const name = asString(item.name);
    if (!name) continue;
    const rawT = asString(item.transport).toLowerCase();
    const transport: MCPTransport =
      rawT === 'http' || rawT === 'sse' || rawT === 'stdio' ? rawT : 'stdio';
    const args = Array.isArray(item.args)
      ? item.args.filter((a): a is string => typeof a === 'string')
      : undefined;
    const env = isRecord(item.env)
      ? Object.fromEntries(
          Object.entries(item.env).filter(
            (e): e is [string, string] => typeof e[1] === 'string',
          ),
        )
      : undefined;
    const headers = isRecord(item.headers)
      ? Object.fromEntries(
          Object.entries(item.headers).filter(
            (e): e is [string, string] => typeof e[1] === 'string',
          ),
        )
      : undefined;
    out.push({
      id,
      name,
      transport,
      enabled: Boolean(item.enabled),
      ...(asString(item.command) ? { command: asString(item.command) } : {}),
      ...(args && args.length > 0 ? { args } : {}),
      ...(env && Object.keys(env).length > 0 ? { env } : {}),
      ...(asString(item.url) ? { url: asString(item.url) } : {}),
      ...(headers && Object.keys(headers).length > 0 ? { headers } : {}),
    });
  }
  return out;
}

export function normalizeHarnessHealth(raw: unknown): HarnessHealth | null {
  const candidate = unwrapEventData(raw);
  if (!isRecord(candidate) || typeof candidate.id !== 'string' || !candidate.id) {
    return null;
  }
  const badge =
    typeof candidate.badge === 'string' && candidate.badge.length > 0
      ? candidate.badge
      : harnessBadge(candidate.id);
  return {
    id: candidate.id,
    name: asString(candidate.name, candidate.id),
    badge,
    status: isHarnessHealthStatus(candidate.status) ? candidate.status : 'error',
    path: asString(candidate.path),
    version: asString(candidate.version),
    detail: asString(candidate.detail),
  };
}

export function normalizeHarnessHealthList(raw: unknown): HarnessHealth[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .map(normalizeHarnessHealth)
    .filter((item): item is HarnessHealth => item !== null);
}

function isAgySwarmMemberState(value: unknown): value is AgySwarmMemberState {
  return value === 'working' || value === 'waiting' || value === 'stopped' || value === 'killed';
}

function normalizeAgySwarmMember(raw: unknown): AgySwarmMember | null {
  if (!isRecord(raw)) return null;
  const name = asString(raw.name);
  if (!name) return null;
  const killed = Boolean(raw.killed);
  const rawState = raw.state;
  const state: AgySwarmMemberState = isAgySwarmMemberState(rawState)
    ? rawState
    : killed
      ? 'killed'
      : 'stopped';
  const member: AgySwarmMember = {
    name,
    conversationId: asString(raw.conversationId),
    role: asString(raw.role),
    state,
    killed,
  };
  if (typeof raw.desiredState === 'string' && raw.desiredState) member.desiredState = raw.desiredState;
  if (typeof raw.phase === 'string' && raw.phase) member.phase = raw.phase;
  if (typeof raw.wakeMode === 'string' && raw.wakeMode) member.wakeMode = raw.wakeMode;
  if (typeof raw.model === 'string' && raw.model) member.model = raw.model;
  if (typeof raw.appliedModel === 'string' && raw.appliedModel) member.appliedModel = raw.appliedModel;
  if (typeof raw.desiredModel === 'string' && raw.desiredModel) member.desiredModel = raw.desiredModel;
  if (typeof raw.workspaceMode === 'string' && raw.workspaceMode) member.workspaceMode = raw.workspaceMode;
  if (typeof raw.waitSince === 'number' && Number.isFinite(raw.waitSince)) member.waitSince = raw.waitSince;
  if (typeof raw.lastReadSeq === 'number' && Number.isFinite(raw.lastReadSeq)) member.lastReadSeq = raw.lastReadSeq;
  if (typeof raw.lastPostSeq === 'number' && Number.isFinite(raw.lastPostSeq)) member.lastPostSeq = raw.lastPostSeq;
  if (typeof raw.lastPostTime === 'string' && raw.lastPostTime) member.lastPostTime = raw.lastPostTime;
  if (typeof raw.lastPostSnippet === 'string' && raw.lastPostSnippet) member.lastPostSnippet = raw.lastPostSnippet;
  if (typeof raw.task === 'string' && raw.task) member.task = raw.task;
  return member;
}

function normalizeAgySwarmPlan(raw: unknown): AgySwarmPlan | undefined {
  if (!isRecord(raw)) return undefined;
  const plan: AgySwarmPlan = {};
  if (isRecord(raw.goal)) {
    plan.goal = {
      title: asString(raw.goal.title),
      line: asString(raw.goal.line),
    };
  }
  if (isRecord(raw.tasks)) {
    const tasks: Record<string, string> = {};
    for (const [k, v] of Object.entries(raw.tasks)) {
      if (typeof v === 'string') tasks[k] = v;
    }
    plan.tasks = tasks;
  }
  if (Array.isArray(raw.threads)) {
    const threads: AgySwarmPlanThread[] = [];
    for (const item of raw.threads) {
      if (!isRecord(item)) continue;
      threads.push({
        id: asString(item.id),
        title: asString(item.title),
        goal: asString(item.goal),
        tasks: asStringArray(item.tasks),
      });
    }
    plan.threads = threads;
  }
  return plan;
}

function normalizeAgySwarmPost(raw: unknown): AgySwarmPost | null {
  if (!isRecord(raw)) return null;
  const seq = asNumber(raw.seq, -1);
  if (seq < 0) return null;
  const post: AgySwarmPost = {
    seq,
    agent: asString(raw.agent),
    text: asString(raw.text),
  };
  if (typeof raw.time === 'string' && raw.time) post.time = raw.time;
  if (typeof raw.kind === 'string' && raw.kind) post.kind = raw.kind;
  if (typeof raw.channel === 'string' && raw.channel) post.channel = raw.channel;
  if (typeof raw.requestId === 'string' && raw.requestId) post.requestId = raw.requestId;
  post.mentions = Array.isArray(raw.mentions)
    ? raw.mentions.filter((m): m is string => typeof m === 'string')
    : [];
  return post;
}

function normalizeAgySwarmScreenshot(raw: unknown): AgySwarmScreenshot | null {
  if (!isRecord(raw)) return null;
  const path = asString(raw.path);
  const dataUrl = asString(raw.dataUrl);
  if (!path && !dataUrl) return null;
  const shot: AgySwarmScreenshot = {
    seq: asNumber(raw.seq, 0),
    agent: asString(raw.agent),
    path,
    caption: asString(raw.caption),
  };
  if (typeof raw.time === 'string' && raw.time) shot.time = raw.time;
  if (dataUrl) shot.dataUrl = dataUrl;
  return shot;
}

export function normalizeAgySwarmSnapshot(raw: unknown): AgySwarmSnapshot {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const members = Array.isArray(rec.members)
    ? rec.members.map(normalizeAgySwarmMember).filter((m): m is AgySwarmMember => m !== null)
    : [];
  const posts = Array.isArray(rec.posts)
    ? rec.posts.map(normalizeAgySwarmPost).filter((p): p is AgySwarmPost => p !== null)
    : [];
  const screenshots = Array.isArray(rec.screenshots)
    ? rec.screenshots
        .map(normalizeAgySwarmScreenshot)
        .filter((s): s is AgySwarmScreenshot => s !== null)
    : [];
  const snap: AgySwarmSnapshot = {
    threadId: asString(rec.threadId),
    sessionId: asString(rec.sessionId),
    swarmId: asString(rec.swarmId),
    exists: Boolean(rec.exists),
    title: asString(rec.title),
    live: Boolean(rec.live),
    workingCount: asNumber(rec.workingCount, 0),
    waitingCount: asNumber(rec.waitingCount, 0),
    stoppedCount: asNumber(rec.stoppedCount, 0),
    killedCount: asNumber(rec.killedCount, 0),
    postCount: asNumber(rec.postCount, posts.length),
    members,
    posts,
  };
  if (typeof rec.backend === 'string' && rec.backend) snap.backend = rec.backend;
  if (typeof rec.createdAt === 'string' && rec.createdAt) snap.createdAt = rec.createdAt;
  const plan = normalizeAgySwarmPlan(rec.plan);
  if (plan) snap.plan = plan;
  if (screenshots.length > 0) snap.screenshots = screenshots;
  return snap;
}

export function normalizeAgySwarmSnapshotList(raw: unknown): AgySwarmSnapshot[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate.map(normalizeAgySwarmSnapshot).filter((s) => s.threadId.length > 0);
}

export function normalizeAgySwarmLogEntry(raw: unknown): AgySwarmLogEntry | null {
  if (!isRecord(raw)) return null;
  const entry: AgySwarmLogEntry = {
    stepIndex: asNumber(raw.stepIndex, 0),
    type: asString(raw.type),
  };
  if (typeof raw.status === 'string' && raw.status) entry.status = raw.status;
  if (typeof raw.createdAt === 'string' && raw.createdAt) entry.createdAt = raw.createdAt;
  if (typeof raw.model === 'string' && raw.model) entry.model = raw.model;
  if (typeof raw.content === 'string' && raw.content) entry.content = raw.content;
  entry.toolNames = Array.isArray(raw.toolNames)
    ? raw.toolNames.filter((t): t is string => typeof t === 'string')
    : [];
  return entry;
}

export function normalizeAgySwarmLogEntryList(raw: unknown): AgySwarmLogEntry[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .map(normalizeAgySwarmLogEntry)
    .filter((entry): entry is AgySwarmLogEntry => entry !== null);
}

// --- VaultService normalizers ---

function isVaultCredentialKind(value: unknown): value is VaultCredentialKind {
  return value === 'secret' || value === 'password' || value === 'auth_code' || value === 'ssh_key';
}

export function normalizeVaultCredentialSummary(raw: unknown): VaultCredentialSummary | null {
  const src = unwrapEventData(raw);
  if (!isRecord(src) || typeof src.id !== 'string' || !src.id) {
    return null;
  }
  const summary: VaultCredentialSummary = {
    id: src.id,
    name: asString(src.name),
    kind: isVaultCredentialKind(src.kind) ? src.kind : 'secret',
    scope: asString(src.scope) || 'global',
    hasSecret: Boolean(src.hasSecret),
    createdAt: asString(src.createdAt),
    updatedAt: asString(src.updatedAt),
  };
  if (typeof src.envTag === 'string' && src.envTag) summary.envTag = src.envTag;
  if (typeof src.notes === 'string' && src.notes) summary.notes = src.notes;
  if (typeof src.envVar === 'string' && src.envVar) summary.envVar = src.envVar;
  if (src.autoInjectShell === true) summary.autoInjectShell = true;
  if (Array.isArray(src.domains)) {
    summary.domains = src.domains.filter((d): d is string => typeof d === 'string' && d.length > 0);
  }
  if (typeof src.username === 'string' && src.username) summary.username = src.username;
  if (typeof src.linkedAuthCodeId === 'string' && src.linkedAuthCodeId) {
    summary.linkedAuthCodeId = src.linkedAuthCodeId;
  }
  if (src.allowAgentRead === true) summary.allowAgentRead = true;
  if (typeof src.issuer === 'string' && src.issuer) summary.issuer = src.issuer;
  if (typeof src.account === 'string' && src.account) summary.account = src.account;
  if (typeof src.digits === 'number' && Number.isFinite(src.digits) && src.digits > 0) {
    summary.digits = Math.floor(src.digits);
  }
  if (typeof src.period === 'number' && Number.isFinite(src.period) && src.period > 0) {
    summary.period = Math.floor(src.period);
  }
  if (typeof src.algorithm === 'string' && src.algorithm) summary.algorithm = src.algorithm;
  if (typeof src.sshPublicKey === 'string' && src.sshPublicKey) {
    summary.sshPublicKey = src.sshPublicKey;
  }
  if (typeof src.sshKeyFingerprint === 'string' && src.sshKeyFingerprint) {
    summary.sshKeyFingerprint = src.sshKeyFingerprint;
  }
  if (src.hasPassphrase === true) summary.hasPassphrase = true;
  if (Array.isArray(src.allowedHosts)) {
    summary.allowedHosts = src.allowedHosts.filter(
      (h): h is string => typeof h === 'string' && h.length > 0,
    );
  }
  return summary;
}

export function normalizeVaultCredentialSummaryList(raw: unknown): VaultCredentialSummary[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .map(normalizeVaultCredentialSummary)
    .filter((item): item is VaultCredentialSummary => item !== null);
}

export function normalizeVaultCredentialDetail(raw: unknown): VaultCredentialDetail | null {
  const src = unwrapEventData(raw);
  const summary = normalizeVaultCredentialSummary(src);
  if (!summary || !isRecord(src)) return null;
  const detail: VaultCredentialDetail = { ...summary };
  if (typeof src.value === 'string' && src.value.length > 0) detail.value = src.value;
  if (typeof src.password === 'string' && src.password.length > 0) detail.password = src.password;
  if (typeof src.seed === 'string' && src.seed.length > 0) detail.seed = src.seed;
  if (typeof src.sshPrivateKey === 'string' && src.sshPrivateKey.length > 0) {
    detail.sshPrivateKey = src.sshPrivateKey;
  }
  if (typeof src.sshPassphrase === 'string' && src.sshPassphrase.length > 0) {
    detail.sshPassphrase = src.sshPassphrase;
  }
  return detail;
}

export function normalizeVaultOTPAuthParams(raw: unknown): VaultOTPAuthParams {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  return {
    issuer: asString(rec.issuer),
    account: asString(rec.account),
    seed: asString(rec.seed),
    digits: asNumber(rec.digits, 6),
    period: asNumber(rec.period, 30),
    algorithm: asString(rec.algorithm) || 'SHA1',
  };
}

export function normalizeVaultAuthCodeResult(raw: unknown): VaultAuthCodeResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const result: VaultAuthCodeResult = {
    credentialId: asString(rec.credentialId),
    name: asString(rec.name),
    code: asString(rec.code),
    expiresInSeconds: asNumber(rec.expiresInSeconds, 0),
    period: asNumber(rec.period, 30),
  };
  if (typeof rec.issuer === 'string' && rec.issuer) result.issuer = rec.issuer;
  if (typeof rec.account === 'string' && rec.account) result.account = rec.account;
  return result;
}

export function normalizeVaultAuditEntry(raw: unknown): VaultAuditEntry | null {
  if (!isRecord(raw)) return null;
  const entry: VaultAuditEntry = {
    id: asString(raw.id),
    timestamp: asString(raw.timestamp),
    action: asString(raw.action),
    outcome: asString(raw.outcome),
  };
  if (typeof raw.caller === 'string' && raw.caller) entry.caller = raw.caller;
  if (typeof raw.credentialId === 'string' && raw.credentialId) entry.credentialId = raw.credentialId;
  if (typeof raw.credentialName === 'string' && raw.credentialName) {
    entry.credentialName = raw.credentialName;
  }
  if (typeof raw.credentialKind === 'string' && raw.credentialKind) {
    entry.credentialKind = raw.credentialKind;
  }
  if (Array.isArray(raw.credentialIds)) {
    entry.credentialIds = raw.credentialIds.filter((s): s is string => typeof s === 'string');
  }
  if (typeof raw.target === 'string' && raw.target) entry.target = raw.target;
  if (typeof raw.workspaceId === 'string' && raw.workspaceId) entry.workspaceId = raw.workspaceId;
  if (typeof raw.scrubbedCount === 'number' && Number.isFinite(raw.scrubbedCount)) {
    entry.scrubbedCount = Math.floor(raw.scrubbedCount);
  }
  if (typeof raw.detail === 'string' && raw.detail) entry.detail = raw.detail;
  return entry;
}

export function normalizeVaultAuditList(raw: unknown): VaultAuditEntry[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .map(normalizeVaultAuditEntry)
    .filter((entry): entry is VaultAuditEntry => entry !== null);
}

export function normalizeVaultStatus(raw: unknown): VaultStatus {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const status: VaultStatus = {
    initialized: Boolean(rec.initialized),
    storageBackend: asString(rec.storageBackend),
    credentialCount: asNumber(rec.credentialCount, 0),
    secretCount: asNumber(rec.secretCount, 0),
    passwordCount: asNumber(rec.passwordCount, 0),
    authCodeCount: asNumber(rec.authCodeCount, 0),
  };
  if (typeof rec.sshKeyCount === 'number' && Number.isFinite(rec.sshKeyCount)) {
    status.sshKeyCount = Math.max(0, Math.floor(rec.sshKeyCount));
  }
  return status;
}

export function normalizeVaultMCPStatus(raw: unknown): VaultMCPStatus {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const status: VaultMCPStatus = {
    internalEnabled: Boolean(rec.internalEnabled),
    externalEnabled: Boolean(rec.externalEnabled),
    externalPort: asNumber(rec.externalPort, 18790),
    externalRunning: Boolean(rec.externalRunning),
    browserInternalEnabled: Boolean(rec.browserInternalEnabled),
    browserExternalEnabled: Boolean(rec.browserExternalEnabled),
  };
  if (typeof rec.internalUrl === 'string' && rec.internalUrl) status.internalUrl = rec.internalUrl;
  if (typeof rec.externalUrl === 'string' && rec.externalUrl) status.externalUrl = rec.externalUrl;
  if (typeof rec.externalToken === 'string' && rec.externalToken) {
    status.externalToken = rec.externalToken;
  }
  if (typeof rec.externalError === 'string' && rec.externalError) {
    status.externalError = rec.externalError;
  }
  return status;
}

export function normalizeBrowserImportPreview(raw: unknown): BrowserImportPreview {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const rawEntries = Array.isArray(rec.entries) ? rec.entries : [];
  const entries: BrowserImportPreviewEntry[] = rawEntries
    .filter((e): e is Record<string, unknown> => isRecord(e))
    .map((e) => {
      const entry: BrowserImportPreviewEntry = {
        row: asNumber(e.row, 0),
        name: asString(e.name),
        domains: asStringArray(e.domains),
      };
      if (typeof e.username === 'string' && e.username) entry.username = e.username;
      if (e.hasTOTP === true) entry.hasTOTP = true;
      if (e.duplicate === true) entry.duplicate = true;
      return entry;
    });
  const preview: BrowserImportPreview = {
    detectedFormat: asString(rec.detectedFormat) || 'unknown',
    totalRows: asNumber(rec.totalRows, 0),
    validRows: asNumber(rec.validRows, entries.length),
    duplicateCount: asNumber(rec.duplicateCount, 0),
    skippedCount: asNumber(rec.skippedCount, 0),
    entries,
  };
  const warnings = asStringArray(rec.warnings);
  if (warnings.length > 0) preview.warnings = warnings;
  return preview;
}

export function normalizeBrowserImportResult(raw: unknown): BrowserImportResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const result: BrowserImportResult = {
    detectedFormat: asString(rec.detectedFormat) || 'unknown',
    imported: asNumber(rec.imported, 0),
    updated: asNumber(rec.updated, 0),
    skipped: asNumber(rec.skipped, 0),
    authCodesImported: asNumber(rec.authCodesImported, 0),
  };
  const warnings = asStringArray(rec.warnings);
  if (warnings.length > 0) result.warnings = warnings;
  return result;
}

export function normalizeDetectedBrowserList(raw: unknown): DetectedBrowser[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .filter((b): b is Record<string, unknown> => isRecord(b) && typeof b.id === 'string')
    .map((b) => {
      const out: DetectedBrowser = {
        id: asString(b.id),
        name: asString(b.name) || asString(b.id),
        installed: Boolean(b.installed),
        profileFound: Boolean(b.profileFound),
        exportUrl: asString(b.exportUrl),
        exportSteps: asString(b.exportSteps),
        canLaunchExport: Boolean(b.canLaunchExport),
      };
      if (typeof b.binaryPath === 'string' && b.binaryPath) out.binaryPath = b.binaryPath;
      return out;
    });
}

export function normalizeDiscoveredBrowserCSVList(raw: unknown): DiscoveredBrowserCSV[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .filter((f): f is Record<string, unknown> => isRecord(f) && typeof f.path === 'string')
    .map((f) => ({
      path: asString(f.path),
      filename: asString(f.filename),
      dirLabel: asString(f.dirLabel),
      browserHint: asString(f.browserHint),
      detectedFormat: asString(f.detectedFormat) || 'chrome',
      totalRows: asNumber(f.totalRows, 0),
      validRows: asNumber(f.validRows, 0),
      duplicateCount: asNumber(f.duplicateCount, 0),
      sizeBytes: asNumber(f.sizeBytes, 0),
      modTime: asString(f.modTime),
    }));
}

export function normalizeLaunchBrowserExportResult(raw: unknown): LaunchBrowserExportResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  return {
    browserId: asString(rec.browserId),
    browserName: asString(rec.browserName),
    exportUrl: asString(rec.exportUrl),
    launched: Boolean(rec.launched),
    detail: asString(rec.detail),
  };
}

export function normalizeDiscoveredDotEnvFileList(raw: unknown): DiscoveredDotEnvFile[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .filter((f): f is Record<string, unknown> => isRecord(f) && typeof f.path === 'string')
    .map((f) => {
      const item: DiscoveredDotEnvFile = {
        path: asString(f.path),
        relPath: asString(f.relPath) || asString(f.filename),
        filename: asString(f.filename),
        totalKeys: asNumber(f.totalKeys, 0),
        secretKeys: asNumber(f.secretKeys, 0),
        duplicateCount: asNumber(f.duplicateCount, 0),
        sizeBytes: asNumber(f.sizeBytes, 0),
        modTime: asString(f.modTime),
      };
      if (typeof f.workspaceId === 'string' && f.workspaceId) item.workspaceId = f.workspaceId;
      if (typeof f.workspaceName === 'string' && f.workspaceName) {
        item.workspaceName = f.workspaceName;
      }
      if (typeof f.inferredEnvTag === 'string' && f.inferredEnvTag) {
        item.inferredEnvTag = f.inferredEnvTag;
      }
      return item;
    });
}

export function normalizeDotEnvImportPreview(raw: unknown): DotEnvImportPreview {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const rawEntries = Array.isArray(rec.entries) ? rec.entries : [];
  const entries: DotEnvPreviewEntry[] = rawEntries
    .filter((e): e is Record<string, unknown> => isRecord(e) && typeof e.key === 'string')
    .map((e) => {
      const entry: DotEnvPreviewEntry = {
        line: asNumber(e.line, 0),
        key: asString(e.key),
        suggestedName: asString(e.suggestedName) || asString(e.key),
        likelySecret: Boolean(e.likelySecret),
        valueLength: asNumber(e.valueLength, 0),
      };
      if (e.duplicate === true) entry.duplicate = true;
      if (e.empty === true) entry.empty = true;
      return entry;
    });
  const preview: DotEnvImportPreview = {
    totalLines: asNumber(rec.totalLines, 0),
    validKeys: asNumber(rec.validKeys, entries.filter((e) => !e.empty).length),
    secretKeys: asNumber(rec.secretKeys, entries.filter((e) => e.likelySecret && !e.empty).length),
    duplicateCount: asNumber(rec.duplicateCount, 0),
    skippedCount: asNumber(rec.skippedCount, 0),
    entries,
  };
  if (typeof rec.filePath === 'string' && rec.filePath) preview.filePath = rec.filePath;
  if (typeof rec.filename === 'string' && rec.filename) preview.filename = rec.filename;
  if (typeof rec.inferredEnvTag === 'string' && rec.inferredEnvTag) {
    preview.inferredEnvTag = rec.inferredEnvTag;
  }
  const warnings = asStringArray(rec.warnings);
  if (warnings.length > 0) preview.warnings = warnings;
  return preview;
}

export function normalizeDotEnvImportResult(raw: unknown): DotEnvImportResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const result: DotEnvImportResult = {
    imported: asNumber(rec.imported, 0),
    updated: asNumber(rec.updated, 0),
    skipped: asNumber(rec.skipped, 0),
  };
  if (typeof rec.filename === 'string' && rec.filename) result.filename = rec.filename;
  const warnings = asStringArray(rec.warnings);
  if (warnings.length > 0) result.warnings = warnings;
  return result;
}

export function normalizeVaultEntryRequest(raw: unknown): VaultEntryRequest | null {
  const src = unwrapEventData(raw);
  if (!isRecord(src)) return null;
  const id = asString(src.id);
  const name = asString(src.name);
  if (!id || !name) return null;
  const kindRaw = asString(src.kind);
  const kind: VaultCredentialKind =
    kindRaw === 'secret' || kindRaw === 'password' || kindRaw === 'auth_code' || kindRaw === 'ssh_key'
      ? kindRaw
      : 'secret';
  const req: VaultEntryRequest = {
    id,
    kind,
    name,
    reason: asString(src.reason),
  };
  if (typeof src.threadId === 'string' && src.threadId) req.threadId = src.threadId;
  if (typeof src.caller === 'string' && src.caller) req.caller = src.caller;
  if (typeof src.envVar === 'string' && src.envVar) req.envVar = src.envVar;
  const domains = asStringArray(src.domains);
  if (domains.length > 0) req.domains = domains;
  if (typeof src.username === 'string' && src.username) req.username = src.username;
  if (typeof src.issuer === 'string' && src.issuer) req.issuer = src.issuer;
  if (typeof src.account === 'string' && src.account) req.account = src.account;
  const allowedHosts = asStringArray(src.allowedHosts);
  if (allowedHosts.length > 0) req.allowedHosts = allowedHosts;
  if (typeof src.scope === 'string' && src.scope) req.scope = src.scope;
  if (typeof src.createdAt === 'string' && src.createdAt) req.createdAt = src.createdAt;
  return req;
}

export function normalizeVaultEntryRequestList(raw: unknown): VaultEntryRequest[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .map(normalizeVaultEntryRequest)
    .filter((r): r is VaultEntryRequest => r !== null);
}

export function normalizeResolveVaultRequestResult(raw: unknown): ResolveVaultRequestResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const result: ResolveVaultRequestResult = {
    requestId: asString(rec.requestId),
    approved: Boolean(rec.approved),
  };
  if (typeof rec.reason === 'string' && rec.reason) result.reason = rec.reason;
  const cred = normalizeVaultCredentialSummary(rec.credential);
  if (cred) result.credential = cred;
  return result;
}

// --- VoiceService normalizers ---

export function normalizeVoiceConfig(raw: unknown): VoiceConfig {
  const rec = isRecord(raw) ? raw : {};
  const cfg: VoiceConfig = {
    enabled: rec.enabled !== false,
    modelId: asString(rec.modelId) || 'base.en',
    autoSend: Boolean(rec.autoSend),
    livePreview: rec.livePreview !== false,
    holdDelayMs: asNumber(rec.holdDelayMs, 300),
    language: asString(rec.language) || 'en',
  };
  if (typeof rec.customBinaryPath === 'string' && rec.customBinaryPath) {
    cfg.customBinaryPath = rec.customBinaryPath;
  }
  if (typeof rec.customServerUrl === 'string' && rec.customServerUrl) {
    cfg.customServerUrl = rec.customServerUrl;
  }
  return cfg;
}

export function normalizeVoiceModelInfo(raw: unknown): VoiceModelInfo | null {
  if (!isRecord(raw)) return null;
  const id = asString(raw.id);
  if (!id) return null;
  const info: VoiceModelInfo = {
    id,
    name: asString(raw.name) || id,
    filename: asString(raw.filename),
    sizeBytes: asNumber(raw.sizeBytes, 0),
    sizeLabel: asString(raw.sizeLabel),
    description: asString(raw.description),
    multilingual: Boolean(raw.multilingual),
    installed: Boolean(raw.installed),
  };
  if (typeof raw.path === 'string' && raw.path) info.path = raw.path;
  if (typeof raw.actualBytes === 'number' && Number.isFinite(raw.actualBytes) && raw.actualBytes > 0) {
    info.actualBytes = raw.actualBytes;
  }
  return info;
}

export function normalizeVoiceStatus(raw: unknown): VoiceStatus {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const models = Array.isArray(rec.models)
    ? rec.models.map(normalizeVoiceModelInfo).filter((m): m is VoiceModelInfo => m !== null)
    : [];
  const cfg = normalizeVoiceConfig(rec.config);
  const st: VoiceStatus = {
    config: cfg,
    engineInstalled: Boolean(rec.engineInstalled),
    engineKind: asString(rec.engineKind),
    serverRunning: Boolean(rec.serverRunning),
    activeModelId: asString(rec.activeModelId) || cfg.modelId,
    activeModelReady: Boolean(rec.activeModelReady),
    downloading: Boolean(rec.downloading),
    downloadProgress: Math.max(0, Math.min(100, asNumber(rec.downloadProgress, 0))),
    models,
  };
  if (typeof rec.engineBinary === 'string' && rec.engineBinary) st.engineBinary = rec.engineBinary;
  if (typeof rec.downloadTarget === 'string' && rec.downloadTarget) {
    st.downloadTarget = rec.downloadTarget;
  }
  if (typeof rec.lastError === 'string' && rec.lastError) st.lastError = rec.lastError;
  if (typeof rec.platformHint === 'string' && rec.platformHint) st.platformHint = rec.platformHint;
  return st;
}

export function normalizeTranscriptResult(raw: unknown): TranscriptResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const res: TranscriptResult = {
    text: asString(rec.text),
    durationMs: asNumber(rec.durationMs, 0),
    modelId: asString(rec.modelId),
    engineKind: asString(rec.engineKind),
    isPreview: Boolean(rec.isPreview),
  };
  if (typeof rec.rawText === 'string' && rec.rawText) res.rawText = rec.rawText;
  return res;
}

// --- BrowserService normalizers ---

function normalizeBrowserRect(raw: unknown): BrowserRect | undefined {
  if (!isRecord(raw)) return undefined;
  const x = asNumber(raw.x, Number.NaN);
  const y = asNumber(raw.y, Number.NaN);
  const width = asNumber(raw.width ?? raw.w, Number.NaN);
  const height = asNumber(raw.height ?? raw.h, Number.NaN);
  if (!Number.isFinite(x) || !Number.isFinite(y) || !Number.isFinite(width) || !Number.isFinite(height)) {
    return undefined;
  }
  return { x, y, width, height };
}

function normalizeBrowserVaultMatch(raw: unknown): BrowserVaultMatch | null {
  if (!isRecord(raw)) return null;
  const id = asString(raw.id || raw.credentialId);
  const name = asString(raw.name || raw.credentialName);
  if (!id && !name) return null;
  const match: BrowserVaultMatch = {
    id: id || name,
    name: name || id,
    kind: asString(raw.kind) || 'password',
  };
  if (typeof raw.username === 'string' && raw.username) match.username = raw.username;
  if (typeof raw.issuer === 'string' && raw.issuer) match.issuer = raw.issuer;
  if (typeof raw.account === 'string' && raw.account) match.account = raw.account;
  if (Array.isArray(raw.domains)) {
    match.domains = raw.domains.filter((d): d is string => typeof d === 'string' && d.length > 0);
  }
  if (typeof raw.linkedAuthCodeId === 'string' && raw.linkedAuthCodeId) {
    match.linkedAuthCodeId = raw.linkedAuthCodeId;
  }
  return match;
}

function normalizeBrowserVaultMatches(raw: unknown): BrowserVaultMatch[] {
  if (Array.isArray(raw)) {
    return raw
      .map(normalizeBrowserVaultMatch)
      .filter((m): m is BrowserVaultMatch => m !== null);
  }
  if (isRecord(raw)) {
    const out: BrowserVaultMatch[] = [];
    if (Array.isArray(raw.passwords)) {
      for (const item of raw.passwords) {
        const m = normalizeBrowserVaultMatch(item);
        if (m) out.push({ ...m, kind: m.kind || 'password' });
      }
    }
    if (Array.isArray(raw.authCodes)) {
      for (const item of raw.authCodes) {
        const m = normalizeBrowserVaultMatch(item);
        if (m) out.push({ ...m, kind: m.kind || 'auth_code' });
      }
    }
    return out;
  }
  return [];
}

export function normalizeBrowserTabInfo(raw: unknown): BrowserTabInfo | null {
  const src = unwrapEventData(raw);
  if (!isRecord(src)) return null;
  const tabId = asString(src.tabId || src.id);
  if (!tabId) return null;
  const url = asString(src.url || src.committedUrl);
  const committedUrl = asString(src.committedUrl || src.url);
  const info: BrowserTabInfo = {
    tabId,
    url,
    committedUrl,
    title: asString(src.title),
    state: asString(src.state) || 'active',
    inputMode: src.inputMode === 'human' ? 'human' : 'agent',
    engine: asString(src.engine),
    width: asNumber(src.width, 1280),
    height: asNumber(src.height, 800),
    snapshotEpoch: asNumber(src.snapshotEpoch, 0),
    vaultMatches: normalizeBrowserVaultMatches(src.vaultMatches),
  };
  if (typeof src.origin === 'string' && src.origin) info.origin = src.origin;
  if (typeof src.profile === 'string' && src.profile) info.profile = src.profile;
  if (typeof src.humanReason === 'string' && src.humanReason) info.humanReason = src.humanReason;
  if (src.hasTaintedFields === true) info.hasTaintedFields = true;
  if (typeof src.nativeWindowOpen === 'boolean') {
    info.nativeWindowOpen = src.nativeWindowOpen;
  } else if (typeof src.nativeWindowVisible === 'boolean') {
    info.nativeWindowOpen = src.nativeWindowVisible;
  }
  if (typeof src.embedded === 'boolean') {
    info.embedded = src.embedded;
  }
  if (typeof src.error === 'string' && src.error) info.error = src.error;
  else if (typeof src.lastError === 'string' && src.lastError) info.error = src.lastError;
  if (typeof src.createdAt === 'string' && src.createdAt) info.createdAt = src.createdAt;
  if (typeof src.updatedAt === 'string' && src.updatedAt) info.updatedAt = src.updatedAt;
  return info;
}

export function normalizeBrowserTabList(raw: unknown): BrowserTabInfo[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .map((item) => (isRecord(item) ? normalizeBrowserTabInfo(item) : null))
    .filter((tab): tab is BrowserTabInfo => tab !== null);
}

export function normalizeBrowserStatus(raw: unknown): BrowserStatus {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const availableEngines = Array.isArray(rec.availableEngines)
    ? rec.availableEngines.filter((e): e is string => typeof e === 'string' && e.length > 0)
    : [];
  const st: BrowserStatus = {
    configuredEngine: asString(rec.configuredEngine || rec.engine) || 'auto',
    activeEngine: asString(rec.activeEngine),
    availableEngines,
    openTabs: asNumber(rec.openTabs, 0),
    workerRunning: Boolean(rec.workerRunning ?? rec.running),
  };
  if (typeof rec.chromiumBinary === 'string' && rec.chromiumBinary) {
    st.chromiumBinary = rec.chromiumBinary;
  }
  if (typeof rec.geckoBinary === 'string' && rec.geckoBinary) st.geckoBinary = rec.geckoBinary;
  if (typeof rec.embeddedCef === 'boolean') st.embeddedCef = rec.embeddedCef;
  if (typeof rec.lastError === 'string' && rec.lastError) st.lastError = rec.lastError;
  return st;
}

export function normalizeBrowserDOMRef(raw: unknown): BrowserDOMRef | null {
  if (!isRecord(raw)) return null;
  const ref = asString(raw.ref);
  if (!ref) return null;
  const tag = asString(raw.tag) || asString(raw.role) || 'element';
  const entry: BrowserDOMRef = {
    ref,
    role: asString(raw.role) || tag,
    tag,
  };
  if (typeof raw.name === 'string' && raw.name) entry.name = raw.name;
  if (typeof raw.label === 'string' && raw.label) entry.label = raw.label;
  if (typeof raw.text === 'string' && raw.text) entry.text = raw.text;
  if (typeof raw.value === 'string' && raw.value) entry.value = raw.value;
  if (typeof raw.inputType === 'string' && raw.inputType) entry.inputType = raw.inputType;
  if (typeof raw.autocomplete === 'string' && raw.autocomplete) entry.autocomplete = raw.autocomplete;
  if (typeof raw.placeholder === 'string' && raw.placeholder) entry.placeholder = raw.placeholder;
  if (typeof raw.href === 'string' && raw.href) entry.href = raw.href;
  if (raw.tainted === true) entry.tainted = true;
  if (typeof raw.visible === 'boolean') entry.visible = raw.visible;
  if (raw.disabled === true) entry.disabled = true;
  if (raw.checked === true) entry.checked = true;
  if (raw.focused === true) entry.focused = true;
  if (typeof raw.frameOrigin === 'string' && raw.frameOrigin) entry.frameOrigin = raw.frameOrigin;
  const rect = normalizeBrowserRect(raw.rect ?? raw.bbox ?? raw.bounds);
  if (rect) entry.rect = rect;
  return entry;
}

export function normalizeBrowserSnapshotResult(raw: unknown): BrowserSnapshotResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const refs = Array.isArray(rec.refs)
    ? rec.refs.map(normalizeBrowserDOMRef).filter((r): r is BrowserDOMRef => r !== null)
    : [];
  const res: BrowserSnapshotResult = {
    tabId: asString(rec.tabId),
    committedUrl: asString(rec.committedUrl || rec.url),
    snapshotEpoch: asNumber(rec.snapshotEpoch, 0),
    refs,
    treeText: asString(rec.treeText),
  };
  if (typeof rec.origin === 'string' && rec.origin) res.origin = rec.origin;
  if (typeof rec.title === 'string' && rec.title) res.title = rec.title;
  if (rec.humanRequired === true) res.humanRequired = true;
  if (typeof rec.humanReason === 'string' && rec.humanReason) res.humanReason = rec.humanReason;
  return res;
}

export function normalizeBrowserConsoleEntry(raw: unknown): BrowserConsoleEntry | null {
  if (!isRecord(raw)) return null;
  const entry: BrowserConsoleEntry = {
    seq: asNumber(raw.seq, 0),
    timestamp: asString(raw.timestamp),
    level: asString(raw.level) || 'log',
    text: asString(raw.text || raw.message),
  };
  const sourceUrl = asString(raw.sourceUrl || raw.source || raw.url);
  if (sourceUrl) entry.sourceUrl = sourceUrl;
  if (typeof raw.line === 'number' && Number.isFinite(raw.line) && raw.line > 0) {
    entry.line = Math.floor(raw.line);
  }
  return entry;
}

export function normalizeBrowserConsoleList(raw: unknown): BrowserConsoleEntry[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .map(normalizeBrowserConsoleEntry)
    .filter((e): e is BrowserConsoleEntry => e !== null);
}

export function normalizeBrowserNetworkEntry(raw: unknown): BrowserNetworkEntry | null {
  if (!isRecord(raw)) return null;
  const requestId = asString(raw.requestId || raw.id);
  const url = asString(raw.url);
  if (!requestId && !url) return null;
  const entry: BrowserNetworkEntry = {
    requestId: requestId || `${asString(raw.method)}:${url}:${asString(raw.timestamp)}`,
    timestamp: asString(raw.timestamp),
    method: asString(raw.method) || 'GET',
    url,
    status: asNumber(raw.status, 0),
  };
  if (typeof raw.host === 'string' && raw.host) entry.host = raw.host;
  const contentType = asString(raw.contentType || raw.resourceType);
  if (contentType) entry.contentType = contentType;
  if (raw.blocked === true) entry.blocked = true;
  if (typeof raw.blockReason === 'string' && raw.blockReason) entry.blockReason = raw.blockReason;
  if (typeof raw.durationMs === 'number' && Number.isFinite(raw.durationMs)) {
    entry.durationMs = raw.durationMs;
  }
  if (typeof raw.sizeBytes === 'number' && Number.isFinite(raw.sizeBytes)) {
    entry.sizeBytes = raw.sizeBytes;
  }
  if (typeof raw.error === 'string' && raw.error) entry.error = raw.error;
  return entry;
}

export function normalizeBrowserNetworkList(raw: unknown): BrowserNetworkEntry[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .map(normalizeBrowserNetworkEntry)
    .filter((e): e is BrowserNetworkEntry => e !== null);
}

export function normalizeBrowserNavigateResult(raw: unknown): BrowserNavigateResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const res: BrowserNavigateResult = {
    tabId: asString(rec.tabId),
    status: typeof rec.status === 'string' ? rec.status : 'ok',
    committedUrl: asString(rec.committedUrl || rec.url),
    title: asString(rec.title),
    snapshotEpoch: asNumber(rec.snapshotEpoch, 0),
    vaultMatches: normalizeBrowserVaultMatches(rec.vaultMatches),
  };
  if (typeof rec.httpStatus === 'number' && Number.isFinite(rec.httpStatus)) {
    res.httpStatus = rec.httpStatus;
  } else if (typeof rec.status === 'number' && Number.isFinite(rec.status)) {
    res.httpStatus = rec.status;
  }
  if (typeof rec.origin === 'string' && rec.origin) res.origin = rec.origin;
  if (typeof rec.humanChallenge === 'string' && rec.humanChallenge) {
    res.humanChallenge = rec.humanChallenge;
  } else if (typeof rec.humanReason === 'string' && rec.humanReason) {
    res.humanChallenge = rec.humanReason;
  }
  return res;
}

export function normalizeBrowserFillLoginResult(raw: unknown): BrowserFillLoginResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const res: BrowserFillLoginResult = {
    filled: Boolean(rec.filled),
    credentialId: asString(rec.credentialId),
    matchedDomain: asString(rec.matchedDomain),
  };
  if (typeof rec.credentialName === 'string' && rec.credentialName) {
    res.credentialName = rec.credentialName;
  }
  if (typeof rec.submitted === 'boolean') res.submitted = rec.submitted;
  return res;
}

export function normalizeBrowserFillAuthCodeResult(raw: unknown): BrowserFillAuthCodeResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const res: BrowserFillAuthCodeResult = {
    filled: Boolean(rec.filled),
    credentialId: asString(rec.credentialId),
    expiresInSeconds: asNumber(rec.expiresInSeconds, 0),
  };
  if (typeof rec.credentialName === 'string' && rec.credentialName) {
    res.credentialName = rec.credentialName;
  }
  if (typeof rec.submitted === 'boolean') res.submitted = rec.submitted;
  return res;
}

export function normalizeBrowserScreenshotResult(raw: unknown): BrowserScreenshotResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const res: BrowserScreenshotResult = {
    tabId: asString(rec.tabId),
    mimeType: asString(rec.mimeType) || 'image/png',
    dataBase64: asString(rec.dataBase64),
    width: asNumber(rec.width, 0),
    height: asNumber(rec.height, 0),
  };
  const redactedRaw = rec.redactedCount ?? rec.maskedRects;
  if (typeof redactedRaw === 'number' && Number.isFinite(redactedRaw) && redactedRaw >= 0) {
    res.redactedCount = Math.floor(redactedRaw);
  }
  if (
    typeof rec.snapshotEpoch === 'number' &&
    Number.isFinite(rec.snapshotEpoch) &&
    rec.snapshotEpoch > 0
  ) {
    res.snapshotEpoch = Math.floor(rec.snapshotEpoch);
  }
  return res;
}

export function normalizeBrowserMCPStatus(raw: unknown): BrowserMCPStatus {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const availableEngines = Array.isArray(rec.availableEngines)
    ? rec.availableEngines.filter((e): e is string => typeof e === 'string' && e.length > 0)
    : [];
  const status: BrowserMCPStatus = {
    internalEnabled: Boolean(rec.internalEnabled),
    externalEnabled: Boolean(rec.externalEnabled),
    externalPort: asNumber(rec.externalPort, 18791),
    externalRunning: Boolean(rec.externalRunning),
    engine: asString(rec.engine) || 'auto',
    activeEngine: asString(rec.activeEngine),
    availableEngines,
    openTabs: asNumber(rec.openTabs, 0),
  };
  if (typeof rec.internalUrl === 'string' && rec.internalUrl) status.internalUrl = rec.internalUrl;
  if (typeof rec.externalUrl === 'string' && rec.externalUrl) status.externalUrl = rec.externalUrl;
  if (typeof rec.externalToken === 'string' && rec.externalToken) {
    status.externalToken = rec.externalToken;
  }
  if (typeof rec.externalError === 'string' && rec.externalError) {
    status.externalError = rec.externalError;
  }
  if (typeof rec.customBinaryPath === 'string' && rec.customBinaryPath) {
    status.customBinaryPath = rec.customBinaryPath;
  }
  if (typeof rec.chromiumBinary === 'string' && rec.chromiumBinary) {
    status.chromiumBinary = rec.chromiumBinary;
  }
  if (typeof rec.geckoBinary === 'string' && rec.geckoBinary) {
    status.geckoBinary = rec.geckoBinary;
  }
  if (typeof rec.embeddedCef === 'boolean') {
    status.embeddedCef = rec.embeddedCef;
  }
  return status;
}

export function normalizeBrowserOpenEvent(raw: unknown): BrowserOpenEvent | null {
  const src = unwrapEventData(raw);
  if (!isRecord(src)) return null;
  const tabId = asString(src.tabId);
  if (!tabId) return null;
  return {
    tabId,
    url: asString(src.url),
    title: asString(src.title),
  };
}

export function normalizeBrowserHumanEvent(raw: unknown): BrowserHumanEvent | null {
  const src = unwrapEventData(raw);
  if (!isRecord(src)) return null;
  const tabId = asString(src.tabId);
  if (!tabId) return null;
  return {
    tabId,
    url: asString(src.url),
    reason: asString(src.reason),
  };
}

// --- EnvService & Workspace FS normalizers ---

function isEnvironmentState(value: unknown): value is EnvironmentState {
  return (
    value === 'unknown' ||
    value === 'stopped' ||
    value === 'starting' ||
    value === 'running' ||
    value === 'stopping' ||
    value === 'ready' ||
    value === 'error' ||
    value === 'unavailable'
  );
}

export function normalizeEnvironmentMountSpec(raw: unknown): EnvironmentMountSpec | null {
  if (!isRecord(raw)) return null;
  const hostPath = asString(raw.hostPath);
  const guestPath = asString(raw.guestPath);
  const rawSpec = asString(raw.raw);
  if (!hostPath && !guestPath && !rawSpec) return null;
  const spec: EnvironmentMountSpec = {
    raw: rawSpec,
    hostPath,
    guestPath,
    readOnly: raw.readOnly !== false,
  };
  if (typeof raw.tag === 'string' && raw.tag) spec.tag = raw.tag;
  return spec;
}

export function normalizeEnvironmentStatus(raw: unknown): EnvironmentStatus {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const status: EnvironmentStatus = {
    repoRoot: asString(rec.repoRoot),
    target: asString(rec.target) || 'local',
    state: isEnvironmentState(rec.state) ? rec.state : 'unknown',
    summary: asString(rec.summary),
    hostOs: asString(rec.hostOs),
    supportedOnHost: Boolean(rec.supportedOnHost),
    forwardMcp: Boolean(rec.forwardMcp),
    canStart: Boolean(rec.canStart),
    canStop: Boolean(rec.canStop),
    canAttach: Boolean(rec.canAttach),
    checkedAt: asString(rec.checkedAt),
  };
  if (typeof rec.workspaceId === 'string' && rec.workspaceId) status.workspaceId = rec.workspaceId;
  if (typeof rec.detail === 'string' && rec.detail) status.detail = rec.detail;
  if (typeof rec.error === 'string' && rec.error) status.error = rec.error;
  if (typeof rec.guestIp === 'string' && rec.guestIp) status.guestIp = rec.guestIp;
  if (typeof rec.guestWorkDir === 'string' && rec.guestWorkDir) {
    status.guestWorkDir = rec.guestWorkDir;
  }
  if (typeof rec.distro === 'string' && rec.distro) status.distro = rec.distro;
  if (typeof rec.vmName === 'string' && rec.vmName) status.vmName = rec.vmName;
  if (typeof rec.host === 'string' && rec.host) status.host = rec.host;
  if (typeof rec.user === 'string' && rec.user) status.user = rec.user;
  if (typeof rec.port === 'number' && Number.isFinite(rec.port) && rec.port > 0) {
    status.port = Math.floor(rec.port);
  }
  if (typeof rec.credentialId === 'string' && rec.credentialId) {
    status.credentialId = rec.credentialId;
  }
  if (typeof rec.credentialBound === 'boolean') {
    status.credentialBound = rec.credentialBound;
  }
  if (typeof rec.hostKeyPolicy === 'string' && rec.hostKeyPolicy) {
    status.hostKeyPolicy = rec.hostKeyPolicy;
  }
  if (Array.isArray(rec.mounts)) {
    const mounts = rec.mounts
      .map(normalizeEnvironmentMountSpec)
      .filter((m): m is EnvironmentMountSpec => m !== null);
    if (mounts.length > 0) status.mounts = mounts;
  }
  if (typeof rec.sandboxMode === 'string' && rec.sandboxMode) {
    status.sandboxMode = rec.sandboxMode;
  }
  if (typeof rec.sandboxNetwork === 'string' && rec.sandboxNetwork) {
    status.sandboxNetwork = rec.sandboxNetwork;
  }
  if (typeof rec.sandboxBackend === 'string' && rec.sandboxBackend) {
    status.sandboxBackend = rec.sandboxBackend;
  }
  if (typeof rec.helperMode === 'string' && rec.helperMode) {
    status.helperMode = rec.helperMode;
  }
  if (typeof rec.helperInstalled === 'boolean') {
    status.helperInstalled = rec.helperInstalled;
  }
  if (typeof rec.helperVersion === 'string' && rec.helperVersion) {
    status.helperVersion = rec.helperVersion;
  }
  if (typeof rec.helperPath === 'string' && rec.helperPath) {
    status.helperPath = rec.helperPath;
  }
  return status;
}

export function normalizeEnvironmentStatusList(raw: unknown): EnvironmentStatus[] {
  if (!Array.isArray(raw)) return [];
  const candidate = raw.length === 1 && Array.isArray(raw[0]) ? raw[0] : raw;
  return candidate
    .filter((item): item is Record<string, unknown> => isRecord(item))
    .map((item) => normalizeEnvironmentStatus(item));
}

function normalizeWSLDistroInfo(raw: unknown): WSLDistroInfo | null {
  if (!isRecord(raw)) return null;
  const name = asString(raw.name);
  if (!name) return null;
  return {
    name,
    state: asString(raw.state),
    version: asString(raw.version),
    default: Boolean(raw.default),
  };
}

function normalizeTartVMInfo(raw: unknown): TartVMInfo | null {
  if (!isRecord(raw)) return null;
  const name = asString(raw.name);
  if (!name) return null;
  const info: TartVMInfo = {
    name,
    state: asString(raw.state),
  };
  if (typeof raw.source === 'string' && raw.source) info.source = raw.source;
  if (typeof raw.ip === 'string' && raw.ip) info.ip = raw.ip;
  if (typeof raw.diskGb === 'number' && Number.isFinite(raw.diskGb) && raw.diskGb > 0) {
    info.diskGb = raw.diskGb;
  }
  return info;
}

export function normalizeEnvironmentDiscovery(raw: unknown): EnvironmentDiscovery {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const wslDistros = Array.isArray(rec.wslDistros)
    ? rec.wslDistros.map(normalizeWSLDistroInfo).filter((d): d is WSLDistroInfo => d !== null)
    : [];
  const tartVms = Array.isArray(rec.tartVms)
    ? rec.tartVms.map(normalizeTartVMInfo).filter((v): v is TartVMInfo => v !== null)
    : [];
  return {
    hostOs: asString(rec.hostOs),
    wslAvailable: Boolean(rec.wslAvailable),
    wslDistros,
    tartAvailable: Boolean(rec.tartAvailable),
    tartVms,
    sshAvailable: Boolean(rec.sshAvailable),
  };
}

export function normalizeSandboxCapabilities(raw: unknown): SandboxCapabilities {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  return {
    os: asString(rec.os),
    arch: asString(rec.arch),
    backend: asString(rec.backend) || 'none',
    available: Boolean(rec.available),
    networkIsolation: Boolean(rec.networkIsolation),
    fsReadOnlyEnforced: Boolean(rec.fsReadOnlyEnforced),
    detail: asString(rec.detail),
  };
}

export function normalizeBundledHelperBinary(raw: unknown): BundledHelperBinary | null {
  if (!isRecord(raw)) return null;
  const filename = asString(raw.filename);
  const os = asString(raw.os);
  const arch = asString(raw.arch);
  if (!filename && !os && !arch) return null;
  const bin: BundledHelperBinary = {
    os,
    arch,
    filename,
    sha256: asString(raw.sha256),
    sizeBytes: asNumber(raw.sizeBytes, 0),
    verified: Boolean(raw.verified),
  };
  if (typeof raw.path === 'string' && raw.path) {
    bin.path = raw.path;
  }
  return bin;
}

export function normalizeHelperBundleInfo(raw: unknown): HelperBundleInfo {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const binaries = Array.isArray(rec.binaries)
    ? rec.binaries
        .map(normalizeBundledHelperBinary)
        .filter((b): b is BundledHelperBinary => b !== null)
    : [];
  const info: HelperBundleInfo = {
    available: Boolean(rec.available),
    binaries,
  };
  if (typeof rec.dir === 'string' && rec.dir) info.dir = rec.dir;
  if (typeof rec.version === 'string' && rec.version) info.version = rec.version;
  if (
    typeof rec.protocolVersion === 'number' &&
    Number.isFinite(rec.protocolVersion) &&
    rec.protocolVersion > 0
  ) {
    info.protocolVersion = Math.floor(rec.protocolVersion);
  }
  if (typeof rec.error === 'string' && rec.error) info.error = rec.error;
  return info;
}

export function normalizeHelperBootstrapResult(raw: unknown): HelperBootstrapResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const res: HelperBootstrapResult = {
    target: asString(rec.target),
    helperPath: asString(rec.helperPath),
    os: asString(rec.os),
    arch: asString(rec.arch),
    version: asString(rec.version),
    protocolVersion: asNumber(rec.protocolVersion, 0),
    sha256: asString(rec.sha256),
    uploaded: Boolean(rec.uploaded),
    verified: Boolean(rec.verified),
    detail: asString(rec.detail),
  };
  if (typeof rec.workspaceId === 'string' && rec.workspaceId) {
    res.workspaceId = rec.workspaceId;
  }
  if (isRecord(rec.sandboxCaps)) {
    res.sandboxCaps = normalizeSandboxCapabilities(rec.sandboxCaps);
  }
  return res;
}

export function normalizeEnvironmentProbeResult(raw: unknown): EnvironmentProbeResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const res: EnvironmentProbeResult = {
    status: normalizeEnvironmentStatus(rec.status),
    reachable: Boolean(rec.reachable),
    guestWorkDirOk: Boolean(rec.guestWorkDirOk),
    availableAgents: asStringArray(rec.availableAgents),
  };
  if (typeof rec.guestOs === 'string' && rec.guestOs) res.guestOs = rec.guestOs;
  if (typeof rec.gitBranch === 'string' && rec.gitBranch) res.gitBranch = rec.gitBranch;
  const warnings = asStringArray(rec.warnings);
  if (warnings.length > 0) res.warnings = warnings;
  if (typeof rec.error === 'string' && rec.error) res.error = rec.error;
  if (typeof rec.helperInstalled === 'boolean') res.helperInstalled = rec.helperInstalled;
  if (typeof rec.helperVersion === 'string' && rec.helperVersion) {
    res.helperVersion = rec.helperVersion;
  }
  if (typeof rec.helperPath === 'string' && rec.helperPath) res.helperPath = rec.helperPath;
  if (isRecord(rec.sandboxCaps)) {
    res.sandboxCaps = normalizeSandboxCapabilities(rec.sandboxCaps);
  }
  return res;
}

export function normalizeEnvAttachResult(raw: unknown): EnvAttachResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  return {
    launched: Boolean(rec.launched),
    command: asString(rec.command),
    detail: asString(rec.detail),
  };
}

export function normalizeEnvPathMapResult(raw: unknown): EnvPathMapResult {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  return {
    inputPath: asString(rec.inputPath),
    mappedPath: asString(rec.mappedPath),
    direction: asString(rec.direction),
    matched: Boolean(rec.matched),
    envTarget: asString(rec.envTarget),
  };
}

export function normalizeEnvGitStatus(raw: unknown): EnvGitStatus {
  const src = unwrapEventData(raw);
  const rec = isRecord(src) ? src : {};
  const files: EnvGitStatusEntry[] = Array.isArray(rec.files)
    ? rec.files
        .filter((f): f is Record<string, unknown> => isRecord(f) && typeof f.path === 'string')
        .map((f) => ({ path: asString(f.path), status: asString(f.status) }))
    : [];
  return {
    branch: asString(rec.branch),
    guestDir: asString(rec.guestDir),
    files,
    diff: asString(rec.diff),
    truncated: Boolean(rec.truncated),
  };
}

export function normalizeDirListing(raw: unknown): DirListing {
  const unwrapped = unwrapEventData(raw);
  const rec = isRecord(unwrapped) ? unwrapped : {};
  const rawEntries = Array.isArray(rec.entries) ? rec.entries : [];
  const entries: DirEntry[] = rawEntries
    .filter((e): e is Record<string, unknown> => isRecord(e))
    .map((e) => {
      const k = asString(e.kind);
      const kind: FileEntryKind =
        k === 'dir' ||
        k === 'text' ||
        k === 'image' ||
        k === 'pdf' ||
        k === 'audio' ||
        k === 'video' ||
        k === 'binary'
          ? k
          : e.isDir
            ? 'dir'
            : 'text';
      return {
        name: asString(e.name),
        path: asString(e.path),
        isDir: Boolean(e.isDir),
        size: typeof e.size === 'number' && Number.isFinite(e.size) ? e.size : 0,
        modTime: asString(e.modTime) || undefined,
        ext: asString(e.ext) || undefined,
        kind,
      };
    });
  const listing: DirListing = {
    path: asString(rec.path),
    parent: asString(rec.parent) || undefined,
    entries,
    truncated: Boolean(rec.truncated) || undefined,
  };
  if (typeof rec.envTarget === 'string' && rec.envTarget) {
    listing.envTarget = rec.envTarget;
  }
  if (rec.envScope === 'host' || rec.envScope === 'guest') {
    listing.envScope = rec.envScope;
  }
  return listing;
}

export function normalizeFilePreview(raw: unknown): FilePreview {
  const unwrapped = unwrapEventData(raw);
  const rec = isRecord(unwrapped) ? unwrapped : {};
  const k = asString(rec.kind);
  const kind: FilePreview['kind'] =
    k === 'text' ||
    k === 'image' ||
    k === 'pdf' ||
    k === 'audio' ||
    k === 'video' ||
    k === 'binary'
      ? k
      : 'binary';
  const preview: FilePreview = {
    path: asString(rec.path),
    name: asString(rec.name),
    kind,
    mime: asString(rec.mime),
    lang: asString(rec.lang) || undefined,
    size: typeof rec.size === 'number' && Number.isFinite(rec.size) ? rec.size : 0,
    modTime: asString(rec.modTime) || undefined,
    text: typeof rec.text === 'string' ? rec.text : undefined,
    dataBase64: asString(rec.dataBase64) || undefined,
    truncated: Boolean(rec.truncated) || undefined,
    message: asString(rec.message) || undefined,
  };
  if (typeof rec.envTarget === 'string' && rec.envTarget) {
    preview.envTarget = rec.envTarget;
  }
  if (rec.envScope === 'host' || rec.envScope === 'guest') {
    preview.envScope = rec.envScope;
  }
  return preview;
}

function readApexRPCConfig(): Readonly<ApexRPCConfig> | null {
  if (typeof window === 'undefined') {
    return null;
  }
  const cfg = window.__APEX_RPC__;
  if (
    !cfg ||
    typeof cfg.rpcUrl !== 'string' ||
    !cfg.rpcUrl ||
    typeof cfg.wsUrl !== 'string' ||
    !cfg.wsUrl ||
    typeof cfg.token !== 'string' ||
    !cfg.token
  ) {
    return null;
  }
  return cfg;
}

export async function rpcCall(method: string, ...args: unknown[]): Promise<unknown> {
  const cfg = readApexRPCConfig();
  if (!cfg) {
    throw new Error('ApexCode RPC transport is not initialized (missing window.__APEX_RPC__)');
  }
  const resp = await fetch(cfg.rpcUrl, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'X-Apex-Token': cfg.token,
    },
    body: JSON.stringify({ method, args }),
  });

  let payload: { result?: unknown; error?: unknown } | null = null;
  try {
    payload = (await resp.json()) as { result?: unknown; error?: unknown };
  } catch {
    // Non-JSON response falls through to HTTP status error.
  }

  if (payload && typeof payload.error === 'string' && payload.error.length > 0) {
    throw new Error(payload.error);
  }
  if (!resp.ok) {
    throw new Error(`RPC request failed (HTTP ${resp.status})`);
  }
  return payload?.result;
}

type EventListener = (event: { data: unknown }) => void;

export function createLoopbackEventSubscriber(
  getConfig: () => Readonly<ApexRPCConfig> | null = readApexRPCConfig,
): (eventName: string, callback: EventListener) => () => void {
  const listeners = new Map<string, Set<EventListener>>();
  let ws: WebSocket | null = null;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let backoffMs = 250;
  let totalListeners = 0;

  function clearReconnectTimer(): void {
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
  }

  function scheduleReconnect(): void {
    if (totalListeners <= 0 || reconnectTimer !== null) {
      return;
    }
    const delay = backoffMs;
    backoffMs = Math.min(backoffMs * 2, 5000);
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      ensureSocket();
    }, delay);
  }

  function ensureSocket(): void {
    if (ws || totalListeners <= 0) {
      return;
    }
    if (typeof WebSocket === 'undefined') {
      return;
    }
    const cfg = getConfig();
    if (!cfg) {
      return;
    }
    const sep = cfg.wsUrl.includes('?') ? '&' : '?';
    const socketUrl = `${cfg.wsUrl}${sep}token=${encodeURIComponent(cfg.token)}`;
    const socket = new WebSocket(socketUrl);
    ws = socket;

    socket.addEventListener('open', () => {
      if (ws === socket) {
        backoffMs = 250;
      }
    });

    socket.addEventListener('message', (msgEvent) => {
      if (typeof msgEvent.data !== 'string') {
        return;
      }
      let parsed: unknown;
      try {
        parsed = JSON.parse(msgEvent.data);
      } catch {
        return;
      }
      if (!isRecord(parsed) || typeof parsed.event !== 'string') {
        return;
      }
      const set = listeners.get(parsed.event);
      if (!set || set.size === 0) {
        return;
      }
      const ev = { data: parsed.data };
      for (const cb of [...set]) {
        cb(ev);
      }
    });

    socket.addEventListener('close', () => {
      if (ws === socket) {
        ws = null;
      }
      scheduleReconnect();
    });

    socket.addEventListener('error', () => {
      // Close event handles cleanup and reconnect backoff.
    });
  }

  function teardownIfIdle(): void {
    if (totalListeners > 0) {
      return;
    }
    clearReconnectTimer();
    backoffMs = 250;
    if (ws) {
      const active = ws;
      ws = null;
      active.close();
    }
  }

  return (eventName: string, callback: EventListener): (() => void) => {
    let set = listeners.get(eventName);
    if (!set) {
      set = new Set();
      listeners.set(eventName, set);
    }
    if (!set.has(callback)) {
      set.add(callback);
      totalListeners += 1;
    }
    ensureSocket();

    let removed = false;
    return () => {
      if (removed) {
        return;
      }
      removed = true;
      const current = listeners.get(eventName);
      if (current && current.delete(callback)) {
        totalListeners = Math.max(0, totalListeners - 1);
        if (current.size === 0) {
          listeners.delete(eventName);
        }
      }
      teardownIfIdle();
    };
  };
}

export const rpcOnEvent = createLoopbackEventSubscriber();

const defaultAdapter: WailsAdapter = {
  callByName: (methodName, ...args) => rpcCall(methodName, ...args),
  onEvent: (eventName, callback) => rpcOnEvent(eventName, callback),
};

function toWailsAdapter(input?: BackendAdapterInput): WailsAdapter {
  if (!input) {
    return defaultAdapter;
  }
  if ('callByName' in input) {
    return input;
  }
  return {
    callByName: (methodName, ...args) => input.call(methodName, ...args),
    onEvent: (eventName, callback) => input.onEvent(eventName, callback),
  };
}

export function createWailsBackend(input?: BackendAdapterInput): BackendClient {
  const adapter = toWailsAdapter(input);
  return {
    async getWorkspaceInfo(): Promise<WorkspaceInfo> {
      const result = await adapter.callByName(METHODS.getWorkspaceInfo);
      return result as WorkspaceInfo;
    },

    async listWindows(): Promise<WindowInfo[]> {
      const result = await adapter.callByName(METHODS.listWindows);
      return normalizeWindowList(result);
    },

    async spawnSecondaryWindow(title: string): Promise<WindowInfo> {
      const result = await adapter.callByName(METHODS.spawnSecondaryWindow, title);
      return result as WindowInfo;
    },

    async openSettingsWindow(tab = ''): Promise<WindowInfo> {
      const result = await adapter.callByName(METHODS.openSettingsWindow, tab);
      return normalizeWindowInfo(result) ?? (result as WindowInfo);
    },

    async focusWindow(id: string): Promise<void> {
      await adapter.callByName(METHODS.focusWindow, id);
    },

    async closeWindow(id: string): Promise<void> {
      await adapter.callByName(METHODS.closeWindow, id);
    },
    async minimizeWindow(id: string): Promise<void> {
      await adapter.callByName(METHODS.minimizeWindow, id);
    },
    async toggleMaximizeWindow(id: string): Promise<void> {
      await adapter.callByName(METHODS.toggleMaximizeWindow, id);
    },
    async quitApp(): Promise<void> {
      await adapter.callByName(METHODS.quitApp);
    },

    async detachThread(threadId: string): Promise<WindowInfo> {
      const result = await adapter.callByName(METHODS.detachThread, threadId);
      const win = normalizeWindowInfo(result);
      if (!win) {
        throw new Error('Invalid window response from backend');
      }
      return win;
    },

    async redockThread(threadId: string): Promise<void> {
      await adapter.callByName(METHODS.redockThread, threadId);
    },

    async focusThreadWindow(threadId: string): Promise<void> {
      await adapter.callByName(METHODS.focusThreadWindow, threadId);
    },

    async getUIState(): Promise<UIState> {
      const result = await adapter.callByName(METHODS.getUIState);
      return normalizeUIState(result);
    },

    async saveLayout(layoutJson: string): Promise<void> {
      await adapter.callByName(METHODS.saveLayout, layoutJson);
    },

    async saveWindowLayout(windowId: string, layoutJson: string): Promise<void> {
      await adapter.callByName(METHODS.saveWindowLayout, windowId, layoutJson);
    },

    async saveUIPrefs(prefs: UIPrefs): Promise<void> {
      await adapter.callByName(METHODS.saveUIPrefs, normalizeUIPrefs(prefs));
    },

    async listMCPServers(): Promise<GlobalMCPServer[]> {
      const result = await adapter.callByName(METHODS.listMCPServers);
      return normalizeGlobalMCPServers(result);
    },

    async saveMCPServer(server: GlobalMCPServer): Promise<GlobalMCPServer[]> {
      const result = await adapter.callByName(METHODS.saveMCPServer, server);
      return normalizeGlobalMCPServers(result);
    },

    async toggleMCPServer(id: string, enabled: boolean): Promise<GlobalMCPServer[]> {
      const result = await adapter.callByName(METHODS.toggleMCPServer, id, enabled);
      return normalizeGlobalMCPServers(result);
    },

    async deleteMCPServer(id: string): Promise<GlobalMCPServer[]> {
      const result = await adapter.callByName(METHODS.deleteMCPServer, id);
      return normalizeGlobalMCPServers(result);
    },

    onWindowsChanged(handler: (windows: WindowInfo[]) => void): () => void {
      return adapter.onEvent(EVENTS.windowsChanged, (event) => {
        handler(normalizeWindowList(event.data));
      });
    },

    onWindowRedocked(handler: (event: RedockEvent) => void): () => void {
      return adapter.onEvent(EVENTS.windowRedocked, (event) => {
        const parsed = normalizeRedockEvent(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },

    onSettingsNavigate(handler: (event: SettingsNavigateEvent) => void): () => void {
      return adapter.onEvent(EVENTS.settingsNavigate, (event) => {
        const raw = unwrapEventData(event.data);
        if (!isRecord(raw)) return;
        const tab = asString(raw.tab).trim();
        if (tab) {
          handler({ tab });
        }
      });
    },

    onUIPrefsChanged(handler: (prefs: UIPrefs) => void): () => void {
      return adapter.onEvent(EVENTS.uiPrefsChanged, (event) => {
        handler(normalizeUIPrefs(event.data));
      });
    },

    onOpenFile(handler: (event: OpenFileEvent) => void): () => void {
      return adapter.onEvent(EVENTS.openFile, (event) => {
        const raw = unwrapEventData(event.data);
        if (!isRecord(raw)) return;
        const rootPath = asString(raw.rootPath);
        const filePath = asString(raw.filePath) || undefined;
        if (!rootPath && !filePath) return;
        const mode = asString(raw.mode) === 'split' ? 'split' : 'tab';
        const lineStart =
          typeof raw.lineStart === 'number' && Number.isInteger(raw.lineStart) && raw.lineStart > 0
            ? raw.lineStart
            : undefined;
        const lineEnd =
          typeof raw.lineEnd === 'number' && Number.isInteger(raw.lineEnd) && raw.lineEnd > 0
            ? raw.lineEnd
            : undefined;
        handler({
          rootPath,
          filePath,
          title: asString(raw.title) || undefined,
          mode,
          threadId: asString(raw.threadId) || undefined,
          lineStart,
          lineEnd,
        });
      });
    },

    onMCPServersChanged(handler: (servers: GlobalMCPServer[]) => void): () => void {
      return adapter.onEvent(EVENTS.mcpServersChanged, (event) => {
        handler(normalizeGlobalMCPServers(event.data));
      });
    },

    async listWorkspaces(): Promise<Workspace[]> {
      const result = await adapter.callByName(WORKSPACE_METHODS.listWorkspaces);
      return normalizeWorkspaceList(result);
    },

    async addWorkspace(req: AddWorkspaceRequest): Promise<Workspace> {
      const result = await adapter.callByName(WORKSPACE_METHODS.addWorkspace, req);
      const ws = normalizeWorkspace(result);
      if (!ws) {
        throw new Error('Invalid workspace response from backend');
      }
      return ws;
    },

    async pickFolder(title = 'Select Workspace Folder'): Promise<string> {
      const result = await adapter.callByName(WORKSPACE_METHODS.pickFolder, title);
      return asString(unwrapEventData(result));
    },

    async cloneWorkspace(req: CloneWorkspaceRequest): Promise<Workspace> {
      const result = await adapter.callByName(WORKSPACE_METHODS.cloneWorkspace, req);
      const ws = normalizeWorkspace(result);
      if (!ws) {
        throw new Error('Invalid workspace response from backend');
      }
      return ws;
    },

    async inspectProjectPath(path: string): Promise<ProjectInspection> {
      const result = await adapter.callByName(WORKSPACE_METHODS.inspectProjectPath, path);
      return normalizeProjectInspection(result);
    },

    async onboardProject(req: OnboardProjectRequest): Promise<OnboardProjectResult> {
      const result = await adapter.callByName(WORKSPACE_METHODS.onboardProject, req);
      return normalizeOnboardProjectResult(result);
    },

    async relocateWorkspace(req: RelocateWorkspaceRequest): Promise<RelocateWorkspaceResult> {
      const result = await adapter.callByName(WORKSPACE_METHODS.relocateWorkspace, req);
      return normalizeRelocateWorkspaceResult(result);
    },

    async listDirectory(dirPath = '', showHidden = false): Promise<DirListing> {
      const raw = await adapter.callByName(WORKSPACE_METHODS.listDirectory, dirPath, showHidden);
      return normalizeDirListing(raw);
    },

    async readFilePreview(filePath: string): Promise<FilePreview> {
      const raw = await adapter.callByName(WORKSPACE_METHODS.readFilePreview, filePath);
      return normalizeFilePreview(raw);
    },

    async listWorkspaceDirectory(
      workspaceId: string,
      dirPath = '',
      showHidden = false,
      scope: 'auto' | 'host' | 'guest' = 'auto',
    ): Promise<DirListing> {
      const raw = await adapter.callByName(
        WORKSPACE_METHODS.listWorkspaceDirectory,
        workspaceId,
        dirPath,
        showHidden,
        scope,
      );
      return normalizeDirListing(raw);
    },

    async readWorkspaceFilePreview(
      workspaceId: string,
      filePath: string,
      scope: 'auto' | 'host' | 'guest' = 'auto',
    ): Promise<FilePreview> {
      const raw = await adapter.callByName(
        WORKSPACE_METHODS.readWorkspaceFilePreview,
        workspaceId,
        filePath,
        scope,
      );
      return normalizeFilePreview(raw);
    },

    async removeWorkspace(id: string): Promise<void> {
      await adapter.callByName(WORKSPACE_METHODS.removeWorkspace, id);
    },

    async pinWorkspace(id: string, pinned: boolean): Promise<void> {
      await adapter.callByName(WORKSPACE_METHODS.pinWorkspace, id, pinned);
    },

    async renameWorkspace(id: string, name: string): Promise<void> {
      await adapter.callByName(WORKSPACE_METHODS.renameWorkspace, id, name);
    },

    async setActiveWorkspace(id: string): Promise<void> {
      await adapter.callByName(WORKSPACE_METHODS.setActiveWorkspace, id);
    },

    async getActiveWorkspace(): Promise<string> {
      const result = await adapter.callByName(WORKSPACE_METHODS.getActiveWorkspace);
      return asString(unwrapEventData(result));
    },

    onWorkspacesChanged(handler: (workspaces: Workspace[]) => void): () => void {
      return adapter.onEvent(EVENTS.workspacesChanged, (event) => {
        handler(normalizeWorkspaceList(event.data));
      });
    },

    async listAgents(): Promise<AgentInfo[]> {
      const result = await adapter.callByName(SESSION_METHODS.listAgents);
      return normalizeAgentList(result);
    },

    async checkHarnessHealth(): Promise<HarnessHealth[]> {
      const result = await adapter.callByName(SESSION_METHODS.checkHarnessHealth);
      return normalizeHarnessHealthList(result);
    },

    async listThreads(): Promise<ThreadRoster> {
      const result = await adapter.callByName(SESSION_METHODS.listThreads);
      return normalizeThreadRoster(result) ?? { version: 0, threads: [] };
    },

    async createThread(req: CreateThreadRequest): Promise<ThreadInfo> {
      const result = await adapter.callByName(SESSION_METHODS.createThread, req);
      const info = normalizeThreadInfo(result);
      if (!info) {
        throw new Error('Invalid thread response from backend');
      }
      return info;
    },

    async resumeThread(threadId: string): Promise<ThreadInfo> {
      const result = await adapter.callByName(SESSION_METHODS.resumeThread, threadId);
      const info = normalizeThreadInfo(result);
      if (!info) {
        throw new Error('Invalid thread response from backend');
      }
      return info;
    },

    async restartThread(threadId: string): Promise<ThreadInfo> {
      const result = await adapter.callByName(SESSION_METHODS.restartThread, threadId);
      const info = normalizeThreadInfo(result);
      if (!info) {
        throw new Error('Invalid thread response from backend');
      }
      return info;
    },

    async stopThread(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.stopThread, threadId);
    },

    async archiveThread(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.archiveThread, threadId);
    },

    async unarchiveThread(threadId: string): Promise<ThreadInfo> {
      const result = await adapter.callByName(SESSION_METHODS.unarchiveThread, threadId);
      const info = normalizeThreadInfo(result);
      if (!info) {
        throw new Error('Invalid thread response from backend');
      }
      return info;
    },

    async closeThread(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.closeThread, threadId);
    },

    async renameThread(threadId: string, title: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.renameThread, threadId, title);
    },

    async sendPrompt(threadId: string, text: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.sendPrompt, threadId, text);
    },

    async sendPromptWithFiles(threadId: string, text: string, files: string[]): Promise<void> {
      await adapter.callByName(SESSION_METHODS.sendPromptWithFiles, threadId, text, files);
    },

    async submitPrompt(
      threadId: string,
      text: string,
      files: string[],
      mode: PromptDeliveryMode,
    ): Promise<SubmitPromptResult> {
      const raw = await adapter.callByName(SESSION_METHODS.submitPrompt, threadId, text, files, mode);
      const src = isRecord(raw) ? raw : {};
      const delivery =
        src.delivery === 'queued' ||
        src.delivery === 'steering' ||
        src.delivery === 'interrupting'
          ? src.delivery
          : 'sent';
      const out: SubmitPromptResult = {
        delivery,
        depth: typeof src.depth === 'number' && Number.isFinite(src.depth) ? Math.floor(src.depth) : 0,
      };
      if (typeof src.queueId === 'string' && src.queueId.length > 0) {
        out.queueId = src.queueId;
      }
      return out;
    },

    async updateQueuedPrompt(
      threadId: string,
      queueId: string,
      mode: PromptDeliveryMode,
    ): Promise<void> {
      await adapter.callByName(SESSION_METHODS.updateQueuedPrompt, threadId, queueId, mode);
    },

    async runShellCommand(threadId: string, command: string): Promise<ShellCommandResult> {
      const raw = (await adapter.callByName(
        SESSION_METHODS.runShellCommand,
        threadId,
        command,
      )) as Partial<ShellCommandResult> | null | undefined;
      return {
        toolCallId: typeof raw?.toolCallId === 'string' ? raw.toolCallId : '',
        cwd: typeof raw?.cwd === 'string' ? raw.cwd : '',
      };
    },

    async cancelShellCommand(threadId: string, toolCallId = ''): Promise<void> {
      await adapter.callByName(SESSION_METHODS.cancelShellCommand, threadId, toolCallId);
    },

    async removeQueuedPrompt(threadId: string, queueId: string): Promise<QueuedPromptItem> {
      const raw = await adapter.callByName(SESSION_METHODS.removeQueuedPrompt, threadId, queueId);
      const list = normalizeQueuedPrompts([raw]);
      return list[0] ?? { id: queueId, text: '', mode: 'soft' };
    },

    async clearPromptQueue(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.clearPromptQueue, threadId);
    },

    async resumePromptQueue(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.resumePromptQueue, threadId);
    },

    async listThreadFiles(threadId: string, query: string): Promise<FileMatch[]> {
      const result = await adapter.callByName(SESSION_METHODS.listThreadFiles, threadId, query);
      return Array.isArray(result) ? (result as FileMatch[]) : [];
    },

    async cancelTurn(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.cancelTurn, threadId);
    },

    async respondPermission(threadId: string, req: PermissionResponse): Promise<void> {
      await adapter.callByName(SESSION_METHODS.respondPermission, threadId, req);
    },

    async setMode(threadId: string, modeId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.setMode, threadId, modeId);
    },

    async setModel(threadId: string, modelId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.setModel, threadId, modelId);
    },

    async setConfigOption(threadId: string, configId: string, value: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.setConfigOption, threadId, configId, value);
    },

    async setUltracode(threadId: string, enabled: boolean): Promise<void> {
      await adapter.callByName(SESSION_METHODS.setUltracode, threadId, enabled);
    },

    async clearEvents(threadId: string): Promise<void> {
      await adapter.callByName(SESSION_METHODS.clearEvents, threadId);
    },

    async getThreadSnapshot(threadId: string): Promise<SessionSnapshot> {
      const result = await adapter.callByName(SESSION_METHODS.getThreadSnapshot, threadId);
      return normalizeSessionSnapshot(result);
    },

    async loadThreadHistory(
      threadId: string,
      beforeSeq = 0,
      limit = 500,
    ): Promise<ThreadHistoryPage> {
      const raw = (await adapter.callByName(
        SESSION_METHODS.loadThreadHistory,
        threadId,
        beforeSeq,
        limit,
      )) as Partial<ThreadHistoryPage> | null | undefined;
      const rawEvents = Array.isArray(raw?.events) ? raw.events : [];
      return {
        threadId: typeof raw?.threadId === 'string' ? raw.threadId : threadId,
        events: rawEvents
          .map((e) => normalizeSessionEvent(e))
          .filter((e): e is SessionEvent => e !== null),
        hasMore: Boolean(raw?.hasMore),
        oldestSeq:
          typeof raw?.oldestSeq === 'number' && Number.isFinite(raw.oldestSeq)
            ? Math.floor(raw.oldestSeq)
            : 0,
        totalCount:
          typeof raw?.totalCount === 'number' && Number.isFinite(raw.totalCount)
            ? Math.floor(raw.totalCount)
            : rawEvents.length,
      };
    },

    async getAgySwarm(threadId: string): Promise<AgySwarmSnapshot> {
      const result = await adapter.callByName(SESSION_METHODS.getAgySwarm, threadId);
      return normalizeAgySwarmSnapshot(result);
    },

    async listAgySwarms(): Promise<AgySwarmSnapshot[]> {
      const result = await adapter.callByName(SESSION_METHODS.listAgySwarms);
      return normalizeAgySwarmSnapshotList(result);
    },

    async getAgySwarmMemberLog(
      threadId: string,
      memberName: string,
    ): Promise<AgySwarmLogEntry[]> {
      const result = await adapter.callByName(
        SESSION_METHODS.getAgySwarmMemberLog,
        threadId,
        memberName,
      );
      return normalizeAgySwarmLogEntryList(result);
    },

    async getAgyConversationLog(
      threadId: string,
      conversationId: string,
    ): Promise<AgySwarmLogEntry[]> {
      const result = await adapter.callByName(
        SESSION_METHODS.getAgyConversationLog,
        threadId,
        conversationId,
      );
      return normalizeAgySwarmLogEntryList(result);
    },

    onAgySwarmChanged(handler: (snap: AgySwarmSnapshot) => void): () => void {
      return adapter.onEvent(EVENT_AGY_SWARM_CHANGED, (event) => {
        const snap = normalizeAgySwarmSnapshot(event.data);
        if (snap.threadId) {
          handler(snap);
        }
      });
    },

    onSessionEvent(handler: (event: SessionEvent) => void): () => void {
      return adapter.onEvent(EVENTS.sessionEvent, (event) => {
        const parsed = normalizeSessionEvent(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },

    onThreadsChanged(handler: (roster: ThreadRoster) => void): () => void {
      return adapter.onEvent(EVENTS.threadsChanged, (event) => {
        const parsed = normalizeThreadRoster(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },

    // --- ApexService (CP4) ---

    async getRepoOverview(repoPath: string): Promise<ApexRepoOverview> {
      const result = await adapter.callByName(APEX_METHODS.getRepoOverview, repoPath);
      return normalizeRepoOverview(result);
    },

    async getProjectConfig(repoPath: string): Promise<ProjectConfigSnapshot> {
      const result = await adapter.callByName(APEX_METHODS.getProjectConfig, repoPath);
      return normalizeProjectConfigSnapshot(result);
    },

    async saveProjectConfig(req: SaveProjectConfigRequest): Promise<ProjectConfigSnapshot> {
      const result = await adapter.callByName(APEX_METHODS.saveProjectConfig, req);
      return normalizeProjectConfigSnapshot(result);
    },

    async offloadApexState(req: OffloadApexStateRequest): Promise<OffloadApexStateResult> {
      const result = await adapter.callByName(APEX_METHODS.offloadApexState, req);
      return normalizeOffloadApexStateResult(result);
    },

    async listLedgerItems(repoPath: string, agent: string): Promise<LedgerItemList> {
      const result = await adapter.callByName(APEX_METHODS.listLedgerItems, repoPath, agent);
      return normalizeLedgerItemList(result);
    },

    async getLedgerItem(repoPath: string, agent: string, id: number): Promise<LedgerItemDetail> {
      const result = await adapter.callByName(APEX_METHODS.getLedgerItem, repoPath, agent, id);
      const item = normalizeLedgerItemDetail(result);
      if (!item) {
        throw new Error('Invalid ledger item response from backend');
      }
      return item;
    },

    async addLedgerItem(
      repoPath: string,
      agent: string,
      kind: string,
      title: string,
    ): Promise<LedgerItemDetail> {
      const result = await adapter.callByName(
        APEX_METHODS.addLedgerItem,
        repoPath,
        agent,
        kind,
        title,
      );
      const item = normalizeLedgerItemDetail(result);
      if (!item) {
        throw new Error('Invalid ledger item response from backend');
      }
      return item;
    },

    async startLedgerItem(
      repoPath: string,
      agent: string,
      id: number,
    ): Promise<LedgerItemDetail> {
      const result = await adapter.callByName(APEX_METHODS.startLedgerItem, repoPath, agent, id);
      const item = normalizeLedgerItemDetail(result);
      if (!item) {
        throw new Error('Invalid ledger item response from backend');
      }
      return item;
    },

    async closeLedgerItem(
      repoPath: string,
      agent: string,
      id: number,
      reason: string,
    ): Promise<LedgerItemDetail> {
      const result = await adapter.callByName(
        APEX_METHODS.closeLedgerItem,
        repoPath,
        agent,
        id,
        reason,
      );
      const item = normalizeLedgerItemDetail(result);
      if (!item) {
        throw new Error('Invalid ledger item response from backend');
      }
      return item;
    },

    async reopenLedgerItem(
      repoPath: string,
      agent: string,
      id: number,
    ): Promise<LedgerItemDetail> {
      const result = await adapter.callByName(APEX_METHODS.reopenLedgerItem, repoPath, agent, id);
      const item = normalizeLedgerItemDetail(result);
      if (!item) {
        throw new Error('Invalid ledger item response from backend');
      }
      return item;
    },

    async retitleLedgerItem(
      repoPath: string,
      agent: string,
      id: number,
      title: string,
    ): Promise<LedgerItemDetail> {
      const result = await adapter.callByName(
        APEX_METHODS.retitleLedgerItem,
        repoPath,
        agent,
        id,
        title,
      );
      const item = normalizeLedgerItemDetail(result);
      if (!item) {
        throw new Error('Invalid ledger item response from backend');
      }
      return item;
    },

    async listWorkers(repoPath: string, states: string[] = []): Promise<WorkerListResult> {
      const result = await adapter.callByName(APEX_METHODS.listWorkers, repoPath, states);
      return normalizeWorkerListResult(result);
    },

    async getWorker(repoPath: string, id: string): Promise<WorkerInfo> {
      const result = await adapter.callByName(APEX_METHODS.getWorker, repoPath, id);
      const worker = normalizeWorkerInfo(result);
      if (!worker) {
        throw new Error('Invalid worker response from backend');
      }
      return worker;
    },

    async spawnWorker(req: SpawnWorkerRequest): Promise<WorkerInfo> {
      const result = await adapter.callByName(APEX_METHODS.spawnWorker, req);
      const worker = normalizeWorkerInfo(result);
      if (!worker) {
        throw new Error('Invalid worker response from backend');
      }
      return worker;
    },

    async getWorkerDiff(repoPath: string, id: string): Promise<WorkerDiff> {
      const result = await adapter.callByName(APEX_METHODS.getWorkerDiff, repoPath, id);
      return normalizeWorkerDiff(result);
    },

    async mergeWorker(req: MergeWorkerRequest): Promise<MergeWorkerResult> {
      const result = await adapter.callByName(APEX_METHODS.mergeWorker, req);
      return normalizeMergeWorkerResult(result);
    },

    async removeWorker(req: RemoveWorkerRequest): Promise<WorkerInfo> {
      const result = await adapter.callByName(APEX_METHODS.removeWorker, req);
      const worker = normalizeWorkerInfo(result);
      if (!worker) {
        throw new Error('Invalid worker response from backend');
      }
      return worker;
    },

    async pruneWorkers(repoPath: string): Promise<PruneWorkersResult> {
      const result = await adapter.callByName(APEX_METHODS.pruneWorkers, repoPath);
      return normalizePruneWorkersResult(result);
    },

    async listSkills(
      repoPath: string,
      query = '',
      limit = 50,
    ): Promise<SkillListResult> {
      const result = await adapter.callByName(APEX_METHODS.listSkills, repoPath, query, limit);
      return normalizeSkillListResult(result);
    },

    async getSkill(repoPath: string, ref: string): Promise<SkillDetail> {
      const result = await adapter.callByName(APEX_METHODS.getSkill, repoPath, ref);
      const detail = normalizeSkillDetail(result);
      if (!detail) {
        throw new Error('Invalid skill response from backend');
      }
      return detail;
    },

    async watchRepo(repoPath: string): Promise<void> {
      await adapter.callByName(APEX_METHODS.watchRepo, repoPath);
    },

    async unwatchRepo(repoPath: string): Promise<void> {
      await adapter.callByName(APEX_METHODS.unwatchRepo, repoPath);
    },

    onApexChanged(handler: (event: ApexChangedEvent) => void): () => void {
      return adapter.onEvent(EVENTS.apexChanged, (event) => {
        const parsed = normalizeApexChangedEvent(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },

    async listHarnesses(): Promise<ManagedHarnessStatus[]> {
      const result = unwrapEventData(await adapter.callByName(HARNESS_METHODS.listHarnesses));
      return Array.isArray(result) ? (result as ManagedHarnessStatus[]) : [];
    },

    async installHarness(id: string, sourcePath = ''): Promise<ManagedHarnessStatus> {
      const result = await adapter.callByName(HARNESS_METHODS.installHarness, id, sourcePath);
      return unwrapEventData(result) as ManagedHarnessStatus;
    },

    async uninstallHarness(id: string): Promise<void> {
      await adapter.callByName(HARNESS_METHODS.uninstallHarness, id);
    },

    async addAccount(harnessId: string, label: string): Promise<HarnessAccount> {
      const result = await adapter.callByName(HARNESS_METHODS.addAccount, harnessId, label);
      return unwrapEventData(result) as HarnessAccount;
    },

    async setActiveAccount(harnessId: string, accountId: string): Promise<void> {
      await adapter.callByName(HARNESS_METHODS.setActiveAccount, harnessId, accountId);
    },

    async removeAccount(harnessId: string, accountId: string): Promise<void> {
      await adapter.callByName(HARNESS_METHODS.removeAccount, harnessId, accountId);
    },

    async setAccountAPIKey(harnessId: string, accountId: string, value: string): Promise<void> {
      await adapter.callByName(HARNESS_METHODS.setAccountAPIKey, harnessId, accountId, value);
    },

    async launchAccountSignIn(harnessId: string, accountId: string): Promise<SignInResult> {
      const result = await adapter.callByName(
        HARNESS_METHODS.launchAccountSignIn,
        harnessId,
        accountId,
      );
      return unwrapEventData(result) as SignInResult;
    },

    onHarnessesChanged(handler: (list: ManagedHarnessStatus[]) => void): () => void {
      return adapter.onEvent(EVENTS.harnessesChanged, (event) => {
        const data = unwrapEventData(event.data);
        handler(Array.isArray(data) ? (data as ManagedHarnessStatus[]) : []);
      });
    },

    async listModels(): Promise<ModelRepositorySnapshot> {
      const result = await adapter.callByName(HARNESS_METHODS.listModels);
      return unwrapEventData(result) as ModelRepositorySnapshot;
    },

    async discoverModels(harnessId = '', accountId = ''): Promise<ModelRepositorySnapshot> {
      const result = await adapter.callByName(
        HARNESS_METHODS.discoverModels,
        harnessId,
        accountId,
      );
      return unwrapEventData(result) as ModelRepositorySnapshot;
    },

    async setModelEnabled(
      harnessId: string,
      accountId: string,
      modelId: string,
      enabled: boolean,
    ): Promise<ModelRepositorySnapshot> {
      const result = await adapter.callByName(
        HARNESS_METHODS.setModelEnabled,
        harnessId,
        accountId,
        modelId,
        enabled,
      );
      return unwrapEventData(result) as ModelRepositorySnapshot;
    },

    async addCustomModel(
      harnessId: string,
      accountId: string,
      modelId: string,
      name = '',
    ): Promise<ModelRepositorySnapshot> {
      const result = await adapter.callByName(
        HARNESS_METHODS.addCustomModel,
        harnessId,
        accountId,
        modelId,
        name,
      );
      return unwrapEventData(result) as ModelRepositorySnapshot;
    },

    async removeCustomModel(
      harnessId: string,
      accountId: string,
      modelId: string,
    ): Promise<ModelRepositorySnapshot> {
      const result = await adapter.callByName(
        HARNESS_METHODS.removeCustomModel,
        harnessId,
        accountId,
        modelId,
      );
      return unwrapEventData(result) as ModelRepositorySnapshot;
    },

    onModelsChanged(handler: (repo: ModelRepositorySnapshot) => void): () => void {
      return adapter.onEvent(EVENTS.modelsChanged, (event) => {
        const data = unwrapEventData(event.data);
        if (data && typeof data === 'object') {
          handler(data as ModelRepositorySnapshot);
        }
      });
    },

    // --- VaultService ---

    async listCredentials(kind = ''): Promise<VaultCredentialSummary[]> {
      const result = await adapter.callByName(VAULT_METHODS.listCredentials, kind);
      return normalizeVaultCredentialSummaryList(result);
    },

    async revealCredential(id: string): Promise<VaultCredentialDetail> {
      const result = await adapter.callByName(VAULT_METHODS.revealCredential, id);
      const detail = normalizeVaultCredentialDetail(result);
      if (!detail) {
        throw new Error('Invalid credential response from backend');
      }
      return detail;
    },

    async saveCredential(input: VaultCredentialInput): Promise<VaultCredentialSummary> {
      const result = await adapter.callByName(VAULT_METHODS.saveCredential, input);
      const summary = normalizeVaultCredentialSummary(result);
      if (!summary) {
        throw new Error('Invalid credential response from backend');
      }
      return summary;
    },

    async deleteCredential(id: string): Promise<void> {
      await adapter.callByName(VAULT_METHODS.deleteCredential, id);
    },

    async parseOTPAuthURI(uri: string): Promise<VaultOTPAuthParams> {
      const result = await adapter.callByName(VAULT_METHODS.parseOTPAuthURI, uri);
      return normalizeVaultOTPAuthParams(result);
    },

    async getLiveAuthCode(id: string): Promise<VaultAuthCodeResult> {
      const result = await adapter.callByName(VAULT_METHODS.getLiveAuthCode, id);
      return normalizeVaultAuthCodeResult(result);
    },

    async listAudit(limit = 100): Promise<VaultAuditEntry[]> {
      const result = await adapter.callByName(VAULT_METHODS.listAudit, limit);
      return normalizeVaultAuditList(result);
    },

    async getVaultStatus(): Promise<VaultStatus> {
      const result = await adapter.callByName(VAULT_METHODS.getVaultStatus);
      return normalizeVaultStatus(result);
    },

    async getVaultMCPStatus(): Promise<VaultMCPStatus> {
      const result = await adapter.callByName(VAULT_METHODS.getVaultMCPStatus);
      return normalizeVaultMCPStatus(result);
    },

    async updateVaultMCPConfig(cfg: VaultMCPConfig): Promise<VaultMCPStatus> {
      const result = await adapter.callByName(VAULT_METHODS.updateVaultMCPConfig, cfg);
      return normalizeVaultMCPStatus(result);
    },

    async rotateExternalToken(): Promise<VaultMCPStatus> {
      const result = await adapter.callByName(VAULT_METHODS.rotateExternalToken);
      return normalizeVaultMCPStatus(result);
    },

    async previewBrowserImport(csvText: string): Promise<BrowserImportPreview> {
      const result = await adapter.callByName(VAULT_METHODS.previewBrowserImport, csvText);
      return normalizeBrowserImportPreview(result);
    },

    async importBrowserPasswords(req: BrowserImportRequest): Promise<BrowserImportResult> {
      const result = await adapter.callByName(VAULT_METHODS.importBrowserPasswords, req);
      return normalizeBrowserImportResult(result);
    },

    async detectBrowsers(): Promise<DetectedBrowser[]> {
      const result = await adapter.callByName(VAULT_METHODS.detectBrowsers);
      return normalizeDetectedBrowserList(result);
    },

    async scanBrowserExports(): Promise<DiscoveredBrowserCSV[]> {
      const result = await adapter.callByName(VAULT_METHODS.scanBrowserExports);
      return normalizeDiscoveredBrowserCSVList(result);
    },

    async launchBrowserExport(browserId: string): Promise<LaunchBrowserExportResult> {
      const result = await adapter.callByName(VAULT_METHODS.launchBrowserExport, browserId);
      return normalizeLaunchBrowserExportResult(result);
    },

    async previewBrowserImportFile(filePath: string): Promise<BrowserImportPreview> {
      const result = await adapter.callByName(VAULT_METHODS.previewBrowserImportFile, filePath);
      return normalizeBrowserImportPreview(result);
    },

    async importBrowserPasswordFile(req: BrowserFileImportRequest): Promise<BrowserImportResult> {
      const result = await adapter.callByName(VAULT_METHODS.importBrowserPasswordFile, req);
      return normalizeBrowserImportResult(result);
    },

    async scanDotEnvFiles(extraDirs: string[] = []): Promise<DiscoveredDotEnvFile[]> {
      const result = await adapter.callByName(VAULT_METHODS.scanDotEnvFiles, extraDirs);
      return normalizeDiscoveredDotEnvFileList(result);
    },

    async previewDotEnv(envText: string, filenameHint = ''): Promise<DotEnvImportPreview> {
      const result = await adapter.callByName(VAULT_METHODS.previewDotEnv, envText, filenameHint);
      return normalizeDotEnvImportPreview(result);
    },

    async previewDotEnvFile(filePath: string): Promise<DotEnvImportPreview> {
      const result = await adapter.callByName(VAULT_METHODS.previewDotEnvFile, filePath);
      return normalizeDotEnvImportPreview(result);
    },

    async importDotEnv(req: DotEnvImportRequest): Promise<DotEnvImportResult> {
      const result = await adapter.callByName(VAULT_METHODS.importDotEnv, req);
      return normalizeDotEnvImportResult(result);
    },

    async listPendingVaultRequests(): Promise<VaultEntryRequest[]> {
      const result = await adapter.callByName(VAULT_METHODS.listPendingRequests);
      return normalizeVaultEntryRequestList(result);
    },

    async resolvePendingVaultRequest(
      input: ResolveVaultRequestInput,
    ): Promise<ResolveVaultRequestResult> {
      const result = await adapter.callByName(VAULT_METHODS.resolvePendingRequest, input);
      return normalizeResolveVaultRequestResult(result);
    },

    onVaultChanged(handler: (status: VaultStatus) => void): () => void {
      return adapter.onEvent(EVENT_VAULT_CHANGED, (event) => {
        handler(normalizeVaultStatus(event.data));
      });
    },

    onVaultConfigChanged(handler: (status: VaultMCPStatus) => void): () => void {
      return adapter.onEvent(EVENT_VAULT_CONFIG_CHANGED, (event) => {
        handler(normalizeVaultMCPStatus(event.data));
      });
    },

    onVaultRequestsChanged(handler: (requests: VaultEntryRequest[]) => void): () => void {
      return adapter.onEvent(EVENT_VAULT_REQUESTS_CHANGED, (event) => {
        handler(normalizeVaultEntryRequestList(event.data));
      });
    },

    // --- VoiceService ---

    async getVoiceStatus(): Promise<VoiceStatus> {
      const result = await adapter.callByName(VOICE_METHODS.status);
      return normalizeVoiceStatus(result);
    },

    async updateVoiceConfig(cfg: VoiceConfig): Promise<VoiceStatus> {
      const result = await adapter.callByName(VOICE_METHODS.updateConfig, cfg);
      return normalizeVoiceStatus(result);
    },

    async installVoiceEngine(): Promise<VoiceStatus> {
      const result = await adapter.callByName(VOICE_METHODS.installEngine);
      return normalizeVoiceStatus(result);
    },

    async downloadVoiceModel(modelId: string): Promise<VoiceStatus> {
      const result = await adapter.callByName(VOICE_METHODS.downloadModel, modelId);
      return normalizeVoiceStatus(result);
    },

    async warmUpVoice(): Promise<VoiceStatus> {
      const result = await adapter.callByName(VOICE_METHODS.warmUp);
      return normalizeVoiceStatus(result);
    },

    async transcribeAudio(req: TranscribeAudioRequest): Promise<TranscriptResult> {
      const result = await adapter.callByName(VOICE_METHODS.transcribeAudio, req);
      return normalizeTranscriptResult(result);
    },

    onVoiceStatus(handler: (status: VoiceStatus) => void): () => void {
      return adapter.onEvent(EVENT_VOICE_STATUS, (event) => {
        handler(normalizeVoiceStatus(event.data));
      });
    },

    // --- BrowserService ---

    async getBrowserStatus(): Promise<BrowserStatus> {
      const result = await adapter.callByName(BROWSER_METHODS.getBrowserStatus);
      return normalizeBrowserStatus(result);
    },

    async getBrowserMCPStatus(): Promise<BrowserMCPStatus> {
      const result = await adapter.callByName(BROWSER_METHODS.getBrowserMCPStatus);
      return normalizeBrowserMCPStatus(result);
    },

    async updateBrowserMCPConfig(cfg: BrowserMCPConfig): Promise<BrowserMCPStatus> {
      const result = await adapter.callByName(BROWSER_METHODS.updateBrowserMCPConfig, cfg);
      return normalizeBrowserMCPStatus(result);
    },

    async rotateBrowserExternalToken(): Promise<BrowserMCPStatus> {
      const result = await adapter.callByName(BROWSER_METHODS.rotateBrowserExternalToken);
      return normalizeBrowserMCPStatus(result);
    },

    async listTabs(): Promise<BrowserTabInfo[]> {
      const result = await adapter.callByName(BROWSER_METHODS.listTabs);
      return normalizeBrowserTabList(result);
    },

    async openTab(url = '', profile = 'ephemeral'): Promise<BrowserTabInfo> {
      const result = await adapter.callByName(BROWSER_METHODS.openTab, url, profile);
      const tab = normalizeBrowserTabInfo(result);
      if (!tab) {
        throw new Error('Invalid browser tab response from backend');
      }
      return tab;
    },

    async closeTab(tabId: string): Promise<void> {
      await adapter.callByName(BROWSER_METHODS.closeTab, tabId);
    },

    async navigate(
      tabId: string,
      action: string,
      url = '',
    ): Promise<BrowserNavigateResult> {
      const result = await adapter.callByName(BROWSER_METHODS.navigate, tabId, action, url);
      return normalizeBrowserNavigateResult(result);
    },

    async getSnapshot(tabId: string, mode = 'interactive'): Promise<BrowserSnapshotResult> {
      const result = await adapter.callByName(BROWSER_METHODS.getSnapshot, tabId, mode);
      return normalizeBrowserSnapshotResult(result);
    },

    async getConsole(tabId: string, limit = 100): Promise<BrowserConsoleEntry[]> {
      const result = await adapter.callByName(BROWSER_METHODS.getConsole, tabId, limit);
      return normalizeBrowserConsoleList(result);
    },

    async getNetwork(tabId: string, limit = 100): Promise<BrowserNetworkEntry[]> {
      const result = await adapter.callByName(BROWSER_METHODS.getNetwork, tabId, limit);
      return normalizeBrowserNetworkList(result);
    },

    async setInputMode(tabId: string, mode: BrowserInputMode): Promise<BrowserTabInfo> {
      const result = await adapter.callByName(BROWSER_METHODS.setInputMode, tabId, mode);
      const tab = normalizeBrowserTabInfo(result);
      if (!tab) {
        throw new Error('Invalid browser tab response from backend');
      }
      return tab;
    },

    async resumeAgent(tabId: string): Promise<BrowserTabInfo> {
      const result = await adapter.callByName(BROWSER_METHODS.resumeAgent, tabId);
      const tab = normalizeBrowserTabInfo(result);
      if (!tab) {
        throw new Error('Invalid browser tab response from backend');
      }
      return tab;
    },

    async fillVaultLoginUI(
      tabId: string,
      credential = '',
    ): Promise<BrowserFillLoginResult> {
      const result = await adapter.callByName(
        BROWSER_METHODS.fillVaultLoginUI,
        tabId,
        credential,
      );
      return normalizeBrowserFillLoginResult(result);
    },

    async fillVaultAuthCodeUI(
      tabId: string,
      credential = '',
    ): Promise<BrowserFillAuthCodeResult> {
      const result = await adapter.callByName(
        BROWSER_METHODS.fillVaultAuthCodeUI,
        tabId,
        credential,
      );
      return normalizeBrowserFillAuthCodeResult(result);
    },

    async captureScreenshot(tabId: string): Promise<BrowserScreenshotResult> {
      const result = await adapter.callByName(BROWSER_METHODS.captureScreenshot, tabId);
      return normalizeBrowserScreenshotResult(result);
    },

    async setNativeWindowVisible(tabId: string, visible: boolean): Promise<void> {
      await adapter.callByName(BROWSER_METHODS.setNativeWindowVisible, tabId, visible);
    },

    async syncEmbeddedBounds(
      tabId: string,
      windowId: string,
      x: number,
      y: number,
      width: number,
      height: number,
      visible: boolean,
    ): Promise<void> {
      await adapter.callByName(
        BROWSER_METHODS.syncEmbeddedBounds,
        tabId,
        windowId,
        Math.round(x),
        Math.round(y),
        Math.round(width),
        Math.round(height),
        visible,
      );
    },

    async toggleDevTools(tabId: string): Promise<void> {
      await adapter.callByName(BROWSER_METHODS.toggleDevTools, tabId);
    },

    onBrowserChanged(handler: (tabs: BrowserTabInfo[]) => void): () => void {
      return adapter.onEvent(EVENT_BROWSER_CHANGED, (event) => {
        handler(normalizeBrowserTabList(event.data));
      });
    },

    onBrowserOpen(handler: (event: BrowserOpenEvent) => void): () => void {
      return adapter.onEvent(EVENT_BROWSER_OPEN, (event) => {
        const parsed = normalizeBrowserOpenEvent(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },

    onBrowserHumanRequired(handler: (event: BrowserHumanEvent) => void): () => void {
      return adapter.onEvent(EVENT_BROWSER_HUMAN_REQUIRED, (event) => {
        const parsed = normalizeBrowserHumanEvent(event.data);
        if (parsed) {
          handler(parsed);
        }
      });
    },

    onBrowserConfigChanged(handler: (status: BrowserMCPStatus) => void): () => void {
      return adapter.onEvent(EVENT_BROWSER_CONFIG_CHANGED, (event) => {
        handler(normalizeBrowserMCPStatus(event.data));
      });
    },

    // --- EnvService ---

    async discoverEnvironments(): Promise<EnvironmentDiscovery> {
      const result = await adapter.callByName(ENV_METHODS.discoverEnvironments);
      return normalizeEnvironmentDiscovery(result);
    },

    async getEnvironmentStatus(workspaceId: string): Promise<EnvironmentStatus> {
      const result = await adapter.callByName(ENV_METHODS.getEnvironmentStatus, workspaceId);
      return normalizeEnvironmentStatus(result);
    },

    async listEnvironmentStatuses(): Promise<EnvironmentStatus[]> {
      const result = await adapter.callByName(ENV_METHODS.listEnvironmentStatuses);
      return normalizeEnvironmentStatusList(result);
    },

    async startEnvironment(workspaceId: string): Promise<EnvironmentStatus> {
      const result = await adapter.callByName(ENV_METHODS.startEnvironment, workspaceId);
      return normalizeEnvironmentStatus(result);
    },

    async stopEnvironment(workspaceId: string, force = false): Promise<EnvironmentStatus> {
      const result = await adapter.callByName(ENV_METHODS.stopEnvironment, workspaceId, force);
      return normalizeEnvironmentStatus(result);
    },

    async probeEnvironment(workspaceId: string): Promise<EnvironmentProbeResult> {
      const result = await adapter.callByName(ENV_METHODS.probeEnvironment, workspaceId);
      return normalizeEnvironmentProbeResult(result);
    },

    async attachEnvironmentShell(workspaceId: string): Promise<EnvAttachResult> {
      const result = await adapter.callByName(ENV_METHODS.attachEnvironmentShell, workspaceId);
      return normalizeEnvAttachResult(result);
    },

    async mapEnvironmentPath(
      workspaceId: string,
      rawPath: string,
      direction: 'to-guest' | 'to-host',
    ): Promise<EnvPathMapResult> {
      const result = await adapter.callByName(
        ENV_METHODS.mapEnvironmentPath,
        workspaceId,
        rawPath,
        direction,
      );
      return normalizeEnvPathMapResult(result);
    },

    async getEnvironmentGitStatus(workspaceId: string): Promise<EnvGitStatus> {
      const result = await adapter.callByName(ENV_METHODS.getEnvironmentGitStatus, workspaceId);
      return normalizeEnvGitStatus(result);
    },

    async getHelperBundleStatus(): Promise<HelperBundleInfo> {
      const result = await adapter.callByName(ENV_METHODS.getHelperBundleStatus);
      return normalizeHelperBundleInfo(result);
    },

    async bootstrapEnvironmentHelper(workspaceId: string): Promise<HelperBootstrapResult> {
      const result = await adapter.callByName(ENV_METHODS.bootstrapEnvironmentHelper, workspaceId);
      return normalizeHelperBootstrapResult(result);
    },

    async getSandboxCapabilities(workspaceId = ''): Promise<SandboxCapabilities> {
      const result = await adapter.callByName(ENV_METHODS.getSandboxCapabilities, workspaceId);
      return normalizeSandboxCapabilities(result);
    },

    onEnvironmentChanged(handler: (status: EnvironmentStatus) => void): () => void {
      return adapter.onEvent(EVENT_ENVIRONMENT_CHANGED, (event) => {
        handler(normalizeEnvironmentStatus(event.data));
      });
    },
  };
}

/**
 * Creates a realistic in-memory demo/test RPC adapter for `EnvService` and workspace guest FS calls.
 */
export function createMockEnvAdapter(initialStatuses: EnvironmentStatus[] = []): WailsAdapter {
  const listeners = new Map<string, Set<(event: { data: unknown }) => void>>();
  const statuses = new Map<string, EnvironmentStatus>();
  for (const st of initialStatuses) {
    const key = st.workspaceId || st.repoRoot;
    if (key) statuses.set(key, { ...st });
  }
  const emit = (eventName: string, data: unknown): void => {
    for (const cb of listeners.get(eventName) ?? []) {
      cb({ data });
    }
  };
  const getOrDefault = (workspaceId: string): EnvironmentStatus => {
    const existing = statuses.get(workspaceId);
    if (existing) return existing;
    return {
      workspaceId,
      repoRoot: `/work/${workspaceId}`,
      target: 'tart',
      state: 'stopped',
      summary: 'tart (ubuntu-dev)',
      hostOs: 'darwin',
      supportedOnHost: true,
      vmName: 'ubuntu-dev',
      user: 'admin',
      port: 22,
      guestWorkDir: '/workspace/project',
      hostKeyPolicy: 'accept-new',
      forwardMcp: false,
      canStart: true,
      canStop: false,
      canAttach: true,
      checkedAt: new Date().toISOString(),
    };
  };

  return {
    async callByName(methodName: string, ...args: unknown[]): Promise<unknown> {
      switch (methodName) {
        case ENV_METHODS.discoverEnvironments:
          return {
            hostOs: 'darwin',
            wslAvailable: false,
            wslDistros: [],
            tartAvailable: true,
            tartVms: [
              { name: 'ubuntu-dev', source: 'local', state: 'running', ip: '192.168.64.4', diskGb: 40 },
              { name: 'macos-ci', source: 'local', state: 'stopped', diskGb: 60 },
            ],
            sshAvailable: true,
          } satisfies EnvironmentDiscovery;
        case ENV_METHODS.listEnvironmentStatuses:
          return [...statuses.values()];
        case ENV_METHODS.getEnvironmentStatus:
          return getOrDefault(String(args[0] ?? ''));
        case ENV_METHODS.startEnvironment: {
          const wsId = String(args[0] ?? '');
          const next: EnvironmentStatus = {
            ...getOrDefault(wsId),
            state: 'running',
            guestIp: '192.168.64.4',
            canStart: false,
            canStop: true,
            checkedAt: new Date().toISOString(),
          };
          statuses.set(wsId, next);
          emit(EVENT_ENVIRONMENT_CHANGED, next);
          return next;
        }
        case ENV_METHODS.stopEnvironment: {
          const wsId = String(args[0] ?? '');
          const next: EnvironmentStatus = {
            ...getOrDefault(wsId),
            state: 'stopped',
            guestIp: undefined,
            canStart: true,
            canStop: false,
            checkedAt: new Date().toISOString(),
          };
          statuses.set(wsId, next);
          emit(EVENT_ENVIRONMENT_CHANGED, next);
          return next;
        }
        case ENV_METHODS.probeEnvironment: {
          const wsId = String(args[0] ?? '');
          const st = getOrDefault(wsId);
          return {
            status: st,
            reachable: st.state === 'running' || st.state === 'ready',
            guestOs: 'Linux aarch64',
            guestWorkDirOk: true,
            gitBranch: 'main',
            availableAgents: ['agy', 'claude', 'codex'],
            helperInstalled: true,
            helperVersion: '0.1.0-mock',
            helperPath: '/home/admin/.apex/bin/apex-remote',
            sandboxCaps: {
              os: 'linux',
              arch: 'arm64',
              backend: 'bwrap',
              available: true,
              networkIsolation: true,
              fsReadOnlyEnforced: true,
              detail: 'bubblewrap available',
            },
          } satisfies EnvironmentProbeResult;
        }
        case ENV_METHODS.getHelperBundleStatus:
          return {
            available: true,
            dir: '/Applications/ApexCode.app/Contents/Resources/helpers',
            version: '0.1.0-mock',
            protocolVersion: 1,
            binaries: [
              {
                os: 'darwin',
                arch: 'arm64',
                filename: 'apex-remote-darwin-arm64',
                sha256: 'a1b2c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0',
                sizeBytes: 4_850_120,
                verified: true,
              },
              {
                os: 'linux',
                arch: 'arm64',
                filename: 'apex-remote-linux-arm64',
                sha256: 'b2c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0a1',
                sizeBytes: 4_620_000,
                verified: true,
              },
              {
                os: 'linux',
                arch: 'amd64',
                filename: 'apex-remote-linux-amd64',
                sha256: 'c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0a1b2',
                sizeBytes: 4_790_500,
                verified: true,
              },
            ],
          } satisfies HelperBundleInfo;
        case ENV_METHODS.bootstrapEnvironmentHelper: {
          const wsId = String(args[0] ?? '');
          const st = getOrDefault(wsId);
          return {
            workspaceId: wsId,
            target: st.target,
            helperPath: '/home/admin/.apex/bin/apex-remote',
            os: 'linux',
            arch: 'arm64',
            version: '0.1.0-mock',
            protocolVersion: 1,
            sha256: 'b2c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0a1',
            uploaded: true,
            verified: true,
            sandboxCaps: {
              os: 'linux',
              arch: 'arm64',
              backend: 'bwrap',
              available: true,
              networkIsolation: true,
              fsReadOnlyEnforced: true,
              detail: 'bubblewrap ready',
            },
            detail: 'Uploaded and verified apex-remote-linux-arm64',
          } satisfies HelperBootstrapResult;
        }
        case ENV_METHODS.getSandboxCapabilities: {
          const wsId = String(args[0] ?? '');
          if (!wsId) {
            return {
              os: 'darwin',
              arch: 'arm64',
              backend: 'seatbelt',
              available: true,
              networkIsolation: true,
              fsReadOnlyEnforced: true,
              detail: 'macOS sandbox-exec (Seatbelt) available',
            } satisfies SandboxCapabilities;
          }
          return {
            os: 'linux',
            arch: 'arm64',
            backend: 'bwrap',
            available: true,
            networkIsolation: true,
            fsReadOnlyEnforced: true,
            detail: 'bubblewrap available in guest',
          } satisfies SandboxCapabilities;
        }
        case ENV_METHODS.attachEnvironmentShell:
          return {
            launched: true,
            command: 'ssh -i <vault-key> admin@192.168.64.4',
            detail: 'Launched interactive terminal',
          } satisfies EnvAttachResult;
        case ENV_METHODS.mapEnvironmentPath: {
          const rawPath = String(args[1] ?? '');
          const direction = String(args[2] ?? 'to-guest');
          return {
            inputPath: rawPath,
            mappedPath: direction === 'to-guest' ? '/workspace/project' : '/work/project',
            direction,
            matched: true,
            envTarget: 'tart',
          } satisfies EnvPathMapResult;
        }
        case ENV_METHODS.getEnvironmentGitStatus:
          return {
            branch: 'main',
            guestDir: '/workspace/project',
            files: [],
            diff: '',
            truncated: false,
          } satisfies EnvGitStatus;
        case WORKSPACE_METHODS.listWorkspaceDirectory: {
          const dirPath = String(args[1] ?? '/workspace/project');
          const scope = args[3] === 'host' ? 'host' : 'guest';
          return {
            path: dirPath || '/workspace/project',
            parent: '/workspace',
            entries: [
              { name: 'README.md', path: `${dirPath || '/workspace/project'}/README.md`, isDir: false, size: 128, kind: 'text', ext: 'md' },
            ],
            envTarget: 'tart',
            envScope: scope,
          } satisfies DirListing;
        }
        case WORKSPACE_METHODS.readWorkspaceFilePreview: {
          const filePath = String(args[1] ?? '/workspace/project/README.md');
          const scope = args[2] === 'host' ? 'host' : 'guest';
          return {
            path: filePath,
            name: filePath.split('/').pop() || 'README.md',
            kind: 'text',
            mime: 'text/markdown',
            lang: 'markdown',
            size: 18,
            text: '# Guest Workspace\n',
            envTarget: 'tart',
            envScope: scope,
          } satisfies FilePreview;
        }
        case METHODS.openSettingsWindow: {
          const tab = String(args[0] ?? '').trim();
          const win: WindowInfo = {
            id: 'settings',
            kind: 'settings',
            title: 'Settings — ApexCode',
          };
          if (tab) {
            emit(EVENT_SETTINGS_NAVIGATE, { tab });
          }
          return win;
        }
        default:
          throw new Error(`Mock adapter: unhandled method ${methodName}`);
      }
    },
    onEvent(eventName, callback) {
      let set = listeners.get(eventName);
      if (!set) {
        set = new Set();
        listeners.set(eventName, set);
      }
      set.add(callback);
      return () => {
        set.delete(callback);
      };
    },
  };
}

export const createBackend = createWailsBackend;

export const backend: BackendClient = createWailsBackend();
