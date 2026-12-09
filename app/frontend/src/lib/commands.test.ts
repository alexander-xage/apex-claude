import { describe, expect, it } from 'vitest';
import {
  parseSlashCommand,
  permissionOptionHotkey,
  resolvePermissionKey,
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
    expect(parseSlashCommand('/start')).toEqual({ kind: 'start' });
    expect(parseSlashCommand('  /start   agy  ')).toEqual({ kind: 'start', harness: 'agy' });
    expect(parseSlashCommand('/STOP')).toEqual({ kind: 'stop' });
    expect(parseSlashCommand('/cancel')).toEqual({ kind: 'cancel' });
    expect(parseSlashCommand('/clear')).toEqual({ kind: 'clear' });
    expect(parseSlashCommand('/help')).toEqual({ kind: 'help' });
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
});
