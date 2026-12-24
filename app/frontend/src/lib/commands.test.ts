import { describe, expect, it } from 'vitest';
import {
  HELP_TEXT,
  isQuickConsoleShortcut,
  parseSlashCommand,
  permissionOptionHotkey,
  resolveDetachedShortcut,
  resolveLayoutShortcut,
  resolvePermissionKey,
  resolvePromptSubmitDelivery,
  shouldSubmitPrompt,
} from './commands';
import type { PermissionOption, PermissionRequest } from './types';

function makePerm(options: PermissionOption[]): PermissionRequest {
  return {
    requestId: 'p1',
    toolCallId: 'tc-1',
    title: 'Run shell command',
    toolKind: 'execute',
    options,
  };
}

describe('parseSlashCommand', () => {
  it('parses known session and stream slash commands', () => {
    expect(parseSlashCommand('/resume')).toEqual({ kind: 'resume' });
    expect(parseSlashCommand('  /RESUME  ')).toEqual({ kind: 'resume' });
    expect(parseSlashCommand('/start')).toEqual({ kind: 'start' });
    expect(parseSlashCommand('/restart')).toEqual({ kind: 'start' });
    expect(parseSlashCommand('  /start   agy  ')).toEqual({ kind: 'start', harness: 'agy' });
    expect(parseSlashCommand('/STOP')).toEqual({ kind: 'stop' });
    expect(parseSlashCommand('/archive')).toEqual({ kind: 'archive' });
    expect(parseSlashCommand(' /ARCHIVE ')).toEqual({ kind: 'archive' });
    expect(parseSlashCommand('/cancel')).toEqual({ kind: 'cancel' });
    expect(parseSlashCommand('/clear')).toEqual({ kind: 'clear' });
    expect(parseSlashCommand('/ultracode')).toEqual({ kind: 'ultracode', value: '' });
    expect(parseSlashCommand('/ultracode on')).toEqual({ kind: 'ultracode', value: 'on' });
    expect(parseSlashCommand('/ultracode off')).toEqual({ kind: 'ultracode', value: 'off' });
    expect(parseSlashCommand('/swarm')).toEqual({ kind: 'swarm', goal: '' });
    expect(parseSlashCommand('/swarm fix auth')).toEqual({ kind: 'swarm', goal: 'fix auth' });
    expect(parseSlashCommand('/vault')).toEqual({ kind: 'vault' });
    expect(parseSlashCommand('  /VAULT  ')).toEqual({ kind: 'vault' });
    expect(parseSlashCommand('/env')).toEqual({ kind: 'env' });
    expect(parseSlashCommand('  /ENV  ')).toEqual({ kind: 'env' });
    expect(parseSlashCommand('/onboard')).toEqual({ kind: 'onboard' });
    expect(parseSlashCommand('  /ONBOARD  ')).toEqual({ kind: 'onboard' });
    expect(parseSlashCommand('/browser')).toEqual({ kind: 'browser' });
    expect(parseSlashCommand('  /BROWSER  ')).toEqual({ kind: 'browser' });
    expect(parseSlashCommand('/browser https://example.com/login')).toEqual({
      kind: 'browser',
      url: 'https://example.com/login',
    });
    expect(parseSlashCommand('/help')).toEqual({ kind: 'help' });
    expect(HELP_TEXT).toContain('/vault');
    expect(HELP_TEXT).toContain('/env');
    expect(HELP_TEXT).toContain('/onboard');
    expect(HELP_TEXT).toContain('/browser');
    expect(HELP_TEXT).toContain('Ctrl+~');
    expect(HELP_TEXT).toContain('Ctrl+Space');
    expect(HELP_TEXT).not.toContain('Hold Spacebar');
    expect(HELP_TEXT).toContain('new screen');
  });

  it('marks unknown slash commands and returns null for normal prompts', () => {
    expect(parseSlashCommand('/foo bar')).toEqual({
      kind: 'unknown',
      name: '/foo',
      raw: '/foo bar',
    });
    expect(parseSlashCommand('write a test')).toBeNull();
    expect(parseSlashCommand('   ')).toBeNull();
  });
});

describe('resolvePermissionKey', () => {
  const fullOptions: PermissionOption[] = [
    { optionId: 'opt-once', name: 'Allow once', kind: 'allow_once' },
    { optionId: 'opt-always', name: 'Allow for session', kind: 'allow_always' },
    { optionId: 'opt-deny', name: 'Deny', kind: 'reject_once' },
  ];

  it('maps y, a, n, and Escape to exact ACP permission optionIds with outcome selected', () => {
    const req = makePerm(fullOptions);

    expect(resolvePermissionKey('y', req)).toEqual({
      action: 'respond',
      response: { requestId: 'p1', optionId: 'opt-once', outcome: 'selected' },
    });
    expect(resolvePermissionKey('A', req)).toEqual({
      action: 'respond',
      response: { requestId: 'p1', optionId: 'opt-always', outcome: 'selected' },
    });
    expect(resolvePermissionKey('n', req)).toEqual({
      action: 'respond',
      response: { requestId: 'p1', optionId: 'opt-deny', outcome: 'selected' },
    });
    // Contract: Esc maps to reject option, never outcome:'cancelled'.
    expect(resolvePermissionKey('Escape', req)).toEqual({
      action: 'respond',
      response: { requestId: 'p1', optionId: 'opt-deny', outcome: 'selected' },
    });
  });

  it('falls back to reject_always when reject_once is absent', () => {
    const req = makePerm([
      { optionId: 'opt-once', name: 'Allow once', kind: 'allow_once' },
      { optionId: 'opt-reject-all', name: 'Reject always', kind: 'reject_always' },
    ]);

    expect(resolvePermissionKey('n', req)).toEqual({
      action: 'respond',
      response: { requestId: 'p1', optionId: 'opt-reject-all', outcome: 'selected' },
    });
    expect(resolvePermissionKey('Escape', req)).toEqual({
      action: 'respond',
      response: { requestId: 'p1', optionId: 'opt-reject-all', outcome: 'selected' },
    });
  });

  it('returns cancel_turn on n and Escape when option list has no reject kind', () => {
    const req = makePerm([{ optionId: 'opt-once', name: 'Allow once', kind: 'allow_once' }]);

    expect(resolvePermissionKey('n', req)).toEqual({ action: 'cancel_turn' });
    expect(resolvePermissionKey('Escape', req)).toEqual({ action: 'cancel_turn' });
    expect(resolvePermissionKey('a', req)).toBeNull();
    expect(resolvePermissionKey('x', req)).toBeNull();
  });

  it('assigns matching hotkey badges to options', () => {
    expect(permissionOptionHotkey(fullOptions[0], fullOptions)).toBe('y');
    expect(permissionOptionHotkey(fullOptions[1], fullOptions)).toBe('a');
    expect(permissionOptionHotkey(fullOptions[2], fullOptions)).toBe('n');
  });
});

describe('shouldSubmitPrompt', () => {
  it('submits on Enter without Shift or IME composition', () => {
    expect(shouldSubmitPrompt({ key: 'Enter', shiftKey: false })).toBe(true);
    expect(shouldSubmitPrompt({ key: 'Enter', shiftKey: true })).toBe(false);
    expect(shouldSubmitPrompt({ key: 'Enter', shiftKey: false, isComposing: true })).toBe(false);
    expect(shouldSubmitPrompt({ key: 'a', shiftKey: false })).toBe(false);
  });

  it('resolves per-ACP default busy mode (soft/hard) on Enter and interrupt on Ctrl/Cmd+Enter', () => {
    expect(resolvePromptSubmitDelivery({ key: 'Enter', shiftKey: true }, true)).toBeNull();
    expect(resolvePromptSubmitDelivery({ key: 'Enter', shiftKey: false }, false)).toBe('soft');
    expect(resolvePromptSubmitDelivery({ key: 'Enter', shiftKey: false }, false, 'hard')).toBe('soft');
    expect(resolvePromptSubmitDelivery({ key: 'Enter', shiftKey: false }, true, 'soft')).toBe('soft');
    expect(resolvePromptSubmitDelivery({ key: 'Enter', shiftKey: false }, true, 'hard')).toBe('hard');
    expect(resolvePromptSubmitDelivery({ key: 'Enter', shiftKey: false, ctrlKey: true }, true, 'soft')).toBe(
      'interrupt',
    );
    expect(resolvePromptSubmitDelivery({ key: 'Enter', shiftKey: false, metaKey: true }, true, 'hard')).toBe(
      'interrupt',
    );
  });
});

describe('resolveLayoutShortcut', () => {
  const base = { altKey: false, ctrlKey: false, metaKey: false, shiftKey: false };

  it('maps Alt+Arrow and Cmd+Opt+Arrow to directional pane focus', () => {
    expect(resolveLayoutShortcut({ ...base, altKey: true, key: 'ArrowLeft' })).toEqual({
      kind: 'focus',
      direction: 'left',
    });
    expect(
      resolveLayoutShortcut({ ...base, metaKey: true, altKey: true, key: 'ArrowRight' }),
    ).toEqual({
      kind: 'focus',
      direction: 'right',
    });
    expect(resolveLayoutShortcut({ ...base, altKey: true, key: 'ArrowUp' })).toEqual({
      kind: 'focus',
      direction: 'up',
    });
    expect(resolveLayoutShortcut({ ...base, altKey: true, key: 'ArrowDown' })).toEqual({
      kind: 'focus',
      direction: 'down',
    });
  });

  it('maps split, zoom, tab cycling, swap, and close shortcuts', () => {
    expect(resolveLayoutShortcut({ ...base, metaKey: true, key: 'd' })).toEqual({
      kind: 'split',
      direction: 'horizontal',
    });
    expect(
      resolveLayoutShortcut({ ...base, ctrlKey: true, shiftKey: true, key: 'D' }),
    ).toEqual({
      kind: 'split',
      direction: 'vertical',
    });
    expect(
      resolveLayoutShortcut({ ...base, metaKey: true, shiftKey: true, key: 'Enter' }),
    ).toEqual({
      kind: 'toggle_zoom',
    });
    expect(resolveLayoutShortcut({ ...base, metaKey: true, key: ']' })).toEqual({
      kind: 'toggle_right_sidebar',
    });
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: '[' })).toEqual({
      kind: 'toggle_left_sidebar',
    });
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: 'Tab' })).toEqual({
      kind: 'cycle_tab',
      delta: 1,
    });
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, shiftKey: true, key: 'Tab' })).toEqual({
      kind: 'cycle_tab',
      delta: -1,
    });
    expect(resolveLayoutShortcut({ ...base, shiftKey: true, key: 'Tab' })).toEqual({
      kind: 'cycle_pane',
    });
    expect(resolveLayoutShortcut({ ...base, metaKey: true, key: 'w' })).toEqual({
      kind: 'close_tab',
    });
    expect(resolveLayoutShortcut({ ...base, metaKey: true, shiftKey: true, key: 'S' })).toEqual({
      kind: 'swap_next',
    });
    expect(resolveLayoutShortcut({ ...base, metaKey: true, shiftKey: true, key: 'O' })).toEqual({
      kind: 'detach_active',
    });
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, shiftKey: true, key: 'o' })).toEqual({
      kind: 'detach_active',
    });
    expect(resolveLayoutShortcut({ ...base, metaKey: true, key: 'k' })).toEqual({
      kind: 'open_palette',
    });
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: 'K' })).toEqual({
      kind: 'open_palette',
    });
    expect(resolveLayoutShortcut({ ...base, metaKey: true, shiftKey: true, key: 'k' })).toBeNull();
    expect(resolveLayoutShortcut({ ...base, metaKey: true, key: 'o' })).toBeNull();
    expect(resolveLayoutShortcut({ ...base, key: 'j' })).toBeNull();
  });

  it('unbinds Ctrl+T / Ctrl+Shift+T / Ctrl+W on macOS and binds Command only', () => {
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: 't' }, true)).toBeNull();
    expect(
      resolveLayoutShortcut({ ...base, ctrlKey: true, shiftKey: true, key: 'T' }, true),
    ).toBeNull();
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: 'w' }, true)).toBeNull();
    expect(
      resolveLayoutShortcut({ ...base, metaKey: true, ctrlKey: true, key: 'w' }, true),
    ).toBeNull();

    expect(resolveLayoutShortcut({ ...base, metaKey: true, key: 't' }, true)).toEqual({
      kind: 'new_tab',
    });
    expect(
      resolveLayoutShortcut({ ...base, metaKey: true, shiftKey: true, key: 'T' }, true),
    ).toEqual({
      kind: 'new_window',
    });
    expect(resolveLayoutShortcut({ ...base, metaKey: true, key: 'w' }, true)).toEqual({
      kind: 'close_tab',
    });

    // Non-macOS keeps Ctrl+T / Ctrl+Shift+T / Ctrl+W active.
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: 't' }, false)).toEqual({
      kind: 'new_tab',
    });
    expect(
      resolveLayoutShortcut({ ...base, ctrlKey: true, shiftKey: true, key: 'T' }, false),
    ).toEqual({
      kind: 'new_window',
    });
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: 'w' }, false)).toEqual({
      kind: 'close_tab',
    });
  });

  it('maps Ctrl+` and Ctrl+~ to open_palette on all platforms', () => {
    expect(isQuickConsoleShortcut({ ...base, ctrlKey: true, key: '`', code: 'Backquote' })).toBe(
      true,
    );
    expect(
      isQuickConsoleShortcut({
        ...base,
        ctrlKey: true,
        shiftKey: true,
        key: '~',
        code: 'Backquote',
      }),
    ).toBe(true);
    expect(
      resolveLayoutShortcut({ ...base, ctrlKey: true, key: '`', code: 'Backquote' }, true),
    ).toEqual({ kind: 'open_palette' });
    expect(
      resolveLayoutShortcut(
        { ...base, ctrlKey: true, shiftKey: true, key: '~', code: 'Backquote' },
        false,
      ),
    ).toEqual({ kind: 'open_palette' });
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: '`' }, false)).toEqual({
      kind: 'open_palette',
    });
    expect(resolveLayoutShortcut({ ...base, ctrlKey: true, key: '~' }, true)).toEqual({
      kind: 'open_palette',
    });
    // Must not fire when Alt or Meta is also pressed.
    expect(
      resolveLayoutShortcut({ ...base, ctrlKey: true, altKey: true, key: '`', code: 'Backquote' }),
    ).toBeNull();
    expect(
      resolveLayoutShortcut({ ...base, ctrlKey: true, metaKey: true, key: '`', code: 'Backquote' }),
    ).toBeNull();
  });
});

describe('resolveDetachedShortcut', () => {
  const base = { altKey: false, ctrlKey: false, metaKey: false, shiftKey: false };

  it('maps Cmd/Ctrl+Shift+O to re-dock and Cmd/Ctrl+Shift+W to terminate', () => {
    expect(resolveDetachedShortcut({ ...base, metaKey: true, shiftKey: true, key: 'O' })).toEqual({
      kind: 'redock',
    });
    expect(resolveDetachedShortcut({ ...base, ctrlKey: true, shiftKey: true, key: 'o' })).toEqual({
      kind: 'redock',
    });
    expect(
      resolveDetachedShortcut({ ...base, metaKey: true, shiftKey: true, key: 'W' }, true),
    ).toEqual({
      kind: 'terminate',
    });
    expect(
      resolveDetachedShortcut({ ...base, ctrlKey: true, shiftKey: true, key: 'w' }, true),
    ).toBeNull();
    expect(
      resolveDetachedShortcut({ ...base, ctrlKey: true, shiftKey: true, key: 'w' }, false),
    ).toEqual({
      kind: 'terminate',
    });
  });

  it('never maps plain Cmd/Ctrl+W or unmodified keys to terminate', () => {
    expect(resolveDetachedShortcut({ ...base, metaKey: true, key: 'w' })).toBeNull();
    expect(resolveDetachedShortcut({ ...base, ctrlKey: true, key: 'w' })).toBeNull();
    expect(resolveDetachedShortcut({ ...base, metaKey: true, key: 'o' })).toBeNull();
    expect(
      resolveDetachedShortcut({ ...base, metaKey: true, shiftKey: true, altKey: true, key: 'W' }),
    ).toBeNull();
    expect(resolveDetachedShortcut({ ...base, shiftKey: true, key: 'W' })).toBeNull();
  });
});
