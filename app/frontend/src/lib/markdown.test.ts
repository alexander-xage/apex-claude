import { describe, expect, it } from 'vitest';
import {
  classifyMediaKind,
  filePathBasename,
  formatLineRange,
  isExternalHttpUrl,
  parseFileHref,
  parseInlineTokens,
  parseMessageSegments,
  parseProseLines,
  resolveLocalFilePath,
} from './markdown';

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

describe('file link parsing, media classification, and path resolution', () => {
  it('classifies image, audio, video, pdf, and generic files by extension', () => {
    expect(classifyMediaKind('/tmp/shot.png')).toBe('image');
    expect(classifyMediaKind('https://example.com/photo.JPG?w=800#top')).toBe('image');
    expect(classifyMediaKind('./clip.mp3')).toBe('audio');
    expect(classifyMediaKind('audio/recording.opus')).toBe('audio');
    expect(classifyMediaKind('/tmp/demo.mp4')).toBe('video');
    expect(classifyMediaKind('./screencast.webm')).toBe('video');
    expect(classifyMediaKind('/docs/spec.pdf')).toBe('pdf');
    expect(classifyMediaKind('src/lib/voice.ts')).toBe('file');
    expect(classifyMediaKind('Makefile')).toBe('file');
  });

  it('parses file:// URLs with line ranges and percent-encoding', () => {
    expect(parseFileHref('file:///Users/dev/app/src/voice.ts#L10-L20')).toEqual({
      path: '/Users/dev/app/src/voice.ts',
      lineStart: 10,
      lineEnd: 20,
      isFileUrl: true,
    });

    expect(parseFileHref('file:///Users/dev/my%20notes/spec.md#L42')).toEqual({
      path: '/Users/dev/my notes/spec.md',
      lineStart: 42,
      lineEnd: undefined,
      isFileUrl: true,
    });

    expect(parseFileHref('file://localhost/tmp/file.go#L30-L15')).toEqual({
      path: '/tmp/file.go',
      lineStart: 15,
      lineEnd: 30,
      isFileUrl: true,
    });

    expect(parseFileHref('file:///C:/Users/dev/main.ts#L5')).toEqual({
      path: 'C:/Users/dev/main.ts',
      lineStart: 5,
      lineEnd: undefined,
      isFileUrl: true,
    });
  });

  it('parses absolute, relative, and workspace-relative file paths with :line and #L suffixes', () => {
    expect(parseFileHref('/abs/path/to/file.ts')).toEqual({
      path: '/abs/path/to/file.ts',
      lineStart: undefined,
      lineEnd: undefined,
      isFileUrl: false,
    });

    expect(parseFileHref('./rel/path.ts#L10-20')).toEqual({
      path: './rel/path.ts',
      lineStart: 10,
      lineEnd: 20,
      isFileUrl: false,
    });

    expect(parseFileHref('src/foo.ts:42')).toEqual({
      path: 'src/foo.ts',
      lineStart: 42,
      lineEnd: undefined,
      isFileUrl: false,
    });

    expect(parseFileHref('src/foo.ts:10-25')).toEqual({
      path: 'src/foo.ts',
      lineStart: 10,
      lineEnd: 25,
      isFileUrl: false,
    });

    expect(parseFileHref('src/foo.ts:42:8')).toEqual({
      path: 'src/foo.ts',
      lineStart: 42,
      lineEnd: undefined,
      isFileUrl: false,
    });

    expect(parseFileHref('README.md:12')).toEqual({
      path: 'README.md',
      lineStart: 12,
      lineEnd: undefined,
      isFileUrl: false,
    });
  });

  it('rejects external URLs, dangerous schemes, anchors, and non-file schemes', () => {
    expect(parseFileHref('https://example.com/file.ts')).toBeNull();
    expect(parseFileHref('http://localhost:3000/app')).toBeNull();
    expect(parseFileHref('javascript:alert(1)')).toBeNull();
    expect(parseFileHref('data:text/html,<script>alert(1)</script>')).toBeNull();
    expect(parseFileHref('vbscript:msgbox(1)')).toBeNull();
    expect(parseFileHref('mailto:user@example.com')).toBeNull();
    expect(parseFileHref('tel:12345')).toBeNull();
    expect(parseFileHref('#section-heading')).toBeNull();
    expect(parseFileHref('//cdn.example.com/img.png')).toBeNull();

    expect(isExternalHttpUrl('https://example.com/docs')).toBe(true);
    expect(isExternalHttpUrl('http://127.0.0.1:8080')).toBe(true);
    expect(isExternalHttpUrl('javascript:alert(1)')).toBe(false);
    expect(isExternalHttpUrl('file:///tmp/a.txt')).toBe(false);
  });

  it('resolves relative paths against cwd and normalizes dot segments', () => {
    expect(resolveLocalFilePath('/abs/path/a.ts', '/repo')).toBe('/abs/path/a.ts');
    expect(resolveLocalFilePath('./src/lib/voice.ts', '/repo/app')).toBe('/repo/app/src/lib/voice.ts');
    expect(resolveLocalFilePath('../shared/util.ts', '/repo/app/frontend')).toBe('/repo/app/shared/util.ts');
    expect(resolveLocalFilePath('src/foo.ts', '/repo/')).toBe('/repo/src/foo.ts');
    expect(resolveLocalFilePath('~/notes.md', '/repo')).toBe('~/notes.md');
    expect(resolveLocalFilePath('src/foo.ts')).toBe('src/foo.ts');
    expect(formatLineRange(10, 20)).toBe('L10-L20');
    expect(formatLineRange(10)).toBe('L10');
    expect(filePathBasename('/Users/dev/app/voice.ts')).toBe('voice.ts');
  });
});

describe('parseInlineTokens', () => {
  it('parses local file links, external links, bare file:// URLs, inline code, bold, and italic', () => {
    const tokens = parseInlineTokens(
      'Check [voice.ts](file:///repo/voice.ts#L10-L20), **bold**, *italic*, `code`, and [docs](https://example.com).',
    );
    expect(tokens).toEqual([
      { kind: 'text', text: 'Check ' },
      {
        kind: 'link',
        label: 'voice.ts',
        href: 'file:///repo/voice.ts#L10-L20',
        external: false,
        file: {
          path: '/repo/voice.ts',
          lineStart: 10,
          lineEnd: 20,
          isFileUrl: true,
        },
      },
      { kind: 'text', text: ', ' },
      { kind: 'strong', text: 'bold' },
      { kind: 'text', text: ', ' },
      { kind: 'em', text: 'italic' },
      { kind: 'text', text: ', ' },
      { kind: 'code', text: 'code' },
      { kind: 'text', text: ', and ' },
      {
        kind: 'link',
        label: 'docs',
        href: 'https://example.com',
        external: true,
      },
      { kind: 'text', text: '.' },
    ]);
  });

  it('parses bare file:/// URLs in plain text and strips trailing sentence punctuation', () => {
    const tokens = parseInlineTokens('Edited file:///Users/dev/app/main.go#L42-L55, see details.');
    expect(tokens).toEqual([
      { kind: 'text', text: 'Edited ' },
      {
        kind: 'link',
        label: 'main.go',
        href: 'file:///Users/dev/app/main.go#L42-L55',
        external: false,
        file: {
          path: '/Users/dev/app/main.go',
          lineStart: 42,
          lineEnd: 55,
          isFileUrl: true,
        },
      },
      { kind: 'text', text: ', see details.' },
    ]);
  });

  it('parses inline image, audio, video, and pdf media tokens for local and external sources', () => {
    const tokens = parseInlineTokens(
      '![Screen](./shots/ui.png) ![Clip](file:///tmp/demo.mp3) ![Demo](/tmp/video.mp4) ![Spec](docs/arch.pdf) ![Remote](https://example.com/pic.webp)',
    );
    expect(tokens).toEqual([
      {
        kind: 'media',
        alt: 'Screen',
        src: './shots/ui.png',
        mediaKind: 'image',
        external: false,
        file: { path: './shots/ui.png', lineStart: undefined, lineEnd: undefined, isFileUrl: false },
      },
      { kind: 'text', text: ' ' },
      {
        kind: 'media',
        alt: 'Clip',
        src: 'file:///tmp/demo.mp3',
        mediaKind: 'audio',
        external: false,
        file: { path: '/tmp/demo.mp3', lineStart: undefined, lineEnd: undefined, isFileUrl: true },
      },
      { kind: 'text', text: ' ' },
      {
        kind: 'media',
        alt: 'Demo',
        src: '/tmp/video.mp4',
        mediaKind: 'video',
        external: false,
        file: { path: '/tmp/video.mp4', lineStart: undefined, lineEnd: undefined, isFileUrl: false },
      },
      { kind: 'text', text: ' ' },
      {
        kind: 'media',
        alt: 'Spec',
        src: 'docs/arch.pdf',
        mediaKind: 'pdf',
        external: false,
        file: { path: 'docs/arch.pdf', lineStart: undefined, lineEnd: undefined, isFileUrl: false },
      },
      { kind: 'text', text: ' ' },
      {
        kind: 'media',
        alt: 'Remote',
        src: 'https://example.com/pic.webp',
        mediaKind: 'image',
        external: true,
      },
    ]);
  });

  it('keeps inline code literal and neutralizes XSS schemes like javascript: and data:', () => {
    const tokens = parseInlineTokens(
      'Use `[not a link](file:///etc/passwd)` and [bad](javascript:alert(1)) and ![x](data:image/svg+xml,<svg/>)',
    );
    expect(tokens).toEqual([
      { kind: 'text', text: 'Use ' },
      { kind: 'code', text: '[not a link](file:///etc/passwd)' },
      {
        kind: 'text',
        text: ' and [bad](javascript:alert(1)) and ![x](data:image/svg+xml,<svg/>)',
      },
    ]);
  });

  it('supports angle-bracket destinations with spaces, balanced parens, and preserves line breaks', () => {
    const tokens = parseInlineTokens(
      '![Shot](<./my shots/img (1).png>)\nSee [file](src/foo(bar).ts:12)',
    );
    expect(tokens).toEqual([
      {
        kind: 'media',
        alt: 'Shot',
        src: './my shots/img (1).png',
        mediaKind: 'image',
        external: false,
        file: { path: './my shots/img (1).png', lineStart: undefined, lineEnd: undefined, isFileUrl: false },
      },
      { kind: 'text', text: '\nSee ' },
      {
        kind: 'link',
        label: 'file',
        href: 'src/foo(bar).ts:12',
        external: false,
        file: { path: 'src/foo(bar).ts', lineStart: 12, lineEnd: undefined, isFileUrl: false },
      },
    ]);
  });
});

describe('parseProseLines', () => {
  it('parses headings, quotes, bullets, blank gaps, and inline tokens', () => {
    const lines = parseProseLines('# Title\n\n> Quote with `code`\n- Bullet [a](src/a.ts:5)\nPlain *em*');
    expect(lines).toHaveLength(5);
    expect(lines[0]).toEqual({
      kind: 'heading',
      level: 1,
      tokens: [{ kind: 'text', text: 'Title' }],
    });
    expect(lines[1]).toEqual({ kind: 'blank' });
    expect(lines[2]).toEqual({
      kind: 'quote',
      tokens: [
        { kind: 'text', text: 'Quote with ' },
        { kind: 'code', text: 'code' },
      ],
    });
    expect(lines[3]).toEqual({
      kind: 'bullet',
      indent: 0,
      tokens: [
        { kind: 'text', text: 'Bullet ' },
        {
          kind: 'link',
          label: 'a',
          href: 'src/a.ts:5',
          external: false,
          file: { path: 'src/a.ts', lineStart: 5, lineEnd: undefined, isFileUrl: false },
        },
      ],
    });
    expect(lines[4]).toEqual({
      kind: 'paragraph',
      tokens: [
        { kind: 'text', text: 'Plain ' },
        { kind: 'em', text: 'em' },
      ],
    });
  });

  it('parses GFM tables with alignments, inline code pipes, escaped pipes, <br>, and inline formatting', () => {
    const md = [
      '| Feature | Status | Details |',
      '| :--- | :---: | ---: |',
      '| **Tables** | `a | b` | Line 1<br>Line 2 |',
      '| Pipes \\| Escaped | ~~old~~ | [doc](https://example.com) |',
    ].join('\n');
    const lines = parseProseLines(md);
    expect(lines).toHaveLength(1);
    const tbl = lines[0];
    expect(tbl.kind).toBe('table');
    if (tbl.kind === 'table') {
      expect(tbl.alignments).toEqual(['left', 'center', 'right']);
      expect(tbl.headers).toHaveLength(3);
      expect(tbl.rows).toHaveLength(2);
      expect(tbl.rows[0][0]).toEqual([{ kind: 'strong', text: 'Tables' }]);
      expect(tbl.rows[0][1]).toEqual([{ kind: 'code', text: 'a | b' }]);
      expect(tbl.rows[0][2]).toEqual([
        { kind: 'text', text: 'Line 1' },
        { kind: 'br' },
        { kind: 'text', text: 'Line 2' },
      ]);
      expect(tbl.rows[1][0]).toEqual([{ kind: 'text', text: 'Pipes | Escaped' }]);
      expect(tbl.rows[1][1]).toEqual([{ kind: 'del', text: 'old' }]);
      expect(tbl.rows[1][2]).toEqual([
        { kind: 'link', label: 'doc', href: 'https://example.com', external: true },
      ]);
    }
  });

  it('parses H1-H6, horizontal rules, ordered lists, task lists, and GitHub/Gemini callout alerts', () => {
    const md = [
      '#### Fourth Heading ##',
      '---',
      '1. First step',
      '  2) Nested step',
      '- [ ] Pending task',
      '- [x] Completed task',
      '> [!WARNING] Watch out',
      '> Second line with `flag`',
    ].join('\n');
    const lines = parseProseLines(md);
    expect(lines[0]).toEqual({
      kind: 'heading',
      level: 4,
      tokens: [{ kind: 'text', text: 'Fourth Heading' }],
    });
    expect(lines[1]).toEqual({ kind: 'hr' });
    expect(lines[2]).toEqual({
      kind: 'ordered',
      indent: 0,
      marker: '1.',
      tokens: [{ kind: 'text', text: 'First step' }],
    });
    expect(lines[3]).toEqual({
      kind: 'ordered',
      indent: 1,
      marker: '2.',
      tokens: [{ kind: 'text', text: 'Nested step' }],
    });
    expect(lines[4]).toEqual({
      kind: 'task',
      indent: 0,
      checked: false,
      tokens: [{ kind: 'text', text: 'Pending task' }],
    });
    expect(lines[5]).toEqual({
      kind: 'task',
      indent: 0,
      checked: true,
      tokens: [{ kind: 'text', text: 'Completed task' }],
    });
    expect(lines[6]).toEqual({
      kind: 'callout',
      callout: 'warning',
      lines: [
        [{ kind: 'text', text: 'Watch out' }],
        [
          { kind: 'text', text: 'Second line with ' },
          { kind: 'code', text: 'flag' },
        ],
      ],
    });
  });

  it('supports nested inline formatting, bold-italic, underscore emphasis without breaking snake_case, and multi-backtick code', () => {
    const tokens = parseInlineTokens(
      'Use foo_bar_baz with _italics_, __strong__, ***both***, **bold `code`**, and ``a `b` c``.',
    );
    expect(tokens).toEqual([
      { kind: 'text', text: 'Use foo_bar_baz with ' },
      { kind: 'em', text: 'italics' },
      { kind: 'text', text: ', ' },
      { kind: 'strong', text: 'strong' },
      { kind: 'text', text: ', ' },
      { kind: 'strong', text: 'both', children: [{ kind: 'em', text: 'both' }] },
      { kind: 'text', text: ', ' },
      {
        kind: 'strong',
        text: 'bold `code`',
        children: [
          { kind: 'text', text: 'bold ' },
          { kind: 'code', text: 'code' },
        ],
      },
      { kind: 'text', text: ', and ' },
      { kind: 'code', text: 'a `b` c' },
      { kind: 'text', text: '.' },
    ]);
  });
});
