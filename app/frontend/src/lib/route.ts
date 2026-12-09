import type { WindowRoute } from './types';

export function parseWindowRoute(search: string): WindowRoute {
  const params = new URLSearchParams(search);
  const kind = params.get('window');
  const id = params.get('id')?.trim() ?? '';
  const threadId = params.get('threadId')?.trim() ?? '';

  if (kind === 'detached' && id.length > 0 && threadId.length > 0) {
    return { kind: 'detached', id, threadId };
  }

  if (kind === 'secondary' && id.length > 0) {
    return { kind: 'secondary', id };
  }

  return { kind: 'main', id: 'main' };
}

export function secondaryWindowUrl(id: string): string {
  return `/?window=secondary&id=${encodeURIComponent(id)}`;
}

export function detachedWindowUrl(id: string, threadId: string): string {
  return `/?window=detached&id=${encodeURIComponent(id)}&threadId=${encodeURIComponent(threadId)}`;
}
