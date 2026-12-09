import type { PermissionOption, PermissionRequest, PermissionResponse } from './types';

export type SlashCommand =
  | { kind: 'start'; harness?: string }
  | { kind: 'stop' }
  | { kind: 'cancel' }
  | { kind: 'clear' }
  | { kind: 'help' }
  | { kind: 'unknown'; name: string; raw: string };

export type PermissionKeyAction =
  | { action: 'respond'; response: PermissionResponse }
  | { action: 'cancel_turn' };

export function parseSlashCommand(input: string): SlashCommand | null {
  const trimmed = input.trim();
  if (!trimmed.startsWith('/')) {
    return null;
  }
  const parts = trimmed.split(/\s+/);
  const name = parts[0].toLowerCase();
  const arg = parts[1];

  switch (name) {
    case '/start':
      return arg ? { kind: 'start', harness: arg } : { kind: 'start' };
    case '/stop':
      return { kind: 'stop' };
    case '/cancel':
      return { kind: 'cancel' };
    case '/clear':
      return { kind: 'clear' };
    case '/help':
      return { kind: 'help' };
    default:
      return { kind: 'unknown', name, raw: trimmed };
  }
}

export function findAllowOnceOption(options: PermissionOption[]): PermissionOption | undefined {
  return options.find((opt) => opt.kind === 'allow_once');
}

export function findAllowSessionOption(options: PermissionOption[]): PermissionOption | undefined {
  return options.find((opt) => opt.kind === 'allow_always');
}

export function findRejectOption(options: PermissionOption[]): PermissionOption | undefined {
  return (
    options.find((opt) => opt.kind === 'reject_once') ??
    options.find((opt) => opt.kind === 'reject_always')
  );
}

/**
 * Maps a keyboard key to a permission action for the active pending permission request.
 *
 * Contract:
 * - `y` -> `allow_once`
 * - `a` -> `allow_always` (allow session)
 * - `n` and `Escape` -> `reject_once` (fallback `reject_always`), never `outcome: 'cancelled'`.
 *   If no reject option is offered, returns `{ action: 'cancel_turn' }` so the UI calls `CancelTurn`.
 */
export function resolvePermissionKey(
  key: string,
  req: PermissionRequest,
): PermissionKeyAction | null {
  const lower = key.length === 1 ? key.toLowerCase() : key;

  if (lower === 'y') {
    const opt = findAllowOnceOption(req.options);
    if (!opt) return null;
    return {
      action: 'respond',
      response: {
        requestId: req.requestId,
        optionId: opt.optionId,
        outcome: 'selected',
      },
    };
  }

  if (lower === 'a') {
    const opt = findAllowSessionOption(req.options);
    if (!opt) return null;
    return {
      action: 'respond',
      response: {
        requestId: req.requestId,
        optionId: opt.optionId,
        outcome: 'selected',
      },
    };
  }

  if (lower === 'n' || key === 'Escape') {
    const opt = findRejectOption(req.options);
    if (!opt) {
      return { action: 'cancel_turn' };
    }
    return {
      action: 'respond',
      response: {
        requestId: req.requestId,
        optionId: opt.optionId,
        outcome: 'selected',
      },
    };
  }

  return null;
}

export function permissionOptionHotkey(
  option: PermissionOption,
  allOptions: PermissionOption[],
): 'y' | 'a' | 'n' | null {
  if (option.optionId === findAllowOnceOption(allOptions)?.optionId) {
    return 'y';
  }
  if (option.optionId === findAllowSessionOption(allOptions)?.optionId) {
    return 'a';
  }
  if (option.optionId === findRejectOption(allOptions)?.optionId) {
    return 'n';
  }
  return null;
}

export function shouldSubmitPrompt(event: {
  key: string;
  shiftKey: boolean;
  isComposing?: boolean;
}): boolean {
  return event.key === 'Enter' && !event.shiftKey && !event.isComposing;
}

export const HELP_TEXT = [
  'commands: /start [agy] · /stop · /cancel · /clear · /help',
  'prompt: Enter send · Shift+Enter newline · Esc/Ctrl+C cancel turn',
  'stream: j/k or ↑/↓ focus block · Space/Enter toggle block · i or / focus prompt',
  'permission: y allow once · a allow session · n/Esc deny',
].join('\n');
