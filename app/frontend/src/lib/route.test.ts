import { describe, expect, it } from 'vitest';
import { parseWindowRoute, secondaryWindowUrl } from './route';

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
});

describe('secondaryWindowUrl', () => {
  it('formats URL matching the Go backend contract', () => {
    expect(secondaryWindowUrl('w1')).toBe('/?window=secondary&id=w1');
    expect(secondaryWindowUrl('w 2')).toBe('/?window=secondary&id=w%202');
  });
});
