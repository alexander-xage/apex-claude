import { describe, expect, it } from 'vitest';
import { detachedWindowUrl, parseWindowRoute, secondaryWindowUrl } from './route';

describe('parseWindowRoute', () => {
  it('defaults to main window on empty search string', () => {
    expect(parseWindowRoute('')).toEqual({ kind: 'main', id: 'main' });
  });

  it('parses explicit main window query', () => {
    expect(parseWindowRoute('?window=main')).toEqual({ kind: 'main', id: 'main' });
  });

  it('parses secondary window with id', () => {
    expect(parseWindowRoute('?window=secondary&id=w1')).toEqual({
      kind: 'secondary',
      id: 'w1',
    });
  });

  it('trims secondary window id and falls back to main when blank or missing', () => {
    expect(parseWindowRoute('?window=secondary&id=%20w2%20')).toEqual({
      kind: 'secondary',
      id: 'w2',
    });
    expect(parseWindowRoute('?window=secondary')).toEqual({ kind: 'main', id: 'main' });
    expect(parseWindowRoute('?window=secondary&id=%20%20')).toEqual({ kind: 'main', id: 'main' });
  });

  it('falls back to main on unknown window kind', () => {
    expect(parseWindowRoute('?window=popup&id=w1')).toEqual({ kind: 'main', id: 'main' });
  });

  it('parses detached window route regardless of query parameter order', () => {
    expect(parseWindowRoute('?window=detached&id=w2&threadId=t1')).toEqual({
      kind: 'detached',
      id: 'w2',
      threadId: 't1',
    });
    // Go url.Values.Encode() sorts keys alphabetically.
    expect(parseWindowRoute('?id=w3&threadId=t9&window=detached')).toEqual({
      kind: 'detached',
      id: 'w3',
      threadId: 't9',
    });
  });

  it('trims detached id and threadId and falls back to main if either is missing or blank', () => {
    expect(parseWindowRoute('?window=detached&id=%20w2%20&threadId=%20t4%20')).toEqual({
      kind: 'detached',
      id: 'w2',
      threadId: 't4',
    });
    expect(parseWindowRoute('?window=detached&id=w2')).toEqual({ kind: 'main', id: 'main' });
    expect(parseWindowRoute('?window=detached&threadId=t4')).toEqual({ kind: 'main', id: 'main' });
    expect(parseWindowRoute('?window=detached&id=w2&threadId=%20%20')).toEqual({
      kind: 'main',
      id: 'main',
    });
    expect(parseWindowRoute('?window=detached&id=%20&threadId=t4')).toEqual({
      kind: 'main',
      id: 'main',
    });
  });
});

describe('secondaryWindowUrl', () => {
  it('formats URL matching the Go backend contract', () => {
    expect(secondaryWindowUrl('w1')).toBe('/?window=secondary&id=w1');
    expect(secondaryWindowUrl('w 2')).toBe('/?window=secondary&id=w%202');
  });
});

describe('detachedWindowUrl', () => {
  it('formats detached window URL and round-trips through parseWindowRoute', () => {
    const url = detachedWindowUrl('w2', 't1');
    expect(url).toBe('/?window=detached&id=w2&threadId=t1');
    expect(parseWindowRoute(url.slice(1))).toEqual({
      kind: 'detached',
      id: 'w2',
      threadId: 't1',
    });

    const encoded = detachedWindowUrl('w 2', 't/1');
    expect(encoded).toBe('/?window=detached&id=w%202&threadId=t%2F1');
    expect(parseWindowRoute(encoded.slice(1))).toEqual({
      kind: 'detached',
      id: 'w 2',
      threadId: 't/1',
    });
  });
});
