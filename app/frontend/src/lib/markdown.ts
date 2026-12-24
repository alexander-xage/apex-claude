export interface TextSegment {
  kind: 'text';
  text: string;
}

export interface CodeBlockSegment {
  kind: 'code';
  lang: string;
  code: string;
  closed: boolean;
}

export type MessageSegment = TextSegment | CodeBlockSegment;

export type MediaKind = 'image' | 'audio' | 'video' | 'pdf' | 'file';

export interface ParsedFileReference {
  /** Decoded file path without `#L...` or `:line` suffix. */
  path: string;
  /** Optional 1-based start line number. */
  lineStart?: number;
  /** Optional 1-based end line number (inclusive). */
  lineEnd?: number;
  /** True when parsed from a `file://` URL. */
  isFileUrl: boolean;
}

export type InlineToken =
  | { kind: 'text'; text: string }
  | { kind: 'code'; text: string }
  | { kind: 'strong'; text: string; children?: InlineToken[] }
  | { kind: 'em'; text: string; children?: InlineToken[] }
  | { kind: 'del'; text: string; children?: InlineToken[] }
  | { kind: 'br' }
  | {
      kind: 'link';
      label: string;
      href: string;
      external: boolean;
      file?: ParsedFileReference;
    }
  | {
      kind: 'media';
      alt: string;
      src: string;
      mediaKind: MediaKind;
      external: boolean;
      file?: ParsedFileReference;
    };

export type TableAlign = 'left' | 'center' | 'right' | null;

export type CalloutKind = 'note' | 'tip' | 'important' | 'warning' | 'caution';

export type ProseLine =
  | { kind: 'blank' }
  | { kind: 'hr' }
  | { kind: 'heading'; level: 1 | 2 | 3 | 4 | 5 | 6; tokens: InlineToken[] }
  | { kind: 'quote'; depth?: number; tokens: InlineToken[] }
  | { kind: 'callout'; callout: CalloutKind; lines: InlineToken[][] }
  | { kind: 'bullet'; indent: number; tokens: InlineToken[] }
  | { kind: 'ordered'; indent: number; marker: string; tokens: InlineToken[] }
  | { kind: 'task'; indent: number; checked: boolean; tokens: InlineToken[] }
  | { kind: 'table'; headers: InlineToken[][]; alignments: TableAlign[]; rows: InlineToken[][][] }
  | { kind: 'paragraph'; tokens: InlineToken[] };

interface FenceOpen {
  char: '`' | '~';
  length: number;
  lang: string;
}

const IMAGE_EXTENSIONS = new Set([
  'png',
  'jpg',
  'jpeg',
  'gif',
  'webp',
  'svg',
  'bmp',
  'ico',
  'avif',
  'heic',
  'heif',
  'tif',
  'tiff',
]);

const AUDIO_EXTENSIONS = new Set([
  'mp3',
  'wav',
  'm4a',
  'aac',
  'ogg',
  'opus',
  'flac',
  'weba',
]);

const VIDEO_EXTENSIONS = new Set(['mp4', 'webm', 'mov', 'm4v', 'ogv']);

function parseOpeningFence(line: string): FenceOpen | null {
  const match = /^ {0,3}(`{3,}|~{3,})([^\r\n]*)$/.exec(line);
  if (!match) {
    return null;
  }
  const marker = match[1];
  const char = marker[0] as '`' | '~';
  const info = match[2].trim();
  // CommonMark: backtick info strings cannot contain backticks.
  if (char === '`' && info.includes('`')) {
    return null;
  }
  const lang = info.split(/\s+/)[0] ?? '';
  return { char, length: marker.length, lang };
}

function isClosingFence(line: string, open: FenceOpen): boolean {
  const match = /^ {0,3}(`{3,}|~{3,})[ \t]*$/.exec(line);
  if (!match) {
    return false;
  }
  const marker = match[1];
  return marker[0] === open.char && marker.length >= open.length;
}

/**
 * Parses assistant message text into structured plain-text and fenced code segments.
 * Never produces HTML; handles unclosed fences gracefully while streaming.
 */
export function parseMessageSegments(text: string): MessageSegment[] {
  if (text.length === 0) {
    return [];
  }

  const normalized = text.replace(/\r\n/g, '\n');
  const lines = normalized.split('\n');
  const segments: MessageSegment[] = [];
  let textLines: string[] = [];
  let codeLines: string[] = [];
  let openFence: FenceOpen | null = null;

  const flushText = (): void => {
    if (textLines.length === 0) return;
    const joined = textLines.join('\n');
    textLines = [];
    if (joined.length > 0) {
      segments.push({ kind: 'text', text: joined });
    }
  };

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (!openFence) {
      const parsed = parseOpeningFence(line);
      if (parsed) {
        flushText();
        openFence = parsed;
        codeLines = [];
        continue;
      }
      textLines.push(line);
    } else {
      if (isClosingFence(line, openFence)) {
        segments.push({
          kind: 'code',
          lang: openFence.lang,
          code: codeLines.join('\n'),
          closed: true,
        });
        openFence = null;
        codeLines = [];
        continue;
      }
      codeLines.push(line);
    }
  }

  if (openFence) {
    segments.push({
      kind: 'code',
      lang: openFence.lang,
      code: codeLines.join('\n'),
      closed: false,
    });
  } else {
    flushText();
  }

  return segments;
}

/**
 * Returns true strictly for safe external `http://` or `https://` URLs.
 * Rejects `javascript:`, `data:`, `vbscript:`, etc.
 */
export function isExternalHttpUrl(raw: string): boolean {
  const trimmed = raw.trim();
  return /^https?:\/\/[^\s]+$/i.test(trimmed);
}

/**
 * Classifies a file path or URL into a media kind based on its file extension.
 */
export function classifyMediaKind(pathOrUrl: string): MediaKind {
  const cleaned = pathOrUrl.split(/[?#]/)[0] ?? '';
  const base = cleaned.split(/[\\/]/).pop() ?? '';
  const dot = base.lastIndexOf('.');
  if (dot <= 0 || dot === base.length - 1) {
    return 'file';
  }
  const ext = base.slice(dot + 1).toLowerCase();
  if (IMAGE_EXTENSIONS.has(ext)) return 'image';
  if (AUDIO_EXTENSIONS.has(ext)) return 'audio';
  if (VIDEO_EXTENSIONS.has(ext)) return 'video';
  if (ext === 'pdf') return 'pdf';
  return 'file';
}

function safeDecodeURIComponent(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

function normalizeLineRange(
  startRaw: string | undefined,
  endRaw: string | undefined,
): { lineStart?: number; lineEnd?: number } {
  if (!startRaw) return {};
  const start = Number.parseInt(startRaw, 10);
  if (!Number.isFinite(start) || start < 1) return {};
  if (!endRaw) {
    return { lineStart: start };
  }
  const end = Number.parseInt(endRaw, 10);
  if (!Number.isFinite(end) || end < 1) {
    return { lineStart: start };
  }
  if (end < start) {
    return { lineStart: end, lineEnd: start };
  }
  return end === start ? { lineStart: start } : { lineStart: start, lineEnd: end };
}

function stripLineSuffix(rawPath: string): {
  path: string;
  lineStart?: number;
  lineEnd?: number;
} {
  let path = rawPath;
  let lineStart: number | undefined;
  let lineEnd: number | undefined;

  // Check hash line range: #L10, #L10-L20, #L10-20
  const hashIdx = path.indexOf('#');
  if (hashIdx !== -1) {
    const fragment = path.slice(hashIdx + 1);
    const hashMatch = /^L(\d+)(?:-L?(\d+))?$/i.exec(fragment);
    if (hashMatch) {
      const range = normalizeLineRange(hashMatch[1], hashMatch[2]);
      lineStart = range.lineStart;
      lineEnd = range.lineEnd;
      path = path.slice(0, hashIdx);
    } else {
      // Strip non-line hash fragments from file paths cleanly.
      path = path.slice(0, hashIdx);
    }
  }

  // Strip query string if present on a file:// URL.
  const queryIdx = path.indexOf('?');
  if (queryIdx !== -1) {
    path = path.slice(0, queryIdx);
  }

  // Check colon line range if no hash range was found: path.ts:42:5 (line:col), path.ts:10-20, or path.ts:42
  if (lineStart === undefined) {
    const lineColMatch = /^(.*[^:\\/]):(\d+):(\d+)$/.exec(path);
    if (lineColMatch && !/^[A-Za-z]$/.test(lineColMatch[1])) {
      const range = normalizeLineRange(lineColMatch[2], undefined);
      if (range.lineStart !== undefined) {
        path = lineColMatch[1];
        lineStart = range.lineStart;
      }
    } else {
      const colonMatch = /^(.*[^:\\/]):(\d+)(?:-(\d+))?$/.exec(path);
      if (colonMatch) {
        const candidatePath = colonMatch[1];
        // Avoid mis-parsing a lone Windows drive prefix like "C:"
        if (!/^[A-Za-z]$/.test(candidatePath)) {
          const range = normalizeLineRange(colonMatch[2], colonMatch[3]);
          if (range.lineStart !== undefined) {
            path = candidatePath;
            lineStart = range.lineStart;
            lineEnd = range.lineEnd;
          }
        }
      }
    }
  }

  return { path, lineStart, lineEnd };
}

/**
 * Parses a local file href (`file:///...`, `/abs/path`, `./rel`, `../rel`, `~/path`,
 * Windows drive path, or bare workspace relative path like `src/foo.ts:42`).
 * Returns `null` for external URLs, dangerous schemes (`javascript:`, `data:`, etc.),
 * or non-file fragments.
 */
export function parseFileHref(rawHref: string): ParsedFileReference | null {
  const trimmed = rawHref.trim();
  if (!trimmed || trimmed.startsWith('#') || trimmed.startsWith('//')) {
    return null;
  }

  // Explicit file:// URL
  if (/^file:\/\//i.test(trimmed)) {
    let rest = trimmed.replace(/^file:\/\//i, '');
    // Strip optional "localhost" authority: file://localhost/Users/...
    if (/^localhost\//i.test(rest)) {
      rest = rest.slice('localhost'.length);
    }
    const stripped = stripLineSuffix(rest);
    let decoded = safeDecodeURIComponent(stripped.path);
    // Normalize Windows file:///C:/... -> C:/...
    if (/^\/[A-Za-z]:[\\/]/.test(decoded)) {
      decoded = decoded.slice(1);
    }
    if (!decoded) {
      return null;
    }
    return {
      path: decoded,
      lineStart: stripped.lineStart,
      lineEnd: stripped.lineEnd,
      isFileUrl: true,
    };
  }

  // Reject any URI scheme (http:, https:, javascript:, data:, mailto:, vbscript:, etc.)
  // unless it is a Windows drive path (C:\ or C:/) or a trailing :line suffix on a file path.
  const isWindowsDrive = /^[A-Za-z]:[\\/]/.test(trimmed);
  if (!isWindowsDrive) {
    const schemeMatch = /^([a-zA-Z][a-zA-Z0-9+.-]*):(.*)$/.exec(trimmed);
    if (schemeMatch) {
      const afterColon = schemeMatch[2];
      // Only allow if the entire suffix after ':' is a line/range (e.g. README.md:10 or Makefile:4)
      // AND the prefix before ':' looks like a file with a dot or slash (avoiding tel:12345).
      const beforeColon = schemeMatch[1];
      const looksLikeLineRange = /^\d+(?:-\d+)?(?::\d+)?$/.test(afterColon);
      const looksLikeFileName = beforeColon.includes('.') || beforeColon.includes('/');
      if (!looksLikeLineRange || !looksLikeFileName) {
        return null;
      }
    }
  }

  const stripped = stripLineSuffix(trimmed);
  const candidate = stripped.path.trim();
  if (!candidate) {
    return null;
  }

  // Classify recognized local path shapes:
  // 1. Absolute POSIX (/...), home (~/...), relative (./..., ../...), or Windows drive
  if (
    candidate.startsWith('/') ||
    candidate.startsWith('~/') ||
    candidate.startsWith('./') ||
    candidate.startsWith('../') ||
    isWindowsDrive
  ) {
    return {
      path: candidate,
      lineStart: stripped.lineStart,
      lineEnd: stripped.lineEnd,
      isFileUrl: false,
    };
  }

  // 2. Bare relative workspace path: must contain a path separator or a file extension
  //    (e.g. `src/foo.ts`, `README.md`, `app/main.go:42`, `.env`) and no raw whitespace.
  if (/\s/.test(candidate)) {
    return null;
  }
  const hasSlash = candidate.includes('/') || candidate.includes('\\');
  const hasDot = /(?:^|[\\/])\.[^.\\/]+$|[^\\/]\.[A-Za-z0-9_-]+$/.test(candidate);
  if (!hasSlash && !hasDot) {
    return null;
  }

  return {
    path: candidate,
    lineStart: stripped.lineStart,
    lineEnd: stripped.lineEnd,
    isFileUrl: false,
  };
}

/**
 * Resolves a local file path against an optional workspace `cwd` and normalizes `.` / `..`.
 */
export function resolveLocalFilePath(filePath: string, cwd?: string): string {
  const cleanFile = filePath.trim();
  if (!cleanFile) return '';

  // Keep home-relative paths intact (just normalize trailing segments after ~/).
  if (cleanFile.startsWith('~/')) {
    return `~/${normalizePosixSegments(cleanFile.slice(2), false)}`;
  }

  // Windows drive absolute path
  const winDrive = /^([A-Za-z]:)[\\/](.*)$/.exec(cleanFile);
  if (winDrive) {
    const rest = winDrive[2].replace(/\\/g, '/');
    return `${winDrive[1]}/${normalizePosixSegments(rest, false)}`;
  }

  // POSIX absolute path
  if (cleanFile.startsWith('/')) {
    return `/${normalizePosixSegments(cleanFile.slice(1), false)}`;
  }

  // Relative path: join with cwd if provided.
  const cleanCwd = (cwd ?? '').trim().replace(/[\\/]+$/, '');
  if (!cleanCwd) {
    return normalizePosixSegments(cleanFile.replace(/\\/g, '/'), true);
  }

  const cwdWin = /^([A-Za-z]:)[\\/](.*)$/.exec(cleanCwd);
  if (cwdWin) {
    const combined = `${cwdWin[2].replace(/\\/g, '/')}/${cleanFile.replace(/\\/g, '/')}`;
    return `${cwdWin[1]}/${normalizePosixSegments(combined, false)}`;
  }

  if (cleanCwd.startsWith('/')) {
    const combined = `${cleanCwd.slice(1)}/${cleanFile.replace(/\\/g, '/')}`;
    return `/${normalizePosixSegments(combined, false)}`;
  }

  const combined = `${cleanCwd.replace(/\\/g, '/')}/${cleanFile.replace(/\\/g, '/')}`;
  return normalizePosixSegments(combined, true);
}

function normalizePosixSegments(path: string, allowLeadingParent: boolean): string {
  const parts = path.split('/');
  const out: string[] = [];
  for (const part of parts) {
    if (!part || part === '.') continue;
    if (part === '..') {
      if (out.length > 0 && out[out.length - 1] !== '..') {
        out.pop();
      } else if (allowLeadingParent) {
        out.push('..');
      }
      continue;
    }
    out.push(part);
  }
  return out.join('/');
}

/**
 * Formats a compact line range label such as `L10` or `L10-L20`.
 */
export function formatLineRange(lineStart?: number, lineEnd?: number): string {
  if (!lineStart || lineStart < 1) return '';
  if (lineEnd && lineEnd > lineStart) {
    return `L${lineStart}-L${lineEnd}`;
  }
  return `L${lineStart}`;
}

/**
 * Extracts a short display basename from a file path.
 */
export function filePathBasename(filePath: string): string {
  const trimmed = filePath.replace(/[\\/]+$/, '');
  const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  return idx >= 0 ? trimmed.slice(idx + 1) || trimmed : trimmed;
}

interface ParsedBracketDest {
  text: string;
  dest: string;
  nextIndex: number;
}

/**
 * Parses `[text](dest)` starting at `openBracketIdx` (where `input[openBracketIdx] === '['`).
 * Supports angle-bracket destinations `<path with spaces>` and balanced parentheses.
 * Never crosses newlines.
 */
function parseMarkdownLinkAt(input: string, openBracketIdx: number): ParsedBracketDest | null {
  if (input[openBracketIdx] !== '[') return null;

  // Find matching ']' (allow single-level nested brackets inside label, no newline).
  let depth = 0;
  let closeBracket = -1;
  for (let i = openBracketIdx; i < input.length; i++) {
    const ch = input[i];
    if (ch === '\n' || ch === '\r') return null;
    if (ch === '\\' && i + 1 < input.length) {
      i++;
      continue;
    }
    if (ch === '[') {
      depth++;
    } else if (ch === ']') {
      depth--;
      if (depth === 0) {
        closeBracket = i;
        break;
      }
    }
  }
  if (closeBracket === -1 || input[closeBracket + 1] !== '(') {
    return null;
  }

  const labelText = input.slice(openBracketIdx + 1, closeBracket);
  let pos = closeBracket + 2;

  // Skip leading spaces inside (...)
  while (pos < input.length && (input[pos] === ' ' || input[pos] === '\t')) {
    pos++;
  }
  if (pos >= input.length || input[pos] === '\n' || input[pos] === '\r') {
    return null;
  }

  let dest = '';
  if (input[pos] === '<') {
    const closeAngle = input.indexOf('>', pos + 1);
    if (closeAngle === -1) return null;
    const inner = input.slice(pos + 1, closeAngle);
    if (inner.includes('\n') || inner.includes('\r')) return null;
    dest = inner.trim();
    pos = closeAngle + 1;
    while (pos < input.length && (input[pos] === ' ' || input[pos] === '\t')) {
      pos++;
    }
    if (input[pos] !== ')') {
      // Optional title after angle-bracket destination
      const closeParen = findClosingParenOnLine(input, pos);
      if (closeParen === -1) return null;
      pos = closeParen;
    }
    return { text: labelText, dest, nextIndex: pos + 1 };
  }

  // Standard destination with balanced parentheses and optional title.
  let parenDepth = 0;
  let destEnd = -1;
  let closeParen = -1;
  for (let i = pos; i < input.length; i++) {
    const ch = input[i];
    if (ch === '\n' || ch === '\r') return null;
    if (ch === '\\' && i + 1 < input.length) {
      i++;
      continue;
    }
    if (ch === '(') {
      parenDepth++;
    } else if (ch === ')') {
      if (parenDepth === 0) {
        if (destEnd === -1) destEnd = i;
        closeParen = i;
        break;
      }
      parenDepth--;
    } else if ((ch === ' ' || ch === '\t') && parenDepth === 0 && destEnd === -1) {
      destEnd = i;
    }
  }
  if (closeParen === -1) {
    return null;
  }

  dest = input.slice(pos, destEnd === -1 ? closeParen : destEnd).trim();
  if (!dest) {
    return null;
  }
  return { text: labelText, dest, nextIndex: closeParen + 1 };
}

function findClosingParenOnLine(input: string, start: number): number {
  let quote: '"' | "'" | null = null;
  for (let i = start; i < input.length; i++) {
    const ch = input[i];
    if (ch === '\n' || ch === '\r') return -1;
    if (quote) {
      if (ch === '\\' && i + 1 < input.length) {
        i++;
        continue;
      }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (ch === ')') {
      return i;
    }
  }
  return -1;
}

function isUrlBoundaryBefore(input: string, index: number): boolean {
  if (index <= 0) return true;
  const prev = input[index - 1];
  return /[\s(\[<'"`:,;]/.test(prev);
}

/**
 * Consumes a bare URL starting at `start` (e.g. `file:///...` or `https://...`)
 * and trims unbalanced trailing sentence punctuation.
 */
function consumeBareUrl(input: string, start: number): { url: string; nextIndex: number } | null {
  let end = start;
  while (end < input.length) {
    const ch = input[end];
    if (/[\s<>"'`]/.test(ch)) {
      break;
    }
    end++;
  }
  let url = input.slice(start, end);
  // Trim trailing punctuation that commonly terminates a sentence in prose.
  while (url.length > 0) {
    const last = url[url.length - 1];
    if (last === '.' || last === ',' || last === ';' || last === '!' || last === '?') {
      url = url.slice(0, -1);
      continue;
    }
    if (last === ')') {
      const opens = (url.match(/\(/g) ?? []).length;
      const closes = (url.match(/\)/g) ?? []).length;
      if (closes > opens) {
        url = url.slice(0, -1);
        continue;
      }
    }
    if (last === ']') {
      const opens = (url.match(/\[/g) ?? []).length;
      const closes = (url.match(/\]/g) ?? []).length;
      if (closes > opens) {
        url = url.slice(0, -1);
        continue;
      }
    }
    break;
  }
  if (!url) return null;
  return { url, nextIndex: start + url.length };
}

const MAX_INLINE_DEPTH = 4;

function isWordChar(ch: string | undefined): boolean {
  return Boolean(ch && /[A-Za-z0-9_]/.test(ch));
}

function makeNestedFormattedToken(
  kind: 'strong' | 'em' | 'del',
  inner: string,
  depth: number,
): InlineToken {
  if (depth < MAX_INLINE_DEPTH) {
    const children = parseInlineTokens(inner, depth + 1);
    if (!(children.length === 1 && children[0].kind === 'text' && children[0].text === inner)) {
      return { kind, text: inner, children };
    }
  }
  return { kind, text: inner };
}

function findMatchingDelimOnLine(
  input: string,
  from: number,
  delim: string,
  requireWordBoundaryAfter: boolean,
): number {
  const len = delim.length;
  for (let j = from; j + len <= input.length; j++) {
    const ch = input[j];
    if (ch === '\n' || ch === '\r') return -1;
    if (ch === '\\' && j + 1 < input.length) {
      j++;
      continue;
    }
    if (ch === '`') {
      // Skip inline code spans so delimiters inside code don't prematurely close formatting.
      let ticks = 1;
      while (input[j + ticks] === '`') ticks++;
      const closeTick = findClosingBackticksOnLine(input, j + ticks, ticks);
      if (closeTick !== -1) {
        j = closeTick + ticks - 1;
        continue;
      }
    }
    if (input.slice(j, j + len) === delim) {
      // For single-char * or _, don't match doubled ** or __ inside.
      if (len === 1 && input[j + 1] === delim) {
        j++;
        continue;
      }
      if (j > from && !/\s/.test(input[j - 1])) {
        if (!requireWordBoundaryAfter || !isWordChar(input[j + len])) {
          return j;
        }
      }
    }
  }
  return -1;
}

function findClosingBackticksOnLine(input: string, from: number, count: number): number {
  let j = from;
  while (j < input.length) {
    if (input[j] === '\n' || input[j] === '\r') return -1;
    if (input[j] === '`') {
      let run = 1;
      while (input[j + run] === '`') run++;
      if (run === count) {
        return j;
      }
      j += run;
      continue;
    }
    j++;
  }
  return -1;
}

/**
 * Parses a text string into pure, XSS-safe inline tokens:
 * - inline media: `![alt](src)`
 * - markdown links: `[label](href)` (local file links with optional line ranges, or safe external `https?://` links)
 * - bare `file:///...` and `https?://...` URLs
 * - inline code `` `code` `` / `` ``code`` ``, bold+italic `***text***`/`___text___`,
 *   bold `**text**`/`__text__`, italic `*text*`/`_text_`, strikethrough `~~text~~`,
 *   escaped markdown punctuation, explicit `<br>` breaks, and plain text.
 *
 * Produces zero HTML. Unrecognized or unsafe link schemes (e.g. `javascript:`, `data:`)
 * remain inert plain text.
 */
export function parseInlineTokens(input: string, depth = 0): InlineToken[] {
  if (!input) {
    return [];
  }

  const tokens: InlineToken[] = [];
  let textBuf = '';
  let i = 0;

  const flushText = (): void => {
    if (textBuf.length > 0) {
      const last = tokens[tokens.length - 1];
      if (last && last.kind === 'text') {
        last.text += textBuf;
      } else {
        tokens.push({ kind: 'text', text: textBuf });
      }
      textBuf = '';
    }
  };

  while (i < input.length) {
    const ch = input[i];

    // 0. Backslash escape for markdown punctuation
    if (ch === '\\' && i + 1 < input.length && /[*_`~|[\]\\]/.test(input[i + 1])) {
      textBuf += input[i + 1];
      i += 2;
      continue;
    }

    // 1. Inline code: `code` or ``code with `tick` ``
    if (ch === '`') {
      let ticks = 1;
      while (input[i + ticks] === '`') ticks++;
      const end = findClosingBackticksOnLine(input, i + ticks, ticks);
      if (end > i + ticks) {
        let inner = input.slice(i + ticks, end);
        // CommonMark: strip one leading and one trailing space when symmetric and not all spaces.
        if (
          inner.length >= 2 &&
          inner.startsWith(' ') &&
          inner.endsWith(' ') &&
          inner.trim().length > 0
        ) {
          inner = inner.slice(1, -1);
        }
        flushText();
        tokens.push({ kind: 'code', text: inner });
        i = end + ticks;
        continue;
      }
    }

    // 1b. Safe literal line break tag `<br>`, `<br/>`, `<br />` (commonly used in GFM tables)
    if (ch === '<') {
      const brMatch = /^<br\s*\/?>/i.exec(input.slice(i));
      if (brMatch) {
        flushText();
        tokens.push({ kind: 'br' });
        i += brMatch[0].length;
        continue;
      }
    }

    // 2. Inline media: ![alt](src)
    if (ch === '!' && input[i + 1] === '[') {
      const parsed = parseMarkdownLinkAt(input, i + 1);
      if (parsed) {
        if (isExternalHttpUrl(parsed.dest)) {
          flushText();
          tokens.push({
            kind: 'media',
            alt: parsed.text,
            src: parsed.dest,
            mediaKind: classifyMediaKind(parsed.dest),
            external: true,
          });
          i = parsed.nextIndex;
          continue;
        }
        const fileRef = parseFileHref(parsed.dest);
        if (fileRef) {
          flushText();
          tokens.push({
            kind: 'media',
            alt: parsed.text,
            src: parsed.dest,
            mediaKind: classifyMediaKind(fileRef.path),
            external: false,
            file: fileRef,
          });
          i = parsed.nextIndex;
          continue;
        }
      }
    }

    // 3. Markdown link: [label](href)
    if (ch === '[') {
      const parsed = parseMarkdownLinkAt(input, i);
      if (parsed && parsed.text.length > 0) {
        if (isExternalHttpUrl(parsed.dest)) {
          flushText();
          tokens.push({
            kind: 'link',
            label: parsed.text,
            href: parsed.dest,
            external: true,
          });
          i = parsed.nextIndex;
          continue;
        }
        const fileRef = parseFileHref(parsed.dest);
        if (fileRef) {
          flushText();
          tokens.push({
            kind: 'link',
            label: parsed.text,
            href: parsed.dest,
            external: false,
            file: fileRef,
          });
          i = parsed.nextIndex;
          continue;
        }
      }
    }

    // 4. Bare file:// URLs
    if (
      (ch === 'f' || ch === 'F') &&
      input.slice(i, i + 7).toLowerCase() === 'file://' &&
      isUrlBoundaryBefore(input, i)
    ) {
      const consumed = consumeBareUrl(input, i);
      if (consumed) {
        const fileRef = parseFileHref(consumed.url);
        if (fileRef) {
          flushText();
          tokens.push({
            kind: 'link',
            label: filePathBasename(fileRef.path),
            href: consumed.url,
            external: false,
            file: fileRef,
          });
          i = consumed.nextIndex;
          continue;
        }
      }
    }

    // 5. Bare http:// or https:// URLs
    if (
      (ch === 'h' || ch === 'H') &&
      (input.slice(i, i + 8).toLowerCase() === 'https://' ||
        input.slice(i, i + 7).toLowerCase() === 'http://') &&
      isUrlBoundaryBefore(input, i)
    ) {
      const consumed = consumeBareUrl(input, i);
      if (consumed && isExternalHttpUrl(consumed.url)) {
        flushText();
        tokens.push({
          kind: 'link',
          label: consumed.url,
          href: consumed.url,
          external: true,
        });
        i = consumed.nextIndex;
        continue;
      }
    }

    // 6a. Bold + Italic: ***text*** or word-bounded ___text___
    if (
      (ch === '*' && input[i + 1] === '*' && input[i + 2] === '*') ||
      (ch === '_' && input[i + 1] === '_' && input[i + 2] === '_' && !isWordChar(input[i - 1]))
    ) {
      const delim = ch === '*' ? '***' : '___';
      const nextCh = input[i + 3];
      if (nextCh && !/\s/.test(nextCh)) {
        const end = findMatchingDelimOnLine(input, i + 3, delim, ch === '_');
        if (end > i + 3) {
          const inner = input.slice(i + 3, end);
          if (inner.trim().length > 0) {
            flushText();
            tokens.push({
              kind: 'strong',
              text: inner,
              children: [makeNestedFormattedToken('em', inner, depth + 1)],
            });
            i = end + 3;
            continue;
          }
        }
      }
    }

    // 6b. Bold: **text** or word-bounded __text__
    if (
      (ch === '*' && input[i + 1] === '*') ||
      (ch === '_' && input[i + 1] === '_' && !isWordChar(input[i - 1]))
    ) {
      const delim = ch === '*' ? '**' : '__';
      const nextCh = input[i + 2];
      if (nextCh && !/\s/.test(nextCh)) {
        const end = findMatchingDelimOnLine(input, i + 2, delim, ch === '_');
        if (end > i + 2) {
          const inner = input.slice(i + 2, end);
          if (inner.trim().length > 0) {
            flushText();
            tokens.push(makeNestedFormattedToken('strong', inner, depth));
            i = end + 2;
            continue;
          }
        }
      }
    }

    // 6c. Strikethrough: ~~text~~
    if (ch === '~' && input[i + 1] === '~' && input[i + 2] && !/\s/.test(input[i + 2])) {
      const end = findMatchingDelimOnLine(input, i + 2, '~~', false);
      if (end > i + 2) {
        const inner = input.slice(i + 2, end);
        if (inner.trim().length > 0) {
          flushText();
          tokens.push(makeNestedFormattedToken('del', inner, depth));
          i = end + 2;
          continue;
        }
      }
    }

    // 7. Italic: *text* or word-bounded _text_ (never splitting snake_case identifiers)
    if (
      (ch === '*' && input[i + 1] !== '*' && input[i + 1] && !/\s/.test(input[i + 1])) ||
      (ch === '_' &&
        input[i + 1] !== '_' &&
        input[i + 1] &&
        !/\s/.test(input[i + 1]) &&
        !isWordChar(input[i - 1]))
    ) {
      const end = findMatchingDelimOnLine(input, i + 1, ch, ch === '_');
      if (end > i + 1) {
        const inner = input.slice(i + 1, end);
        flushText();
        tokens.push(makeNestedFormattedToken('em', inner, depth));
        i = end + 1;
        continue;
      }
    }

    textBuf += ch;
    i++;
  }

  flushText();
  return tokens;
}

/**
 * Splits a GFM pipe-table row into trimmed raw cell strings.
 * Respects escaped pipes (`\|`) and pipes inside inline backtick code spans (`` `a | b` ``).
 * Returns `null` if the line does not contain at least one unescaped pipe outside code spans.
 */
function splitTableRow(line: string): string[] | null {
  const trimmed = line.trim();
  if (!trimmed) return null;

  const cells: string[] = [];
  let current = '';
  let hasPipe = false;
  let i = 0;

  // Strip optional leading pipe.
  let start = 0;
  let end = trimmed.length;
  if (trimmed[0] === '|') {
    hasPipe = true;
    start = 1;
  }
  // Strip optional trailing unescaped pipe.
  if (end > start && trimmed[end - 1] === '|') {
    let slashes = 0;
    for (let k = end - 2; k >= start && trimmed[k] === '\\'; k--) {
      slashes++;
    }
    if (slashes % 2 === 0) {
      hasPipe = true;
      end--;
    }
  }

  i = start;
  while (i < end) {
    const ch = trimmed[i];
    if (ch === '\\' && i + 1 < end && trimmed[i + 1] === '|') {
      current += '|';
      i += 2;
      continue;
    }
    if (ch === '`') {
      let ticks = 1;
      while (i + ticks < end && trimmed[i + ticks] === '`') ticks++;
      const closeTick = findClosingBackticksOnLine(trimmed.slice(0, end), i + ticks, ticks);
      if (closeTick !== -1) {
        current += trimmed.slice(i, closeTick + ticks);
        i = closeTick + ticks;
        continue;
      }
      current += trimmed.slice(i, i + ticks);
      i += ticks;
      continue;
    }
    if (ch === '|') {
      hasPipe = true;
      cells.push(current.trim());
      current = '';
      i++;
      continue;
    }
    current += ch;
    i++;
  }
  if (!hasPipe) return null;
  cells.push(current.trim());
  return cells;
}

function parseTableAlignments(line: string): TableAlign[] | null {
  const raw = splitTableRow(line);
  if (!raw || raw.length === 0) return null;
  const aligns: TableAlign[] = [];
  for (const cell of raw) {
    if (!/^:?-{1,}:?$/.test(cell)) {
      return null;
    }
    const left = cell.startsWith(':');
    const right = cell.endsWith(':');
    if (left && right) aligns.push('center');
    else if (right) aligns.push('right');
    else if (left) aligns.push('left');
    else aligns.push(null);
  }
  return aligns;
}

function isHorizontalRule(line: string): boolean {
  return /^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$/.test(line);
}

function isNonTableBlockStarter(line: string): boolean {
  return (
    /^ {0,3}#{1,6}\s+/.test(line) ||
    /^ {0,3}>/.test(line) ||
    isHorizontalRule(line) ||
    /^\s*[-*+•]\s+/.test(line) ||
    /^\s*\d{1,9}[.)]\s+/.test(line)
  );
}

/**
 * Parses a prose text segment into structured GFM editorial blocks (headings H1–H6,
 * tables, callout alerts, quotes, task lists, ordered/unordered lists, horizontal rules,
 * paragraphs, blank gaps) with inline tokens for each text run.
 */
export function parseProseLines(text: string): ProseLine[] {
  const rawLines = text.replace(/\r\n/g, '\n').split('\n');
  let start = 0;
  let end = rawLines.length;
  while (start < end && rawLines[start].trim() === '') start++;
  while (end > start && rawLines[end - 1].trim() === '') end--;
  const out: ProseLine[] = [];

  for (let i = start; i < end; i++) {
    const line = rawLines[i];
    if (line.trim() === '') {
      if (out.length > 0 && out[out.length - 1].kind !== 'blank') {
        out.push({ kind: 'blank' });
      }
      continue;
    }

    // 1. GFM pipe table: header row + delimiter row + 0..N body rows
    if (i + 1 < end && !isNonTableBlockStarter(line)) {
      const alignments = parseTableAlignments(rawLines[i + 1]);
      if (alignments) {
        const headerRaw = splitTableRow(line);
        if (headerRaw && headerRaw.length === alignments.length) {
          const headers = headerRaw.map((cell) => parseInlineTokens(cell));
          const rows: InlineToken[][][] = [];
          let j = i + 2;
          while (j < end) {
            const rowLine = rawLines[j];
            if (rowLine.trim() === '' || isNonTableBlockStarter(rowLine)) {
              break;
            }
            const rawCells = splitTableRow(rowLine);
            if (!rawCells) {
              break;
            }
            const normalized: InlineToken[][] = [];
            for (let c = 0; c < alignments.length; c++) {
              const cellText = c < rawCells.length ? rawCells[c] : '';
              normalized.push(parseInlineTokens(cellText));
            }
            rows.push(normalized);
            j++;
          }
          out.push({ kind: 'table', headers, alignments, rows });
          i = j - 1;
          continue;
        }
      }
    }

    // 2. Headings H1–H6 (with optional CommonMark closing hashes)
    const heading = /^ {0,3}(#{1,6})\s+(.+?)(?:\s+#+\s*)?$/.exec(line);
    if (heading) {
      out.push({
        kind: 'heading',
        level: heading[1].length as 1 | 2 | 3 | 4 | 5 | 6,
        tokens: parseInlineTokens(heading[2]),
      });
      continue;
    }

    // 3. Horizontal rule (---, ***, ___)
    if (isHorizontalRule(line)) {
      out.push({ kind: 'hr' });
      continue;
    }

    // 4. GitHub / Gemini callout alert: > [!NOTE|TIP|IMPORTANT|WARNING|CAUTION]
    const calloutMatch = /^ {0,3}>\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*(.*)$/i.exec(line);
    if (calloutMatch) {
      const callout = calloutMatch[1].toLowerCase() as CalloutKind;
      const bodyLines: InlineToken[][] = [];
      const firstInline = calloutMatch[2].trim();
      if (firstInline) {
        bodyLines.push(parseInlineTokens(firstInline));
      }
      let j = i + 1;
      while (j < end) {
        const qLine = /^ {0,3}>\s?(.*)$/.exec(rawLines[j]);
        if (!qLine) break;
        const body = qLine[1];
        if (body.trim() !== '' || bodyLines.length > 0) {
          bodyLines.push(parseInlineTokens(body));
        }
        j++;
      }
      out.push({ kind: 'callout', callout, lines: bodyLines });
      i = j - 1;
      continue;
    }

    // 5. Blockquotes (> or nested >>)
    const quote = /^ {0,3}((?:>\s*)+)(.*)$/.exec(line);
    if (quote) {
      const depth = (quote[1].match(/>/g) ?? []).length;
      out.push({
        kind: 'quote',
        ...(depth > 1 ? { depth: Math.min(4, depth) } : {}),
        tokens: parseInlineTokens(quote[2]),
      });
      continue;
    }

    // 6. GFM Task list (- [ ] / - [x])
    const task = /^(\s*)[-*+•]\s+\[([ xX])\]\s+(.*)$/.exec(line);
    if (task) {
      out.push({
        kind: 'task',
        indent: Math.min(5, Math.floor(task[1].length / 2)),
        checked: task[2].toLowerCase() === 'x',
        tokens: parseInlineTokens(task[3]),
      });
      continue;
    }

    // 7. Ordered list (1. item / 2) item)
    const ordered = /^(\s*)(\d{1,9})[.)]\s+(.+)$/.exec(line);
    if (ordered) {
      out.push({
        kind: 'ordered',
        indent: Math.min(5, Math.floor(ordered[1].length / 2)),
        marker: `${ordered[2]}.`,
        tokens: parseInlineTokens(ordered[3]),
      });
      continue;
    }

    // 8. Unordered bullet list (- / * / + / •)
    const bullet = /^(\s*)[-*+•]\s+(.+)$/.exec(line);
    if (bullet) {
      out.push({
        kind: 'bullet',
        indent: Math.min(5, Math.floor(bullet[1].length / 2)),
        tokens: parseInlineTokens(bullet[2]),
      });
      continue;
    }

    out.push({ kind: 'paragraph', tokens: parseInlineTokens(line) });
  }
  return out;
}
