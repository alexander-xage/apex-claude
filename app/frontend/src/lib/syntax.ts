import { splitHighlightSegments } from './search';

export type SyntaxTokenKind =
  | 'plain'
  | 'keyword'
  | 'string'
  | 'number'
  | 'comment'
  | 'function'
  | 'type'
  | 'operator'
  | 'property'
  | 'punct'
  | 'add'
  | 'del';

export interface SyntaxToken {
  kind: SyntaxTokenKind;
  text: string;
}

export interface HighlightedCodeSpan {
  kind: SyntaxTokenKind;
  text: string;
  match: boolean;
  matchIndex: number;
  active: boolean;
}

const PLAIN_LANGS = new Set(['', 'text', 'txt', 'plain', 'plaintext', 'raw']);

const C_LIKE_KEYWORDS = new Set([
  'as',
  'async',
  'await',
  'break',
  'case',
  'catch',
  'class',
  'const',
  'continue',
  'debugger',
  'default',
  'defer',
  'delete',
  'do',
  'else',
  'enum',
  'export',
  'extends',
  'fallthrough',
  'false',
  'finally',
  'fn',
  'for',
  'from',
  'func',
  'function',
  'go',
  'goto',
  'if',
  'impl',
  'implements',
  'import',
  'in',
  'instanceof',
  'interface',
  'let',
  'loop',
  'map',
  'match',
  'mod',
  'move',
  'mut',
  'namespace',
  'new',
  'nil',
  'null',
  'of',
  'package',
  'private',
  'protected',
  'pub',
  'public',
  'range',
  'readonly',
  'ref',
  'return',
  'select',
  'self',
  'Self',
  'static',
  'struct',
  'super',
  'switch',
  'this',
  'throw',
  'trait',
  'true',
  'try',
  'type',
  'typeof',
  'undefined',
  'unsafe',
  'use',
  'var',
  'void',
  'where',
  'while',
  'yield',
]);

const PYTHON_KEYWORDS = new Set([
  'False',
  'None',
  'True',
  'and',
  'as',
  'assert',
  'async',
  'await',
  'break',
  'class',
  'continue',
  'def',
  'del',
  'elif',
  'else',
  'except',
  'finally',
  'for',
  'from',
  'global',
  'if',
  'import',
  'in',
  'is',
  'lambda',
  'nonlocal',
  'not',
  'or',
  'pass',
  'raise',
  'return',
  'try',
  'while',
  'with',
  'yield',
]);

const SHELL_KEYWORDS = new Set([
  'case',
  'do',
  'done',
  'elif',
  'else',
  'esac',
  'export',
  'fi',
  'for',
  'function',
  'if',
  'in',
  'local',
  'readonly',
  'return',
  'select',
  'set',
  'shift',
  'then',
  'trap',
  'unset',
  'until',
  'while',
]);

const SQL_KEYWORDS = new Set([
  'select',
  'from',
  'where',
  'join',
  'inner',
  'left',
  'right',
  'outer',
  'full',
  'on',
  'as',
  'and',
  'or',
  'not',
  'in',
  'is',
  'null',
  'true',
  'false',
  'order',
  'by',
  'group',
  'having',
  'limit',
  'offset',
  'insert',
  'into',
  'values',
  'update',
  'set',
  'delete',
  'create',
  'table',
  'index',
  'view',
  'drop',
  'alter',
  'add',
  'column',
  'primary',
  'key',
  'foreign',
  'references',
  'unique',
  'distinct',
  'union',
  'all',
  'case',
  'when',
  'then',
  'else',
  'end',
  'with',
  'returning',
]);

const BUILTIN_TYPES = new Set([
  'any',
  'bool',
  'boolean',
  'byte',
  'char',
  'double',
  'error',
  'f32',
  'f64',
  'float',
  'float32',
  'float64',
  'i8',
  'i16',
  'i32',
  'i64',
  'i128',
  'int',
  'int8',
  'int16',
  'int32',
  'int64',
  'isize',
  'never',
  'number',
  'object',
  'rune',
  'str',
  'string',
  'symbol',
  'u8',
  'u16',
  'u32',
  'u64',
  'u128',
  'uint',
  'uint8',
  'uint16',
  'uint32',
  'uint64',
  'uintptr',
  'unknown',
  'usize',
  'void',
]);

function normalizeLang(raw: string): string {
  const lower = raw.trim().toLowerCase();
  switch (lower) {
    case 'typescript':
    case 'ts':
    case 'tsx':
    case 'mts':
    case 'cts':
      return 'ts';
    case 'javascript':
    case 'js':
    case 'jsx':
    case 'mjs':
    case 'cjs':
      return 'js';
    case 'golang':
    case 'go':
      return 'go';
    case 'python':
    case 'py':
    case 'py3':
      return 'py';
    case 'rust':
    case 'rs':
      return 'rs';
    case 'bash':
    case 'sh':
    case 'zsh':
    case 'shell':
    case 'console':
      return 'sh';
    case 'json':
    case 'jsonc':
    case 'json5':
      return 'json';
    case 'yaml':
    case 'yml':
    case 'toml':
      return 'yaml';
    case 'css':
    case 'scss':
    case 'less':
      return 'css';
    case 'html':
    case 'xml':
    case 'svg':
    case 'svelte':
    case 'vue':
      return 'html';
    case 'diff':
    case 'patch':
      return 'diff';
    case 'sql':
    case 'postgres':
    case 'postgresql':
    case 'sqlite':
    case 'mysql':
      return 'sql';
    case 'md':
    case 'markdown':
      return 'md';
    default:
      return lower;
  }
}

function pushToken(out: SyntaxToken[], kind: SyntaxTokenKind, text: string): void {
  if (!text) return;
  const last = out[out.length - 1];
  if (last && last.kind === kind) {
    last.text += text;
  } else {
    out.push({ kind, text });
  }
}

function tokenizeDiff(code: string): SyntaxToken[] {
  const out: SyntaxToken[] = [];
  const lines = code.split('\n');
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const nl = i < lines.length - 1 ? '\n' : '';
    if (line.startsWith('@@')) {
      pushToken(out, 'keyword', line + nl);
    } else if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('diff ')) {
      pushToken(out, 'comment', line + nl);
    } else if (line.startsWith('+')) {
      pushToken(out, 'add', line + nl);
    } else if (line.startsWith('-')) {
      pushToken(out, 'del', line + nl);
    } else {
      pushToken(out, 'plain', line + nl);
    }
  }
  return out;
}

function tokenizeJSON(code: string): SyntaxToken[] {
  const out: SyntaxToken[] = [];
  let i = 0;
  const n = code.length;
  while (i < n) {
    const ch = code[i];
    if (ch === '/' && code[i + 1] === '/') {
      const end = code.indexOf('\n', i);
      const sliceEnd = end === -1 ? n : end;
      pushToken(out, 'comment', code.slice(i, sliceEnd));
      i = sliceEnd;
      continue;
    }
    if (ch === '"') {
      let j = i + 1;
      while (j < n && code[j] !== '"') {
        if (code[j] === '\\') j++;
        j++;
      }
      if (j < n) j++;
      let k = j;
      while (k < n && (code[k] === ' ' || code[k] === '\t')) k++;
      const kind: SyntaxTokenKind = code[k] === ':' ? 'property' : 'string';
      pushToken(out, kind, code.slice(i, j));
      i = j;
      continue;
    }
    if ((ch >= '0' && ch <= '9') || (ch === '-' && code[i + 1] >= '0' && code[i + 1] <= '9')) {
      const m = /^-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'number', m[0]);
        i += m[0].length;
        continue;
      }
    }
    if (code.startsWith('true', i) || code.startsWith('false', i) || code.startsWith('null', i)) {
      const m = /^(?:true|false|null)\b/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'keyword', m[0]);
        i += m[0].length;
        continue;
      }
    }
    if ('{}[]:,'.includes(ch)) {
      pushToken(out, 'punct', ch);
      i++;
      continue;
    }
    pushToken(out, 'plain', ch);
    i++;
  }
  return out;
}

function tokenizeYAML(code: string): SyntaxToken[] {
  const out: SyntaxToken[] = [];
  const lines = code.split('\n');
  for (let idx = 0; idx < lines.length; idx++) {
    const line = lines[idx];
    const nl = idx < lines.length - 1 ? '\n' : '';
    const trimmed = line.trimStart();
    if (trimmed.startsWith('#')) {
      pushToken(out, 'comment', line + nl);
      continue;
    }
    const kv = /^(\s*(?:-\s+)?)([A-Za-z0-9_.-]+)(\s*[:=]\s*)(.*)$/.exec(line);
    if (kv) {
      pushToken(out, 'plain', kv[1]);
      pushToken(out, 'property', kv[2]);
      pushToken(out, 'punct', kv[3]);
      const val = kv[4];
      if (!val) {
        pushToken(out, 'plain', nl);
      } else if (/^(?:true|false|null|~)\b/i.test(val)) {
        pushToken(out, 'keyword', val + nl);
      } else if (/^-?\d+(?:\.\d+)?$/.test(val.trim())) {
        pushToken(out, 'number', val + nl);
      } else if (val.startsWith('"') || val.startsWith("'")) {
        pushToken(out, 'string', val + nl);
      } else {
        pushToken(out, 'string', val + nl);
      }
      continue;
    }
    pushToken(out, 'plain', line + nl);
  }
  return out;
}

function tokenizeHTML(code: string): SyntaxToken[] {
  const out: SyntaxToken[] = [];
  let i = 0;
  const n = code.length;
  while (i < n) {
    if (code.startsWith('<!--', i)) {
      const end = code.indexOf('-->', i + 4);
      const sliceEnd = end === -1 ? n : end + 3;
      pushToken(out, 'comment', code.slice(i, sliceEnd));
      i = sliceEnd;
      continue;
    }
    if (code[i] === '<') {
      const tagMatch = /^<\/?[A-Za-z][A-Za-z0-9:_-]*/.exec(code.slice(i));
      if (tagMatch) {
        pushToken(out, 'punct', tagMatch[0].startsWith('</') ? '</' : '<');
        const name = tagMatch[0].replace(/^<\/?/, '');
        pushToken(out, 'keyword', name);
        i += tagMatch[0].length;
        while (i < n && code[i] !== '>') {
          const ch = code[i];
          if (ch === '"' || ch === "'") {
            let j = i + 1;
            while (j < n && code[j] !== ch) j++;
            if (j < n) j++;
            pushToken(out, 'string', code.slice(i, j));
            i = j;
          } else if (/[A-Za-z_:@-]/.test(ch)) {
            const attr = /^[A-Za-z_:@-][A-Za-z0-9_.:@-]*/.exec(code.slice(i));
            if (attr) {
              pushToken(out, 'property', attr[0]);
              i += attr[0].length;
            } else {
              pushToken(out, 'plain', ch);
              i++;
            }
          } else if (ch === '=' || ch === '/') {
            pushToken(out, 'punct', ch);
            i++;
          } else {
            pushToken(out, 'plain', ch);
            i++;
          }
        }
        if (i < n && code[i] === '>') {
          pushToken(out, 'punct', '>');
          i++;
        }
        continue;
      }
    }
    pushToken(out, 'plain', code[i]);
    i++;
  }
  return out;
}

function tokenizeCSS(code: string): SyntaxToken[] {
  const out: SyntaxToken[] = [];
  let i = 0;
  const n = code.length;
  while (i < n) {
    const ch = code[i];
    if (ch === '/' && code[i + 1] === '*') {
      const end = code.indexOf('*/', i + 2);
      const sliceEnd = end === -1 ? n : end + 2;
      pushToken(out, 'comment', code.slice(i, sliceEnd));
      i = sliceEnd;
      continue;
    }
    if (ch === '"' || ch === "'") {
      let j = i + 1;
      while (j < n && code[j] !== ch) {
        if (code[j] === '\\') j++;
        j++;
      }
      if (j < n) j++;
      pushToken(out, 'string', code.slice(i, j));
      i = j;
      continue;
    }
    if (ch === '@') {
      const m = /^@[A-Za-z-]+/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'keyword', m[0]);
        i += m[0].length;
        continue;
      }
    }
    if (ch === '#') {
      const m = /^#[0-9a-fA-F]{3,8}\b/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'number', m[0]);
        i += m[0].length;
        continue;
      }
    }
    if (ch >= '0' && ch <= '9') {
      const m = /^\d+(?:\.\d+)?(?:px|rem|em|vh|vw|%|ms|s|deg|fr)?/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'number', m[0]);
        i += m[0].length;
        continue;
      }
    }
    if (ch === '-' && code[i + 1] === '-') {
      const m = /^--[A-Za-z0-9_-]+/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'property', m[0]);
        i += m[0].length;
        continue;
      }
    }
    if (/[A-Za-z]/.test(ch)) {
      const m = /^[A-Za-z][A-Za-z0-9_-]*/.exec(code.slice(i));
      if (m) {
        const next = code[i + m[0].length];
        if (next === '(') {
          pushToken(out, 'function', m[0]);
        } else if (next === ':') {
          pushToken(out, 'property', m[0]);
        } else {
          pushToken(out, 'plain', m[0]);
        }
        i += m[0].length;
        continue;
      }
    }
    if ('{}:;,()'.includes(ch)) {
      pushToken(out, 'punct', ch);
      i++;
      continue;
    }
    pushToken(out, 'plain', ch);
    i++;
  }
  return out;
}

function tokenizeGeneric(code: string, lang: string): SyntaxToken[] {
  const out: SyntaxToken[] = [];
  const isPython = lang === 'py';
  const isShell = lang === 'sh';
  const isSQL = lang === 'sql';
  const hashComments = isPython || isShell || lang === 'rb' || lang === 'ruby';
  const slashComments = !isPython && !isShell;
  const keywords = isPython
    ? PYTHON_KEYWORDS
    : isShell
      ? SHELL_KEYWORDS
      : isSQL
        ? SQL_KEYWORDS
        : C_LIKE_KEYWORDS;

  let i = 0;
  const n = code.length;
  while (i < n) {
    const ch = code[i];

    // Comments
    if (isSQL && ch === '-' && code[i + 1] === '-') {
      const end = code.indexOf('\n', i);
      const sliceEnd = end === -1 ? n : end;
      pushToken(out, 'comment', code.slice(i, sliceEnd));
      i = sliceEnd;
      continue;
    }
    if (slashComments && ch === '/' && code[i + 1] === '/') {
      const end = code.indexOf('\n', i);
      const sliceEnd = end === -1 ? n : end;
      pushToken(out, 'comment', code.slice(i, sliceEnd));
      i = sliceEnd;
      continue;
    }
    if (slashComments && ch === '/' && code[i + 1] === '*') {
      const end = code.indexOf('*/', i + 2);
      const sliceEnd = end === -1 ? n : end + 2;
      pushToken(out, 'comment', code.slice(i, sliceEnd));
      i = sliceEnd;
      continue;
    }
    if (hashComments && ch === '#') {
      const end = code.indexOf('\n', i);
      const sliceEnd = end === -1 ? n : end;
      pushToken(out, 'comment', code.slice(i, sliceEnd));
      i = sliceEnd;
      continue;
    }

    // Triple-quoted strings (Python)
    if (isPython && (code.startsWith('"""', i) || code.startsWith("'''", i))) {
      const delim = code.slice(i, i + 3);
      const end = code.indexOf(delim, i + 3);
      const sliceEnd = end === -1 ? n : end + 3;
      pushToken(out, 'string', code.slice(i, sliceEnd));
      i = sliceEnd;
      continue;
    }

    // Strings
    if (ch === '"' || ch === "'" || ch === '`') {
      let j = i + 1;
      while (j < n && code[j] !== ch) {
        if (code[j] === '\\' && ch !== '`') {
          j++;
        }
        j++;
      }
      if (j < n) j++;
      pushToken(out, 'string', code.slice(i, j));
      i = j;
      continue;
    }

    // Shell variables & flags
    if (isShell && ch === '$') {
      const m = /^\$(?:\{[^}]*\}|[A-Za-z_][A-Za-z0-9_]*|[0-9?*#@$!-])/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'property', m[0]);
        i += m[0].length;
        continue;
      }
    }
    if (isShell && ch === '-' && (i === 0 || /\s/.test(code[i - 1]))) {
      const m = /^--?[A-Za-z0-9][A-Za-z0-9_-]*/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'operator', m[0]);
        i += m[0].length;
        continue;
      }
    }

    // Decorators / annotations
    if (ch === '@' && /[A-Za-z_]/.test(code[i + 1] ?? '')) {
      const m = /^@[A-Za-z_][A-Za-z0-9_.]*/.exec(code.slice(i));
      if (m) {
        pushToken(out, 'function', m[0]);
        i += m[0].length;
        continue;
      }
    }

    // Numbers
    if (ch >= '0' && ch <= '9' && (i === 0 || !/[A-Za-z0-9_$]/.test(code[i - 1]))) {
      const m = /^(?:0[xX][0-9a-fA-F_]+|0[bB][01_]+|0[oO][0-7_]+|\d[\d_]*(?:\.[\d_]+)?(?:[eE][+-]?[\d_]+)?)/.exec(
        code.slice(i),
      );
      if (m) {
        pushToken(out, 'number', m[0]);
        i += m[0].length;
        continue;
      }
    }

    // Identifiers, keywords, types, functions
    if (/[A-Za-z_]/.test(ch)) {
      const m = /^[A-Za-z_][A-Za-z0-9_]*/.exec(code.slice(i));
      if (m) {
        const word = m[0];
        const nextChar = code[i + word.length];
        const keyCheck = isSQL ? word.toLowerCase() : word;
        if (keywords.has(keyCheck)) {
          pushToken(out, 'keyword', word);
        } else if (nextChar === '(') {
          pushToken(out, 'function', word);
        } else if (BUILTIN_TYPES.has(word) || (/^[A-Z][A-Za-z0-9_]*$/.test(word) && /[a-z]/.test(word))) {
          pushToken(out, 'type', word);
        } else if (i > 0 && code[i - 1] === '.') {
          pushToken(out, 'property', word);
        } else {
          pushToken(out, 'plain', word);
        }
        i += word.length;
        continue;
      }
    }

    // Operators & punctuation
    if ('+-*/%=!<>&|^~?:'.includes(ch)) {
      pushToken(out, 'operator', ch);
      i++;
      continue;
    }
    if ('{}[]();,.'.includes(ch)) {
      pushToken(out, 'punct', ch);
      i++;
      continue;
    }

    pushToken(out, 'plain', ch);
    i++;
  }
  return out;
}

/**
 * Tokenizes `code` into syntax-highlighted spans.
 * Guarantees that concatenating all token texts equals `code` byte-for-byte.
 */
export function highlightCode(code: string, lang: string): SyntaxToken[] {
  if (!code) {
    return [];
  }
  const norm = normalizeLang(lang);
  if (PLAIN_LANGS.has(norm)) {
    return [{ kind: 'plain', text: code }];
  }
  switch (norm) {
    case 'diff':
      return tokenizeDiff(code);
    case 'json':
      return tokenizeJSON(code);
    case 'yaml':
      return tokenizeYAML(code);
    case 'html':
      return tokenizeHTML(code);
    case 'css':
      return tokenizeCSS(code);
    default:
      return tokenizeGeneric(code, norm);
  }
}

/**
 * Merges syntax tokens with scrollback search-highlight spans so search matches
 * work accurately even across token boundaries while preserving syntax colors.
 */
export function highlightCodeWithSearch(
  code: string,
  lang: string,
  query: string,
  baseMatchIndex = 0,
  activeMatchIndex = -1,
): HighlightedCodeSpan[] {
  if (!code) {
    return [];
  }
  const tokens = highlightCode(code, lang);
  if (!query.trim()) {
    return tokens.map((t) => ({
      kind: t.kind,
      text: t.text,
      match: false,
      matchIndex: -1,
      active: false,
    }));
  }

  const searchSpans = splitHighlightSegments(code, query, baseMatchIndex, activeMatchIndex);
  const out: HighlightedCodeSpan[] = [];
  let ti = 0;
  let tOff = 0;
  let si = 0;
  let sOff = 0;

  while (ti < tokens.length && si < searchSpans.length) {
    const tok = tokens[ti];
    const sp = searchSpans[si];
    const tRem = tok.text.length - tOff;
    const sRem = sp.text.length - sOff;
    const take = Math.min(tRem, sRem);
    if (take > 0) {
      out.push({
        kind: tok.kind,
        text: tok.text.slice(tOff, tOff + take),
        match: sp.match,
        matchIndex: sp.matchIndex,
        active: sp.active,
      });
    }
    tOff += take;
    sOff += take;
    if (tOff >= tok.text.length) {
      ti++;
      tOff = 0;
    }
    if (sOff >= sp.text.length) {
      si++;
      sOff = 0;
    }
  }

  return out;
}
