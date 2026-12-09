import { describe, expect, it } from 'vitest';
import { parseMessageSegments } from './markdown';

describe('parseMessageSegments', () => {
  it('returns empty array for empty text and a single text segment when no fences exist', () => {
    expect(parseMessageSegments('')).toEqual([]);
    expect(parseMessageSegments('Hello plain TUI text\nsecond line')).toEqual([
      { kind: 'text', text: 'Hello plain TUI text\nsecond line' },
    ]);
  });

  it('parses fenced code blocks with language tags and surrounding prose', () => {
    const input = [
      'Here is the Go fix:',
      '```go',
      'func Add(a, b int) int {',
      '  return a + b',
      '}',
      '```',
      'And a shell check:',
      '```bash',
      'go test -race ./...',
      '```',
    ].join('\n');

    expect(parseMessageSegments(input)).toEqual([
      { kind: 'text', text: 'Here is the Go fix:' },
      {
        kind: 'code',
        lang: 'go',
        code: 'func Add(a, b int) int {\n  return a + b\n}',
        closed: true,
      },
      { kind: 'text', text: 'And a shell check:' },
      {
        kind: 'code',
        lang: 'bash',
        code: 'go test -race ./...',
        closed: true,
      },
    ]);
  });

  it('handles unclosed fences gracefully while streaming', () => {
    const streaming = [
      'Starting snippet:',
      '```typescript',
      'export const x = 1;',
      'export const y = 2;',
    ].join('\n');

    expect(parseMessageSegments(streaming)).toEqual([
      { kind: 'text', text: 'Starting snippet:' },
      {
        kind: 'code',
        lang: 'typescript',
        code: 'export const x = 1;\nexport const y = 2;',
        closed: false,
      },
    ]);
  });

  it('supports tilde fences, longer fences containing shorter fences, and CRLF line endings', () => {
    const input = 'Intro\r\n````md\r\n```ts\r\nconst a = 1;\r\n```\r\n````\r\n~~~sql\r\nSELECT 1;\r\n~~~';

    expect(parseMessageSegments(input)).toEqual([
      { kind: 'text', text: 'Intro' },
      {
        kind: 'code',
        lang: 'md',
        code: '```ts\nconst a = 1;\n```',
        closed: true,
      },
      {
        kind: 'code',
        lang: 'sql',
        code: 'SELECT 1;',
        closed: true,
      },
    ]);
  });

  it('keeps HTML-like content as pure plain text without escaping or injecting markup', () => {
    const input = '```html\n<script>alert("xss")</script>\n```\nUse <b>tags</b> literally.';
    const segments = parseMessageSegments(input);
    expect(segments).toEqual([
      { kind: 'code', lang: 'html', code: '<script>alert("xss")</script>', closed: true },
      { kind: 'text', text: 'Use <b>tags</b> literally.' },
    ]);
  });
});
