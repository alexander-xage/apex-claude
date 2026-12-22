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
      ? 'SECRET'
      : request.kind === 'password'
        ? 'PASSWORD'
        : request.kind === 'auth_code'
          ? 'AUTH CODE (2FA)'
          : 'SSH KEY',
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
  aria-label="Vault entry request"
  onkeydown={handleKeydown}
>
  <div class="vreq-head">
    <div class="vreq-title-row">
      <span class="vreq-tag">[vault]</span>
      <span class="vreq-heading">VAULT REQUEST · {kindLabel}</span>
      <span class="vreq-pill">{scope || 'global'}</span>
      {#if queueCount > 1}
        <span class="vreq-queue">+{queueCount - 1} queued</span>
      {/if}
    </div>
    <span class="vreq-hint">Enter save · Esc deny</span>
  </div>

  <div class="vreq-reason">
    Agent requested adding <strong>{request.name}</strong> to the Vault: {request.reason}
  </div>

  {#if displayedError}
    <div class="vreq-err" role="alert">[err] {displayedError}</div>
  {/if}

  <form class="vreq-form" onsubmit={handleSubmit}>
    <div class="vreq-grid-2">
      <label class="vreq-field">
        <span>Name *</span>
        <input
          type="text"
          bind:value={name}
          disabled={busy}
          required
          autocomplete="off"
        />
      </label>

      {#if request.kind === 'secret'}
        <label class="vreq-field">
          <span>Env Var *</span>
          <input
            type="text"
            bind:value={envVar}
            placeholder="e.g. STRIPE_API_KEY"
            disabled={busy}
            required
            autocomplete="off"
          />
        </label>
      {:else if request.kind === 'password'}
        <label class="vreq-field">
          <span>Site Domains * (comma-separated)</span>
          <input
            type="text"
            bind:value={domainsText}
            placeholder="github.com, *.example.com"
            disabled={busy}
            required
            autocomplete="off"
          />
        </label>
      {:else if request.kind === 'auth_code'}
        <label class="vreq-field">
          <span>Site Domains (comma-separated)</span>
          <input
            type="text"
            bind:value={domainsText}
            placeholder="github.com"
            disabled={busy}
            autocomplete="off"
          />
        </label>
      {:else}
        <label class="vreq-field">
          <span>Allowed Hosts / VMs (comma-separated)</span>
          <input
            type="text"
            bind:value={allowedHostsText}
            placeholder="dev-vm, 10.0.0.5, *.internal"
            disabled={busy}
            autocomplete="off"
          />
        </label>
      {/if}
    </div>

    {#if request.kind === 'secret'}
      <label class="vreq-field">
        <span>Secret Value *</span>
        <div class="vreq-secret-row">
          <input
            type={showSecret ? 'text' : 'password'}
            bind:value={secretValue}
            placeholder="Enter secret value (encrypted locally)"
            disabled={busy}
            required
            autocomplete="off"
          />
          <button
            type="button"
            class="vreq-toggle-btn"
            disabled={busy}
            onclick={() => (showSecret = !showSecret)}
          >
            {showSecret ? 'Hide' : 'Show'}
          </button>
        </div>
      </label>

      <label class="vreq-check">
        <input type="checkbox" bind:checked={autoInjectShell} disabled={busy} />
        <span>Auto-inject <code>{envVar.trim() || 'ENV_VAR'}</code> into workspace shells</span>
      </label>
    {:else if request.kind === 'password'}
      <div class="vreq-grid-2">
        <label class="vreq-field">
          <span>Username / Email</span>
          <input
            type="text"
            bind:value={username}
            placeholder="user@example.com"
            disabled={busy}
            autocomplete="off"
          />
        </label>
        <label class="vreq-field">
          <span>Password *</span>
          <div class="vreq-secret-row">
            <input
              type={showSecret ? 'text' : 'password'}
              bind:value={secretValue}
              placeholder="Enter password (encrypted locally)"
              disabled={busy}
              required
              autocomplete="new-password"
            />
            <button
              type="button"
              class="vreq-toggle-btn"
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
        <span>Allow direct agent read (default OFF: blind browser autofill only)</span>
      </label>
    {:else if request.kind === 'auth_code'}
      <div class="vreq-grid-2">
        <label class="vreq-field">
          <span>Issuer</span>
          <input
            type="text"
            bind:value={issuer}
            placeholder="e.g. GitHub"
            disabled={busy}
            autocomplete="off"
          />
        </label>
        <label class="vreq-field">
          <span>Account</span>
          <input
            type="text"
            bind:value={account}
            placeholder="e.g. user@example.com"
            disabled={busy}
            autocomplete="off"
          />
        </label>
      </div>

      <label class="vreq-field">
        <span>Base32 Seed or <code>otpauth://totp/...</code> URI *</span>
        <div class="vreq-secret-row">
          <input
            type={showSecret ? 'text' : 'password'}
            bind:value={secretValue}
            placeholder="JBSWY3DPEHPK3PXP or otpauth://totp/..."
            disabled={busy}
            required
            autocomplete="off"
          />
          <button
            type="button"
            class="vreq-toggle-btn"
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
          <span>SSH Username (optional)</span>
          <input
            type="text"
            bind:value={username}
            placeholder="e.g. ubuntu, deploy"
            disabled={busy}
            autocomplete="off"
          />
        </label>
        <label class="vreq-field">
          <span>Passphrase (optional)</span>
          <div class="vreq-secret-row">
            <input
              type={showPassphrase ? 'text' : 'password'}
              bind:value={sshPassphrase}
              placeholder="Optional key passphrase"
              disabled={busy}
              autocomplete="new-password"
            />
            <button
              type="button"
              class="vreq-toggle-btn"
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
          <span>Private Key PEM *</span>
          <button
            type="button"
            class="vreq-toggle-btn"
            disabled={busy}
            onclick={() => (showSecret = !showSecret)}
          >
            {showSecret ? 'Mask PEM' : 'Show PEM'}
          </button>
        </span>
        <textarea
          rows="4"
          class="vreq-pem"
          class:masked-pem={!showSecret}
          bind:value={secretValue}
          placeholder="-----BEGIN OPENSSH PRIVATE KEY-----&#10;...&#10;-----END OPENSSH PRIVATE KEY-----"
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
          <span class="key">[Esc]</span>
          <span>Deny</span>
        </button>
        <button
          type="submit"
          class="vreq-btn vreq-btn-save"
          disabled={busy}
        >
          {busy ? 'Saving…' : 'Save to Vault'}
        </button>
      </div>
    </div>
  </form>
</section>

<style>
  .vreq {
    border-top: 1px solid var(--accent);
    border-bottom: 1px solid var(--border);
    background: color-mix(in srgb, var(--accent) 7%, var(--bg-elevated));
    padding: 8px 10px;
    display: flex;
    flex-direction: column;
    gap: 7px;
    flex-shrink: 0;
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
    gap: 6px;
    flex-wrap: wrap;
    min-width: 0;
  }

  .vreq-tag {
    color: var(--accent);
    font-weight: 700;
    flex-shrink: 0;
  }

  .vreq-heading {
    color: var(--fg);
    font-weight: 700;
    font-size: 12px;
    letter-spacing: 0.04em;
  }

  .vreq-pill {
    font-size: 11px;
    color: var(--fg-muted);
    border: 1px solid var(--border-strong);
    background: var(--bg-code);
    padding: 0 5px;
  }

  .vreq-queue {
    color: var(--warn);
    font-size: 11px;
    border: 1px solid var(--warn);
    padding: 0 4px;
    flex-shrink: 0;
  }

  .vreq-hint {
    color: var(--fg-muted);
    font-size: 11px;
    flex-shrink: 0;
  }

  .vreq-reason {
    color: var(--fg);
    font-size: 12px;
    line-height: 1.4;
    background: var(--bg);
    border: 1px solid var(--border);
    padding: 5px 8px;
    word-break: break-word;
  }

  .vreq-err {
    color: var(--err);
    font-size: 12px;
    background: var(--bg);
    border: 1px solid var(--err);
    padding: 4px 8px;
  }

  .vreq-form {
    display: flex;
    flex-direction: column;
    gap: 7px;
  }

  .vreq-grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 8px;
  }

  .vreq-field {
    display: flex;
    flex-direction: column;
    gap: 3px;
    font-size: 11.5px;
    color: var(--fg-muted);
    min-width: 0;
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
    background: var(--bg);
    border: 1px solid var(--border);
    color: var(--fg);
    padding: 4px 7px;
    font-size: 12px;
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
    font-size: 11px;
    padding: 2px 7px;
    flex-shrink: 0;
  }

  .vreq-pem {
    font-family: var(--font-mono);
    font-size: 11px;
    line-height: 1.35;
    resize: vertical;
  }

  .vreq-pem.masked-pem {
    -webkit-text-security: disc;
  }

  .vreq-check {
    display: flex;
    align-items: center;
    gap: 6px;
    font-size: 11.5px;
    color: var(--fg-muted);
    cursor: pointer;
  }

  .vreq-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
    padding-top: 2px;
  }

  .vreq-zk-note {
    font-size: 11px;
    color: var(--fg-dim);
  }

  .vreq-actions {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-shrink: 0;
  }

  .vreq-btn {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 9px;
    font-size: 12px;
  }

  .key {
    color: var(--accent);
    font-weight: 600;
  }

  .vreq-btn-save {
    border-color: var(--ok);
    color: var(--ok);
    font-weight: 600;
  }

  .vreq-btn-save:hover:not(:disabled) {
    background: color-mix(in srgb, var(--ok) 12%, var(--bg));
    border-color: var(--ok);
  }

  .vreq-btn-deny:hover:not(:disabled) {
    border-color: var(--err);
    color: var(--err);
  }

  @media (max-width: 640px) {
    .vreq-grid-2 {
      grid-template-columns: 1fr;
    }
  }
</style>
