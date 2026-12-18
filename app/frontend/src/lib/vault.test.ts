import { describe, expect, it } from 'vitest';
import {
  buildExternalMCPConfigSnippet,
  formatAuditTimestamp,
  formatTOTPCode,
  maskBearerToken,
  parseDomainInput,
  resolveExternalMCPUrl,
} from './vault';
import type { VaultMCPStatus } from './types';

describe('vault frontend helpers', () => {
  it('formats 6-digit and 8-digit TOTP codes with a center space', () => {
    expect(formatTOTPCode('123456')).toBe('123 456');
    expect(formatTOTPCode('12345678')).toBe('1234 5678');
    expect(formatTOTPCode(' 987 654 ')).toBe('987 654');
    expect(formatTOTPCode('1234')).toBe('1234');
  });

  it('parses comma/newline domain lists into deduplicated lowercase hostnames', () => {
    expect(parseDomainInput('GitHub.com, *.Example.com,\ngithub.com ,  ')).toEqual([
      'github.com',
      '*.example.com',
    ]);
    expect(parseDomainInput('   ')).toEqual([]);
  });

  it('masks bearer tokens and builds copyable Streamable HTTP MCP JSON snippets', () => {
    expect(maskBearerToken(undefined)).toBe('••••••••••••');
    expect(maskBearerToken('short')).toBe('••••••••');
    expect(maskBearerToken('abcd12345678wxyz')).toBe('abcd••••••••wxyz');

    const status: VaultMCPStatus = {
      internalEnabled: true,
      externalEnabled: true,
      externalPort: 18790,
      externalUrl: 'http://127.0.0.1:18790/mcp',
      externalToken: 'secret-token-value',
      externalRunning: true,
      browserInternalEnabled: false,
      browserExternalEnabled: false,
    };
    expect(resolveExternalMCPUrl(status)).toBe('http://127.0.0.1:18790/mcp');
    const parsed = JSON.parse(buildExternalMCPConfigSnippet(status)) as {
      mcpServers: { 'apexcode-vault': { type: string; url: string; headers: { Authorization: string } } };
    };
    expect(parsed.mcpServers['apexcode-vault']).toEqual({
      type: 'http',
      url: 'http://127.0.0.1:18790/mcp',
      headers: {
        Authorization: 'Bearer secret-token-value',
      },
    });
  });

  it('formats ISO audit timestamps safely', () => {
    expect(formatAuditTimestamp('')).toBe('—');
    expect(formatAuditTimestamp('not-a-date')).toBe('not-a-date');
    expect(formatAuditTimestamp('2026-12-18T14:55:00Z')).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);
  });
});
