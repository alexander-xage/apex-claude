<script module lang="ts">
  import type { VaultCredentialInput, VaultCredentialKind } from './types';

  export interface VaultEntryRequest {
    id: string;
    threadId?: string;
    caller?: string;
    kind: VaultCredentialKind;
    name: string;
    reason: string;
    envVar?: string;
    domains?: string[];
    username?: string;
    issuer?: string;
    account?: string;
    allowedHosts?: string[];
    scope?: string;
    createdAt?: string;
  }

  export interface VaultRequestApprovePayload {
    requestId: string;
    approved: true;
    credential: VaultCredentialInput;
  }
</script>

<script lang="ts">
  import { parseDomainInput } from './vault';

  interface Props {
    request: VaultEntryRequest;
    queueCount?: number;
    busy?: boolean;
    error?: string | null;
    onApprove: (payload: VaultRequestApprovePayload) => void | Promise<void>;
    onDeny: (reason: string) => void | Promise<void>;
  }

  let {
    request,
    queueCount = 1,
    busy = false,
    error = null,
    onApprove,
    onDeny,
  }: Props = $props();

  let lastRequestId = $state('');
  let name = $state('');
  let scope = $state('global');
  let envVar = $state('');
  let domainsText = $state('');
  let username = $state('');
  let issuer = $state('');
  let account = $state('');
  let allowedHostsText = $state('');
  let notes = $state('');

  // Masked secret inputs (cleared on request switch and unmount).
  let secretValue = $state('');
  let showSecret = $state(false);
  let sshPassphrase = $state('');
  let showPassphrase = $state(false);
  let autoInjectShell = $state(false);
  let allowAgentRead = $state(false);
  let totpDigits = $state(6);
  let totpPeriod = $state(30);
  let totpAlgorithm = $state('SHA1');

  let localError = $state<string | null>(null);

  let kindLabel = $derived(
    request.kind === 'secret'
      ? 'Secret'
      : request.kind === 'password'
        ? 'Password'
        : request.kind === 'auth_code'
          ? '2FA Auth Code'
          : 'SSH Key',
  );

  let displayedError = $derived(localError || error || null);

  // Sync prefilled form fields whenever the active pending request changes.
  $effect(() => {
    const req = request;
    if (req.id === lastRequestId) return;
    lastRequestId = req.id;
    name = req.name || '';
    scope = req.scope || 'global';
    envVar = req.envVar || '';
    domainsText = (req.domains ?? []).join(', ');
    username = req.username || '';
    issuer = req.issuer || '';
    account = req.account || '';
    allowedHostsText = (req.allowedHosts ?? []).join(', ');
    notes = '';
    secretValue = '';
    showSecret = false;
    sshPassphrase = '';
    showPassphrase = false;
    autoInjectShell = false;
    allowAgentRead = false;
    totpDigits = 6;
    totpPeriod = 30;
    totpAlgorithm = 'SHA1';
    localError = null;
  });

  // Never retain entered secret values after unmount.
  $effect(() => {
    return () => {
      secretValue = '';
      sshPassphrase = '';
    };
  });

  function parseOTPAuthInput(raw: string): {
    seed: string;
    issuer?: string;
    account?: string;
    digits?: number;
    period?: number;
    algorithm?: string;
  } | null {
    const trimmed = raw.trim();
    if (!trimmed.toLowerCase().startsWith('otpauth://')) return null;
    try {
      const u = new URL(trimmed);
      if (u.protocol !== 'otpauth:' || u.host.toLowerCase() !== 'totp') return null;
      const seed = (u.searchParams.get('secret') ?? '').trim();
      if (!seed) return null;
      const rawLabel = decodeURIComponent(u.pathname.replace(/^\/+/, '')).trim();
      let parsedIssuer = (u.searchParams.get('issuer') ?? '').trim();
      let parsedAccount = rawLabel;
      const colonIdx = rawLabel.indexOf(':');
      if (colonIdx >= 0) {
        if (!parsedIssuer) parsedIssuer = rawLabel.slice(0, colonIdx).trim();
        parsedAccount = rawLabel.slice(colonIdx + 1).trim();
      }
      const d = Number.parseInt(u.searchParams.get('digits') ?? '', 10);
      const p = Number.parseInt(u.searchParams.get('period') ?? '', 10);
      const alg = (u.searchParams.get('algorithm') ?? '').trim().toUpperCase();
      return {
        seed,
        issuer: parsedIssuer || undefined,
        account: parsedAccount || undefined,
        digits: d === 6 || d === 8 ? d : undefined,
        period: Number.isFinite(p) && p > 0 && p <= 300 ? p : undefined,
        algorithm: alg === 'SHA1' || alg === 'SHA256' || alg === 'SHA512' ? alg : undefined,
      };
    } catch {
      return null;
    }
  }

  function handleDeny(): void {
    if (busy) return;
    secretValue = '';
    sshPassphrase = '';
    localError = null;
    void onDeny('user denied vault entry request');
  }

  function handleKeydown(event: KeyboardEvent): void {
    if (event.key === 'Escape' && !busy) {
      event.preventDefault();
      event.stopPropagation();
      handleDeny();
    }
  }

  function handleSubmit(event: Event): void {
    event.preventDefault();
    if (busy) return;
    localError = null;

    const cleanName = name.trim();
    if (!cleanName) {
      localError = 'Name is required.';
      return;
    }

    const cred: VaultCredentialInput = {
      name: cleanName,
      kind: request.kind,
      scope: scope.trim() || 'global',
      notes: notes.trim() || undefined,
    };

    if (request.kind === 'secret') {
      const cleanEnv = envVar.trim();
      if (!cleanEnv) {
        localError = 'Environment variable name is required.';
        return;
      }
      if (!secretValue) {
        localError = 'Secret value is required.';
        return;
      }
      cred.envVar = cleanEnv;
      cred.value = secretValue;
      cred.autoInjectShell = autoInjectShell;
    } else if (request.kind === 'password') {
      const domains = parseDomainInput(domainsText);
      if (domains.length === 0) {
        localError = 'At least one site domain is required.';
        return;
      }
      if (!secretValue) {
        localError = 'Password is required.';
        return;
      }
      cred.domains = domains;
      cred.username = username.trim();
      cred.password = secretValue;
      cred.allowAgentRead = allowAgentRead;
    } else if (request.kind === 'auth_code') {
      const rawSeed = secretValue.trim();
      if (!rawSeed) {
        localError = 'TOTP Base32 seed or otpauth:// URI is required.';
        return;
      }
      const parsedUri = parseOTPAuthInput(rawSeed);
      cred.domains = parseDomainInput(domainsText);
      cred.issuer = issuer.trim() || parsedUri?.issuer || undefined;
      cred.account = account.trim() || parsedUri?.account || undefined;
      cred.seed = parsedUri ? parsedUri.seed : rawSeed;
      cred.digits = parsedUri?.digits ?? totpDigits;
      cred.period = parsedUri?.period ?? totpPeriod;
      cred.algorithm = parsedUri?.algorithm ?? totpAlgorithm;
    } else {
      const pem = secretValue.trim();
      if (!pem) {
        localError = 'SSH private key PEM is required.';
        return;
      }
      cred.username = username.trim() || undefined;
      cred.allowedHosts = parseDomainInput(allowedHostsText);
      cred.sshPrivateKey = pem;
      if (sshPassphrase.length > 0) {
        cred.sshPassphrase = sshPassphrase;
      }
    }

    void onApprove({
      requestId: request.id,
      approved: true,
      credential: cred,
    });
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<section
  class="vreq"
  data-slot="vault-request-prompt"
  aria-label="Vault entry request"
  onkeydown={handleKeydown}
>
  <div class="vreq-head">
    <div class="vreq-title-row">
      <span class="vreq-badge">
        <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
          <rect
            x="2.2"
            y="5.2"
            width="7.6"
            height="5.3"
            rx="1.2"
            stroke="currentColor"
            stroke-width="1.25"
          />
          <path
            d="M4 5.2V3.8C4 2.7 4.9 1.8 6 1.8C7.1 1.8 8 2.7 8 3.8V5.2"
            stroke="currentColor"
            stroke-width="1.25"
            stroke-linecap="round"
          />
        </svg>
        Vault
      </span>
      <span class="vreq-heading">Add {kindLabel}</span>
      <span class="vreq-pill">{scope || 'global'}</span>
      {#if queueCount > 1}
        <span class="vreq-queue tabular-nums">+{queueCount - 1} queued</span>
      {/if}
    </div>
    <span class="vreq-hint">
      <kbd>↵</kbd> Save · <kbd>Esc</kbd> Deny
    </span>
  </div>

  <div class="vreq-reason">
    Agent requested adding <strong>{request.name}</strong> to the Vault: {request.reason}
  </div>

  {#if displayedError}
    <div class="vreq-err" role="alert">
      <svg width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
        <circle cx="7" cy="7" r="5.5" stroke="currentColor" stroke-width="1.3" />
        <path d="M7 4.4V7.4" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" />
        <circle cx="7" cy="9.6" r="0.7" fill="currentColor" />
      </svg>
      <span>{displayedError}</span>
    </div>
  {/if}

  <form class="vreq-form" onsubmit={handleSubmit}>
    <div class="vreq-grid-2">
      <label class="vreq-field">
        <span class="vreq-label">Name <span class="req" aria-hidden="true">*</span></span>
        <input
          type="text"
          name="vault-name"
          bind:value={name}
          disabled={busy}
          required
          autocomplete="off"
        />
      </label>

      {#if request.kind === 'secret'}
        <label class="vreq-field">
          <span class="vreq-label">Env Var <span class="req" aria-hidden="true">*</span></span>
          <input
            type="text"
            name="vault-env-var"
            class="mono-input"
            bind:value={envVar}
            placeholder="STRIPE_API_KEY…"
            disabled={busy}
            required
            spellcheck="false"
            autocomplete="off"
          />
        </label>
      {:else if request.kind === 'password'}
        <label class="vreq-field">
          <span class="vreq-label">
            Site Domains <span class="req" aria-hidden="true">*</span>
            <span class="vreq-label-sub">(comma-separated)</span>
          </span>
          <input
            type="text"
            name="vault-domains"
            class="mono-input"
            bind:value={domainsText}
            placeholder="github.com, *.example.com…"
            disabled={busy}
            required
            spellcheck="false"
            autocomplete="off"
          />
        </label>
      {:else if request.kind === 'auth_code'}
        <label class="vreq-field">
          <span class="vreq-label">
            Site Domains
            <span class="vreq-label-sub">(comma-separated)</span>
          </span>
          <input
            type="text"
            name="vault-domains"
            class="mono-input"
            bind:value={domainsText}
            placeholder="github.com…"
            disabled={busy}
            spellcheck="false"
            autocomplete="off"
          />
        </label>
      {:else}
        <label class="vreq-field">
          <span class="vreq-label">
            Allowed Hosts / VMs
            <span class="vreq-label-sub">(comma-separated)</span>
          </span>
          <input
            type="text"
            name="vault-allowed-hosts"
            class="mono-input"
            bind:value={allowedHostsText}
            placeholder="dev-vm, 10.0.0.5, *.internal…"
            disabled={busy}
            spellcheck="false"
            autocomplete="off"
          />
        </label>
      {/if}
    </div>

    {#if request.kind === 'secret'}
      <label class="vreq-field">
        <span class="vreq-label">Secret Value <span class="req" aria-hidden="true">*</span></span>
        <div class="vreq-secret-row">
          <input
            type={showSecret ? 'text' : 'password'}
            name="vault-secret-value"
            class="mono-input"
            bind:value={secretValue}
            placeholder="Enter secret value (encrypted locally)…"
            disabled={busy}
            required
            spellcheck="false"
            autocomplete="off"
          />
          <button
            type="button"
            class="vreq-toggle-btn"
            aria-pressed={showSecret}
            disabled={busy}
            onclick={() => (showSecret = !showSecret)}
          >
            {showSecret ? 'Hide' : 'Show'}
          </button>
        </div>
      </label>

      <label class="vreq-check">
        <input type="checkbox" bind:checked={autoInjectShell} disabled={busy} />
        <span>
          Auto-inject <code class="inline-code">{envVar.trim() || 'ENV_VAR'}</code> into workspace
          shells
        </span>
      </label>
    {:else if request.kind === 'password'}
      <div class="vreq-grid-2">
        <label class="vreq-field">
          <span class="vreq-label">Username / Email</span>
          <input
            type="text"
            name="vault-username"
            bind:value={username}
            placeholder="user@example.com…"
            disabled={busy}
            spellcheck="false"
            autocomplete="off"
          />
        </label>
        <label class="vreq-field">
          <span class="vreq-label">Password <span class="req" aria-hidden="true">*</span></span>
          <div class="vreq-secret-row">
            <input
              type={showSecret ? 'text' : 'password'}
              name="vault-password"
              bind:value={secretValue}
              placeholder="Enter password (encrypted locally)…"
              disabled={busy}
              required
              autocomplete="new-password"
            />
            <button
              type="button"
              class="vreq-toggle-btn"
              aria-pressed={showSecret}
              disabled={busy}
              onclick={() => (showSecret = !showSecret)}
            >
              {showSecret ? 'Hide' : 'Show'}
            </button>
          </div>
        </label>
      </div>

      <label class="vreq-check">
        <input type="checkbox" bind:checked={allowAgentRead} disabled={busy} />
        <span>Allow direct agent read (default off: blind browser autofill only)</span>
      </label>
    {:else if request.kind === 'auth_code'}
      <div class="vreq-grid-2">
        <label class="vreq-field">
          <span class="vreq-label">Issuer</span>
          <input
            type="text"
            name="vault-issuer"
            bind:value={issuer}
            placeholder="GitHub…"
            disabled={busy}
            autocomplete="off"
          />
        </label>
        <label class="vreq-field">
          <span class="vreq-label">Account</span>
          <input
            type="text"
            name="vault-account"
            bind:value={account}
            placeholder="user@example.com…"
            disabled={busy}
            spellcheck="false"
            autocomplete="off"
          />
        </label>
      </div>

      <label class="vreq-field">
        <span class="vreq-label">
          Base32 Seed or <code class="inline-code">otpauth://totp/…</code> URI
          <span class="req" aria-hidden="true">*</span>
        </span>
        <div class="vreq-secret-row">
          <input
            type={showSecret ? 'text' : 'password'}
            name="vault-totp-seed"
            class="mono-input"
            bind:value={secretValue}
            placeholder="JBSWY3DPEHPK3PXP or otpauth://totp/…"
            disabled={busy}
            required
            spellcheck="false"
            autocomplete="off"
          />
          <button
            type="button"
            class="vreq-toggle-btn"
            aria-pressed={showSecret}
            disabled={busy}
            onclick={() => (showSecret = !showSecret)}
          >
            {showSecret ? 'Hide' : 'Show'}
          </button>
        </div>
      </label>
    {:else}
      <div class="vreq-grid-2">
        <label class="vreq-field">
          <span class="vreq-label">SSH Username <span class="vreq-label-sub">(optional)</span></span>
          <input
            type="text"
            name="vault-ssh-username"
            bind:value={username}
            placeholder="ubuntu, deploy…"
            disabled={busy}
            spellcheck="false"
            autocomplete="off"
          />
        </label>
        <label class="vreq-field">
          <span class="vreq-label">Passphrase <span class="vreq-label-sub">(optional)</span></span>
          <div class="vreq-secret-row">
            <input
              type={showPassphrase ? 'text' : 'password'}
              name="vault-ssh-passphrase"
              bind:value={sshPassphrase}
              placeholder="Optional key passphrase…"
              disabled={busy}
              autocomplete="new-password"
            />
            <button
              type="button"
              class="vreq-toggle-btn"
              aria-pressed={showPassphrase}
              disabled={busy}
              onclick={() => (showPassphrase = !showPassphrase)}
            >
              {showPassphrase ? 'Hide' : 'Show'}
            </button>
          </div>
        </label>
      </div>

      <label class="vreq-field">
        <span class="vreq-field-head">
          <span class="vreq-label">Private Key PEM <span class="req" aria-hidden="true">*</span></span>
          <button
            type="button"
            class="vreq-toggle-btn"
            aria-pressed={showSecret}
            disabled={busy}
            onclick={() => (showSecret = !showSecret)}
          >
            {showSecret ? 'Mask PEM' : 'Show PEM'}
          </button>
        </span>
        <textarea
          name="vault-ssh-pem"
          rows="4"
          class="vreq-pem"
          class:masked-pem={!showSecret}
          bind:value={secretValue}
          placeholder="-----BEGIN OPENSSH PRIVATE KEY-----&#10;…&#10;-----END OPENSSH PRIVATE KEY-----"
          disabled={busy}
          required
          spellcheck="false"
          autocomplete="off"
        ></textarea>
      </label>
    {/if}

    <div class="vreq-footer">
      <span class="vreq-zk-note">
        Zero-knowledge: encrypted locally in Vault; agent receives metadata only.
      </span>
      <div class="vreq-actions">
        <button
          type="button"
          class="vreq-btn vreq-btn-deny"
          disabled={busy}
          onclick={handleDeny}
        >
          <span>Deny</span>
          <kbd class="key">Esc</kbd>
        </button>
        <button type="submit" class="vreq-btn vreq-btn-save" disabled={busy}>
          {busy ? 'Saving…' : 'Save to Vault'}
        </button>
      </div>
    </div>
  </form>
</section>

<style>
  .vreq {
    width: min(calc(100% - 24px), 820px);
    align-self: center;
    margin: 8px 12px 4px;
    border: 1px solid color-mix(in srgb, var(--accent) 26%, var(--border));
    border-radius: var(--radius-lg);
    background: var(--bg-surface);
    box-shadow: var(--shadow-md);
    padding: 14px 16px;
    display: flex;
    flex-direction: column;
    gap: 10px;
    flex-shrink: 0;
    font-family: var(--font-sans);
  }

  .vreq-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
  }

  .vreq-title-row {
    display: flex;
    align-items: center;
    gap: 7px;
    flex-wrap: wrap;
    min-width: 0;
  }

  .vreq-badge {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    font-size: var(--text-xs);
    font-weight: 600;
    color: var(--accent);
    background: var(--accent-soft);
    border-radius: var(--radius-pill);
    padding: 2px 8px;
    line-height: 1.35;
    flex-shrink: 0;
  }

  .vreq-heading {
    color: var(--fg);
    font-weight: 600;
    font-size: var(--text-base);
  }

  .vreq-pill {
    font-family: var(--font-mono);
    font-size: 10.5px;
    color: var(--fg-muted);
    background: var(--bg-hover);
    border-radius: var(--radius-pill);
    padding: 2px 8px;
    line-height: 1.35;
  }

  .vreq-queue {
    color: var(--warn);
    background: var(--warn-soft);
    border-radius: var(--radius-pill);
    font-family: var(--font-mono);
    font-size: 10.5px;
    font-weight: 500;
    padding: 1px 7px;
    flex-shrink: 0;
  }

  .vreq-hint {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    color: var(--fg-dim);
    font-size: var(--text-xs);
    flex-shrink: 0;
  }

  .vreq-hint kbd {
    font-family: var(--font-mono);
    font-size: 10px;
    color: var(--fg-muted);
    background: var(--bg-subtle);
    border: 1px solid var(--border);
    border-radius: var(--radius-xs);
    padding: 0 4px;
    line-height: 1.45;
  }

  .vreq-reason {
    color: var(--fg);
    font-size: var(--text-sm);
    line-height: 1.48;
    text-wrap: pretty;
    background: var(--bg-subtle);
    border: 1px solid var(--border-subtle);
    border-radius: var(--radius-sm);
    padding: 8px 10px;
    word-break: break-word;
  }

  .vreq-err {
    display: flex;
    align-items: center;
    gap: 7px;
    color: var(--err);
    font-size: var(--text-sm);
    background: var(--err-soft);
    border: 1px solid color-mix(in srgb, var(--err) 35%, transparent);
    border-radius: var(--radius-sm);
    padding: 7px 10px;
  }

  .vreq-form {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .vreq-grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 10px;
  }

  .vreq-field {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-size: var(--text-sm);
    color: var(--fg-muted);
    min-width: 0;
  }

  .vreq-label {
    font-size: var(--text-xs);
    font-weight: 500;
    color: var(--fg-muted);
  }

  .vreq-label-sub {
    color: var(--fg-dim);
    font-weight: 400;
  }

  .req {
    color: var(--err);
  }

  .vreq-field-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .vreq-field input,
  .vreq-field textarea {
    width: 100%;
    min-width: 0;
    background: var(--bg-subtle);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--fg);
    padding: 6px 9px;
    font-size: var(--text-sm);
  }

  .mono-input {
    font-family: var(--font-mono);
  }

  .vreq-secret-row {
    display: flex;
    gap: 6px;
    align-items: stretch;
  }

  .vreq-secret-row input {
    flex: 1;
    min-width: 0;
  }

  .vreq-toggle-btn {
    font-size: var(--text-xs);
    font-weight: 500;
    padding: 4px 9px;
    border-radius: var(--radius-sm);
    background: transparent;
    border: 1px solid var(--border);
    color: var(--fg-muted);
    flex-shrink: 0;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      border-color var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out);
  }

  .vreq-toggle-btn:hover:not(:disabled) {
    background: var(--bg-hover);
    border-color: var(--border-strong);
    color: var(--fg);
  }

  .vreq-pem {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    line-height: 1.4;
    resize: vertical;
    overscroll-behavior: contain;
  }

  .vreq-pem.masked-pem {
    -webkit-text-security: disc;
  }

  .vreq-check {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    font-size: var(--text-sm);
    color: var(--fg-muted);
    cursor: pointer;
    align-self: flex-start;
  }

  .inline-code {
    font-family: var(--font-mono);
    font-size: var(--text-xs);
    background: var(--bg-code);
    border: 1px solid var(--border-subtle);
    border-radius: var(--radius-xs);
    padding: 1px 5px;
    color: var(--fg);
  }

  .vreq-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 10px;
    padding-top: 4px;
    border-top: 1px solid var(--border-subtle);
  }

  .vreq-zk-note {
    font-size: var(--text-xs);
    color: var(--fg-dim);
  }

  .vreq-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-shrink: 0;
  }

  .vreq-btn {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 6px 12px;
    border-radius: var(--radius-sm);
    font-size: var(--text-sm);
    font-weight: 500;
    line-height: 1.3;
    transition:
      background-color var(--dur-fast) var(--ease-out),
      border-color var(--dur-fast) var(--ease-out),
      color var(--dur-fast) var(--ease-out),
      opacity var(--dur-fast) var(--ease-out);
  }

  .key {
    font-family: var(--font-mono);
    font-size: 10px;
    font-weight: 500;
    padding: 1px 5px;
    border-radius: var(--radius-xs);
    background: var(--bg-hover);
    color: var(--fg-muted);
    line-height: 1.3;
  }

  .vreq-btn-save {
    background: var(--accent);
    border-color: transparent;
    color: var(--accent-fg);
  }

  .vreq-btn-save:hover:not(:disabled) {
    background: color-mix(in srgb, var(--accent) 88%, var(--fg));
    border-color: transparent;
  }

  .vreq-btn-deny {
    background: transparent;
    border-color: var(--border-subtle);
    color: var(--fg-muted);
  }

  .vreq-btn-deny:hover:not(:disabled) {
    background: var(--err-soft);
    border-color: color-mix(in srgb, var(--err) 38%, transparent);
    color: var(--err);
  }

  .vreq-btn-deny:hover:not(:disabled) .key {
    color: var(--err);
    background: color-mix(in srgb, var(--err) 14%, transparent);
  }

  @media (max-width: 640px) {
    .vreq-grid-2 {
      grid-template-columns: 1fr;
    }
  }
</style>
