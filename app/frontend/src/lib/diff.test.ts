import { describe, expect, it } from 'vitest';
import { formatBytes, parseUnifiedDiff } from './diff';

describe('parseUnifiedDiff', () => {
  it('returns empty array for empty or whitespace-only diffs', () => {
    expect(parseUnifiedDiff('')).toEqual([]);
    expect(parseUnifiedDiff('   \n\n')).toEqual([]);
  });

  it('parses multi-file diffs with hunks, line numbers, additions, deletions, and meta lines', () => {
    const sample = [
      'diff --git a/auth/oauth.go b/auth/oauth.go',
      'index 1111111..2222222 100644',
      '--- a/auth/oauth.go',
      '+++ b/auth/oauth.go',
      '@@ -10,4 +10,5 @@ package auth',
      ' func verify() {',
      '-    return false',
      '+    // check token',
      '+    return true',
      ' }',
      '\\ No newline at end of file',
      'diff --git a/old.txt b/new.txt',
      'similarity index 100%',
      'rename from old.txt',
      'rename to new.txt',
      'diff --git a/logo.png b/logo.png',
      'Binary files a/logo.png and b/logo.png differ',
    ].join('\n');

    const files = parseUnifiedDiff(sample);
    expect(files).toHaveLength(3);

    const goFile = files[0];
    expect(goFile.path).toBe('auth/oauth.go');
    expect(goFile.oldPath).toBeUndefined();
    expect(goFile.additions).toBe(2);
    expect(goFile.deletions).toBe(1);
    expect(goFile.binary).toBe(false);
    expect(goFile.hunks).toHaveLength(1);
    expect(goFile.hunks[0].oldStart).toBe(10);
    expect(goFile.hunks[0].newStart).toBe(10);
    expect(goFile.hunks[0].lines).toEqual([
      { kind: 'context', text: ' func verify() {', oldLine: 10, newLine: 10 },
      { kind: 'del', text: '-    return false', oldLine: 11, newLine: null },
      { kind: 'add', text: '+    // check token', oldLine: null, newLine: 11 },
      { kind: 'add', text: '+    return true', oldLine: null, newLine: 12 },
      { kind: 'context', text: ' }', oldLine: 12, newLine: 13 },
      { kind: 'meta', text: '\\ No newline at end of file', oldLine: null, newLine: null },
    ]);

    const renamed = files[1];
    expect(renamed.oldPath).toBe('old.txt');
    expect(renamed.path).toBe('new.txt');
    expect(renamed.hunks).toHaveLength(0);

    const bin = files[2];
    expect(bin.path).toBe('logo.png');
    expect(bin.binary).toBe(true);
  });

  it('handles multiple hunks in one file and CRLF line endings', () => {
    const sample = [
      'diff --git a/a.ts b/a.ts',
      '@@ -1,2 +1,2 @@',
      '-a',
      '+A',
      ' b',
      '@@ -20 +20 @@',
      '-x',
      '+X',
    ].join('\r\n');

    const files = parseUnifiedDiff(sample);
    expect(files).toHaveLength(1);
    expect(files[0].hunks).toHaveLength(2);
    expect(files[0].hunks[1].oldStart).toBe(20);
    expect(files[0].hunks[1].oldCount).toBe(1);
    expect(files[0].hunks[1].lines).toEqual([
      { kind: 'del', text: '-x', oldLine: 20, newLine: null },
      { kind: 'add', text: '+X', oldLine: null, newLine: 20 },
    ]);
  });

  it('formats byte sizes cleanly', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(2048)).toBe('2.0 KiB');
    expect(formatBytes(1024 * 1024)).toBe('1.00 MiB');
  });
});
