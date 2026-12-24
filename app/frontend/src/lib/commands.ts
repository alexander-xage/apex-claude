import type { FocusDirection, SplitDirection } from './layout';
import type { PermissionOption, PermissionRequest, PermissionResponse } from './types';

export type SlashCommand =
  | { kind: 'resume' }
  | { kind: 'start'; harness?: string }
  | { kind: 'stop' }
  | { kind: 'archive' }
  | { kind: 'cancel' }
  | { kind: 'clear' }
  | { kind: 'rename'; title: string }
  | { kind: 'mode'; modeId: string }
  | { kind: 'model'; modelId: string }
  | { kind: 'effort'; effort: string }
  | { kind: 'ultracode'; value: string }
  | { kind: 'swarm'; goal: string }
  | { kind: 'detach' }
  | { kind: 'redock' }
  | { kind: 'settings' }
  | { kind: 'env' }
  | { kind: 'onboard' }
  | { kind: 'vault' }
  | { kind: 'browser'; url?: string }
  | { kind: 'help' }
  | { kind: 'unknown'; name: string; raw: string };

export type LayoutShortcut =
  | { kind: 'focus'; direction: FocusDirection }
  | { kind: 'split'; direction: SplitDirection }
  | { kind: 'toggle_zoom' }
  | { kind: 'cycle_tab'; delta: 1 | -1 }
  | { kind: 'cycle_pane' }
  | { kind: 'select_tab_index'; index: number }
  | { kind: 'close_tab' }
  | { kind: 'new_tab' }
  | { kind: 'new_window' }
  | { kind: 'swap_next' }
  | { kind: 'detach_active' }
  | { kind: 'open_palette' }
  | { kind: 'open_settings' }
  | { kind: 'toggle_left_sidebar' }
  | { kind: 'toggle_right_sidebar' }
  | { kind: 'zoom_in' }
  | { kind: 'zoom_out' }
  | { kind: 'zoom_reset' };

export type DetachedShortcut =
  | { kind: 'redock' }
  | { kind: 'terminate' }
  | { kind: 'zoom_in' }
  | { kind: 'zoom_out' }
  | { kind: 'zoom_reset' };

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
    case '/resume':
      return { kind: 'resume' };
    case '/start':
    case '/restart':
      return arg ? { kind: 'start', harness: arg } : { kind: 'start' };
    case '/stop':
      return { kind: 'stop' };
    case '/archive':
      return { kind: 'archive' };
    case '/cancel':
      return { kind: 'cancel' };
    case '/clear':
      return { kind: 'clear' };
    case '/rename':
      return { kind: 'rename', title: trimmed.slice(parts[0].length).trim() };
    case '/mode':
      return { kind: 'mode', modeId: trimmed.slice(parts[0].length).trim() };
    case '/model':
      return { kind: 'model', modelId: trimmed.slice(parts[0].length).trim() };
    case '/effort':
      return { kind: 'effort', effort: trimmed.slice(parts[0].length).trim() };
    case '/ultracode':
      return { kind: 'ultracode', value: trimmed.slice(parts[0].length).trim() };
    case '/swarm':
      return { kind: 'swarm', goal: trimmed.slice(parts[0].length).trim() };
    case '/detach':
    case '/popout':
      return { kind: 'detach' };
    case '/redock':
      return { kind: 'redock' };
    case '/settings':
      return { kind: 'settings' };
    case '/env':
      return { kind: 'env' };
    case '/onboard':
      return { kind: 'onboard' };
    case '/vault':
      return { kind: 'vault' };
    case '/browser': {
      const targetUrl = trimmed.slice(parts[0].length).trim();
      return targetUrl ? { kind: 'browser', url: targetUrl } : { kind: 'browser' };
    }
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

/**
 * Resolves the prompt delivery mode for an Enter keydown inside the chat composer:
 * - Returns `null` when the keydown should not submit (Shift+Enter newline, IME composition, or other keys).
 * - While idle, any plain/modified Enter sends immediately (`soft`).
 * - While busy (running / waiting-permission / starting):
 *   - `Ctrl+Enter` / `Cmd+Enter` -> `interrupt` (cancel current turn/tool immediately and send now)
 *   - `Alt+Enter`                -> `hard` (steer right after active tool call(s) finish cleanly)
 *   - `Enter`                    -> `soft` (queue FIFO to auto-send after turn finishes)
 */
export function resolvePromptSubmitDelivery(
  event: {
    key: string;
    shiftKey: boolean;
    ctrlKey?: boolean;
    metaKey?: boolean;
    altKey?: boolean;
    isComposing?: boolean;
  },
  isBusy: boolean,
  defaultBusyMode: 'soft' | 'hard' = 'soft',
): 'soft' | 'hard' | 'interrupt' | null {
  if (!shouldSubmitPrompt(event)) {
    return null;
  }
  if (!isBusy) {
    return 'soft';
  }
  if (event.ctrlKey || event.metaKey) {
    return 'interrupt';
  }
  return defaultBusyMode;
}

export interface ShortcutKeyEvent {
  key: string;
  code?: string;
  altKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  shiftKey: boolean;
}

/**
 * Matches Ctrl+` / Ctrl+~ across all platforms and keyboard layouts so the
 * top quick-jump console works uniformly everywhere (even inside text inputs).
 */
export function isQuickConsoleShortcut(event: ShortcutKeyEvent): boolean {
  return (
    event.ctrlKey &&
    !event.altKey &&
    !event.metaKey &&
    (event.code === 'Backquote' || event.key === '`' || event.key === '~')
  );
}

function detectMac(): boolean {
  return typeof navigator !== 'undefined' && /Mac/i.test(navigator.platform || navigator.userAgent);
}

export function resolveLayoutShortcut(
  event: ShortcutKeyEvent,
  isMac: boolean = detectMac(),
): LayoutShortcut | null {
  // Ctrl+` / Ctrl+~ opens the VS Code-style top quick-jump console on all platforms.
  if (isQuickConsoleShortcut(event)) {
    return { kind: 'open_palette' };
  }

  const mod = event.metaKey || event.ctrlKey;
  const tabWindowMod = isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey || event.metaKey;

  // Directional focus: Alt+Arrow or Cmd+Opt+Arrow
  if (event.altKey && !event.ctrlKey && !event.shiftKey) {
    switch (event.key) {
      case 'ArrowLeft':
        return { kind: 'focus', direction: 'left' };
      case 'ArrowRight':
        return { kind: 'focus', direction: 'right' };
      case 'ArrowUp':
        return { kind: 'focus', direction: 'up' };
      case 'ArrowDown':
        return { kind: 'focus', direction: 'down' };
    }
  }

  // Ctrl+Tab / Ctrl+Shift+Tab tab cycling
  if (event.ctrlKey && !event.metaKey && !event.altKey && event.key === 'Tab') {
    return { kind: 'cycle_tab', delta: event.shiftKey ? -1 : 1 };
  }

  // Shift+Tab cycles split panes in order (1 -> 2 -> 3 -> 1)
  if (event.shiftKey && !event.ctrlKey && !event.metaKey && !event.altKey && event.key === 'Tab') {
    return { kind: 'cycle_pane' };
  }

  if (!mod || event.altKey) {
    return null;
  }

  const lower = event.key.length === 1 ? event.key.toLowerCase() : event.key;

  if (lower === 'd') {
    return { kind: 'split', direction: event.shiftKey ? 'vertical' : 'horizontal' };
  }

  if (event.key === 'Enter' && event.shiftKey) {
    return { kind: 'toggle_zoom' };
  }

  if (!event.shiftKey && event.key === '[') {
    return { kind: 'toggle_left_sidebar' };
  }

  if (!event.shiftKey && event.key === ']') {
    return { kind: 'toggle_right_sidebar' };
  }

  if (!event.shiftKey && lower === 'w') {
    return tabWindowMod ? { kind: 'close_tab' } : null;
  }

  if (lower === 't') {
    return tabWindowMod ? { kind: event.shiftKey ? 'new_window' : 'new_tab' } : null;
  }

  if (lower === 'b') {
    return { kind: event.shiftKey ? 'toggle_right_sidebar' : 'toggle_left_sidebar' };
  }

  if (!event.shiftKey && event.key === ',') {
    return { kind: 'open_settings' };
  }

  if (event.shiftKey && lower === 's') {
    return { kind: 'swap_next' };
  }

  if (event.shiftKey && lower === 'o') {
    return { kind: 'detach_active' };
  }

  if (!event.shiftKey && lower === 'k') {
    return { kind: 'open_palette' };
  }

  if (event.key === '=' || event.key === '+') {
    return { kind: 'zoom_in' };
  }

  if (event.key === '-' || event.key === '_') {
    return { kind: 'zoom_out' };
  }

  if (!event.shiftKey && event.key === '0') {
    return { kind: 'zoom_reset' };
  }

  if (!event.shiftKey && event.key >= '1' && event.key <= '9') {
    return { kind: 'select_tab_index', index: Number(event.key) - 1 };
  }

  return null;
}

/**
 * Keyboard shortcuts active inside a free-floating detached thread window.
 * - Cmd/Ctrl+Shift+O: re-dock thread back into the main window (keeps ACP session alive).
 * - Cmd/Ctrl+Shift+W: explicitly terminate the thread (closes ACP process + window).
 * - Cmd/Ctrl+= / - / 0: zoom UI scale in / out / reset.
 * Plain Cmd/Ctrl+W never terminates the session.
 */
export function resolveDetachedShortcut(
  event: ShortcutKeyEvent,
  isMac: boolean = detectMac(),
): DetachedShortcut | null {
  const mod = event.metaKey || event.ctrlKey;
  if (!mod || event.altKey) {
    return null;
  }
  if (event.key === '=' || event.key === '+') {
    return { kind: 'zoom_in' };
  }
  if (event.key === '-' || event.key === '_') {
    return { kind: 'zoom_out' };
  }
  if (!event.shiftKey && event.key === '0') {
    return { kind: 'zoom_reset' };
  }
  if (!event.shiftKey) {
    return null;
  }
  const lower = event.key.length === 1 ? event.key.toLowerCase() : event.key;
  if (lower === 'o') {
    return { kind: 'redock' };
  }
  if (lower === 'w') {
    const closeMod = isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey || event.metaKey;
    return closeMod ? { kind: 'terminate' } : null;
  }
  return null;
}

export const HELP_TEXT = [
  'commands: /mode <id> · /model <id> · /effort <level> · /ultracode [on|off] · /swarm [task|board] · /browser [url] · /vault · /env · /onboard · /rename <title> · /resume · /restart · /stop · /cancel · /clear · /detach · /redock · /settings · /help',
  'prompt: Enter send (mid-run uses Per-ACP Queue or Steer) · Ctrl/Cmd+Enter interrupt & clear backlog · Shift+Enter newline · / command & skill menu · Esc/Ctrl+C cancel turn',
  'screens & windows: Cmd/Ctrl+T new screen · Cmd/Ctrl+Shift+T new window · Cmd/Ctrl+W close subtab/pane/screen · Cmd/Ctrl+Shift+O pop out / re-dock',
  'sidebars & settings: Cmd/Ctrl+[ or B left sidebar · Cmd/Ctrl+] or Shift+B right sidebar · Cmd/Ctrl+, settings window · Ctrl+~ quick console · Cmd/Ctrl+K palette · Cmd/Ctrl+=/-/0 zoom',
  'voice: Ctrl+Space push-to-talk dictation',
  'panes: Shift+Tab next split pane · Ctrl+Tab / Ctrl+Shift+Tab cycle screens · Alt/Cmd+Opt+Arrow focus · Cmd/Ctrl+D split right · Cmd/Ctrl+Shift+D split down · Cmd/Ctrl+Shift+Enter zoom · Cmd/Ctrl+Shift+S swap',
  'stream: j/k or ↑/↓ focus block · Space/Enter toggle block · i or / focus prompt',
  'permission: y allow once · a allow session · n/Esc deny',
].join('\n');
