export type WindowKind = 'main' | 'secondary';

export interface WindowInfo {
  id: string;
  kind: WindowKind;
  title: string;
}

/**
 * Mirrors `apex where --json` keys from the Go backend (`apex/app/internal/shell.WorkspaceInfo`).
 */
export interface WorkspaceInfo {
  root: string;
  layout: string;
  state: string;
  skills: string;
  framing: string;
  workers?: string;
  workersEnabled: boolean;
  live: string;
  git: string;
  tiers: string;
}

export type WindowRoute =
  | { kind: 'main'; id: 'main' }
  | { kind: 'secondary'; id: string };
