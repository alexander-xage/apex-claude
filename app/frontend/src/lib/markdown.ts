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

interface FenceOpen {
  char: '`' | '~';
  length: number;
  lang: string;
}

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
