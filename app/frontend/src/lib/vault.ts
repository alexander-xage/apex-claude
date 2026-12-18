import type { VaultMCPStatus } from './types';

/**
 * Formats a 6- or 8-digit TOTP code with a center space for scannability (`123 456`, `1234 5678`).
 */
export function formatTOTPCode(code: string): string {
  const clean = code.replace(/\s+/g, '');
  if (clean.length === 6) {
    return `${clean.slice(0, 3)} ${clean.slice(3)}`;
  }
  if (clean.length === 8) {
    return `${clean.slice(0, 4)} ${clean.slice(4)}`;
  }
  return clean;
}

/**
 * Splits a comma/whitespace/newline-separated list of domains into trimmed non-empty strings.
 */
export function parseDomainInput(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,\n]+/)) {
    const trimmed = part.trim().toLowerCase();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
  }
  return out;
}

/**
 * Formats a masked preview of a bearer token without exposing its secret body.
 */
export function maskBearerToken(token: string | undefined): string {
  if (!token) return '••••••••••••';
  if (token.length <= 8) return '••••••••';
  return `${token.slice(0, 4)}••••••••${token.slice(-4)}`;
}

/**
 * Resolves the external MCP URL from a VaultMCPStatus snapshot.
 */
export function resolveExternalMCPUrl(status: VaultMCPStatus | null | undefined): string {
  if (!status) return 'http://127.0.0.1:18790/mcp';
  if (status.externalUrl) return status.externalUrl;
  const port = status.externalPort > 0 ? status.externalPort : 18790;
  return `http://127.0.0.1:${port}/mcp`;
}

/**
 * Builds a copy-pasteable Streamable HTTP MCP client config JSON snippet for `apexcode-vault`.
 */
export function buildExternalMCPConfigSnippet(status: VaultMCPStatus): string {
  const url = resolveExternalMCPUrl(status);
  const token = status.externalToken || '<YOUR_EXTERNAL_TOKEN>';
  return JSON.stringify(
    {
      mcpServers: {
        'apexcode-vault': {
          type: 'http',
          url,
          headers: {
            Authorization: `Bearer ${token}`,
          },
        },
      },
    },
    null,
    2,
  );
}

/**
 * Formats an ISO timestamp compactly for the audit log table.
 */
export function formatAuditTimestamp(iso: string): string {
  if (!iso) return '—';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return iso;
  const d = new Date(ts);
  const pad = (n: number): string => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}
