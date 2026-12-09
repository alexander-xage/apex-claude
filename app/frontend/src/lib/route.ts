import type { WindowRoute } from './types';

export function parseWindowRoute(search: string): WindowRoute {
  const params = new URLSearchParams(search);
  const kind = params.get('window');
  const id = params.get('id')?.trim() ?? '';

  if (kind === 'secondary' && id.length > 0) {
    return { kind: 'secondary', id };
  }

  return { kind: 'main', id: 'main' };
}

export function secondaryWindowUrl(id: string): string {
  return `/?window=secondary&id=${encodeURIComponent(id)}`;
}
