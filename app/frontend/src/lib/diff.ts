export type DiffLineKind = 'add' | 'del' | 'context' | 'hunk' | 'meta';

export interface ParsedDiffLine {
  kind: DiffLineKind;
  text: string;
  oldLine: number | null;
  newLine: number | null;
}

export interface ParsedDiffHunk {
  header: string;
  oldStart: number;
  oldCount: number;
  newStart: number;
  newCount: number;
  lines: ParsedDiffLine[];
}

export interface ParsedDiffFile {
  path: string;
  oldPath?: string;
  headers: string[];
  binary: boolean;
  additions: number;
  deletions: number;
  hunks: ParsedDiffHunk[];
}

const HUNK_HEADER_RE = /^@@\s+-(\d+)(?:,(\d+))?\s+\+(\d+)(?:,(\d+))?\s+@@(.*)$/;
const DIFF_GIT_RE = /^diff --git a\/(.+) b\/(.+)$/;

function stripDiffPrefix(raw: string): string {
  const trimmed = raw.trim();
  if (trimmed === '/dev/null') return '';
  if (trimmed.startsWith('a/') || trimmed.startsWith('b/')) {
    return trimmed.slice(2);
  }
  return trimmed;
}

/**
 * Parses a git unified diff into structured per-file hunks and line numbers.
 * Pure text parsing — never emits HTML.
 */
export function parseUnifiedDiff(diffText: string): ParsedDiffFile[] {
  if (!diffText || !diffText.trim()) {
    return [];
  }

  const normalized = diffText.replace(/\r\n/g, '\n');
  const rawLines = normalized.split('\n');
  if (rawLines.length > 0 && rawLines[rawLines.length - 1] === '') {
    rawLines.pop();
  }

  const files: ParsedDiffFile[] = [];
  let currentFile: ParsedDiffFile | null = null;
  let currentHunk: ParsedDiffHunk | null = null;
  let oldNum = 0;
  let newNum = 0;

  const ensureFile = (fallbackPath = 'diff'): ParsedDiffFile => {
    if (!currentFile) {
      currentFile = {
        path: fallbackPath,
        headers: [],
        binary: false,
        additions: 0,
        deletions: 0,
        hunks: [],
      };
      files.push(currentFile);
    }
    return currentFile;
  };

  for (const line of rawLines) {
    if (line.startsWith('diff --git ')) {
      const match = DIFF_GIT_RE.exec(line);
      const oldPath = match ? match[1] : undefined;
      const newPath = match ? match[2] : line.slice('diff --git '.length).trim();
      currentFile = {
        path: newPath || oldPath || 'unknown',
        oldPath: oldPath && oldPath !== newPath ? oldPath : undefined,
        headers: [line],
        binary: false,
        additions: 0,
        deletions: 0,
        hunks: [],
      };
      files.push(currentFile);
      currentHunk = null;
      continue;
    }

    if (currentHunk === null) {
      const hunkMatch = HUNK_HEADER_RE.exec(line);
      if (hunkMatch) {
        const file = ensureFile();
        oldNum = Number.parseInt(hunkMatch[1], 10);
        const oldCount = hunkMatch[2] !== undefined ? Number.parseInt(hunkMatch[2], 10) : 1;
        newNum = Number.parseInt(hunkMatch[3], 10);
        const newCount = hunkMatch[4] !== undefined ? Number.parseInt(hunkMatch[4], 10) : 1;
        currentHunk = {
          header: line,
          oldStart: oldNum,
          oldCount,
          newStart: newNum,
          newCount,
          lines: [],
        };
        file.hunks.push(currentHunk);
        continue;
      }

      const file = ensureFile();
      file.headers.push(line);

      if (line.startsWith('rename from ')) {
        file.oldPath = line.slice('rename from '.length).trim();
      } else if (line.startsWith('rename to ')) {
        file.path = line.slice('rename to '.length).trim();
      } else if (line.startsWith('--- ')) {
        const p = stripDiffPrefix(line.slice(4));
        if (p && !file.oldPath && file.path === 'diff') {
          file.path = p;
        }
      } else if (line.startsWith('+++ ')) {
        const p = stripDiffPrefix(line.slice(4));
        if (p) {
          file.path = p;
        }
      } else if (line.startsWith('Binary files ') || line === 'GIT binary patch') {
        file.binary = true;
      }
      continue;
    }

    // Inside a hunk: check if a new hunk header starts.
    const nextHunk = HUNK_HEADER_RE.exec(line);
    if (nextHunk) {
      const file = ensureFile();
      oldNum = Number.parseInt(nextHunk[1], 10);
      const oldCount = nextHunk[2] !== undefined ? Number.parseInt(nextHunk[2], 10) : 1;
      newNum = Number.parseInt(nextHunk[3], 10);
      const newCount = nextHunk[4] !== undefined ? Number.parseInt(nextHunk[4], 10) : 1;
      currentHunk = {
        header: line,
        oldStart: oldNum,
        oldCount,
        newStart: newNum,
        newCount,
        lines: [],
      };
      file.hunks.push(currentHunk);
      continue;
    }

    if (line.startsWith('+')) {
      currentHunk.lines.push({
        kind: 'add',
        text: line,
        oldLine: null,
        newLine: newNum,
      });
      newNum += 1;
      if (currentFile) currentFile.additions += 1;
    } else if (line.startsWith('-')) {
      currentHunk.lines.push({
        kind: 'del',
        text: line,
        oldLine: oldNum,
        newLine: null,
      });
      oldNum += 1;
      if (currentFile) currentFile.deletions += 1;
    } else if (line.startsWith('\\')) {
      currentHunk.lines.push({
        kind: 'meta',
        text: line,
        oldLine: null,
        newLine: null,
      });
    } else {
      currentHunk.lines.push({
        kind: 'context',
        text: line,
        oldLine: oldNum,
        newLine: newNum,
      });
      oldNum += 1;
      newNum += 1;
    }
  }

  return files;
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
}
