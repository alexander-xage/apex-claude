import { describe, expect, it } from 'vitest';
import { highlightCode, highlightCodeWithSearch } from './syntax';

describe('syntax highlighter', () => {
  it('preserves exact source text across all languages', () => {
    const samples: [string, string][] = [
      ['ts', `// comment\nexport const count: number = 42;\nfunction greet(name: string) { return \`hi \${name}\`; }`],
      ['go', `package main\n/* block */\nfunc main() { fmt.Println("hello", 0x1f) }`],
      ['py', `# py\n@decorator\ndef run(x: int) -> bool:\n    s = """multi\nline"""\n    return True`],
      ['json', `{"theme": "midnight-black", "fontSize": 13, "enabled": true}`],
      ['diff', `diff --git a/a.ts b/a.ts\n@@ -1,2 +1,2 @@\n-old\n+new\n ctx`],
      ['sh', `# run\nexport FOO="bar"\necho $FOO --verbose`],
      ['css', `:root { --bg: #000000; padding: 12px; }`],
      ['html', `<!-- hi --><div class="box">ok</div>`],
      ['yaml', `# cfg\ntheme: midnight-black\nenabled: true\nsize: 13`],
      ['text', `plain text without highlighting`],
    ];

    for (const [lang, code] of samples) {
      const tokens = highlightCode(code, lang);
      expect(tokens.map((t) => t.text).join('')).toBe(code);
    }
  });

  it('classifies TypeScript keywords, types, strings, numbers, comments, and functions', () => {
    const tokens = highlightCode(`// hi\nconst x: number = foo("bar", 123);`, 'ts');
    expect(tokens.some((t) => t.kind === 'comment' && t.text === '// hi')).toBe(true);
    expect(tokens.some((t) => t.kind === 'keyword' && t.text === 'const')).toBe(true);
    expect(tokens.some((t) => t.kind === 'type' && t.text === 'number')).toBe(true);
    expect(tokens.some((t) => t.kind === 'function' && t.text === 'foo')).toBe(true);
    expect(tokens.some((t) => t.kind === 'string' && t.text === '"bar"')).toBe(true);
    expect(tokens.some((t) => t.kind === 'number' && t.text === '123')).toBe(true);
  });

  it('merges syntax tokens with cross-boundary search matches accurately', () => {
    const code = 'const theme = "midnight-black";';
    const spans = highlightCodeWithSearch(code, 'ts', 'theme = "midnight', 4, 4);
    expect(spans.map((s) => s.text).join('')).toBe(code);
    const matched = spans.filter((s) => s.match);
    expect(matched.map((s) => s.text).join('')).toBe('theme = "midnight');
    expect(matched.every((s) => s.matchIndex === 4 && s.active)).toBe(true);
  });
});
