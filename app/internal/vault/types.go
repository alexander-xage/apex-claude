package vault

import (
	"errors"
	"time"

	"apex/internal/sandbox"
)

// CredentialKind identifies one of the four supported vault credential types.
type CredentialKind string

const (
	KindSecret   CredentialKind = "secret"
	KindPassword CredentialKind = "password"
	KindAuthCode CredentialKind = "auth_code"
	KindSSHKey   CredentialKind = "ssh_key"
)

// Environment tags supported on credentials.
const (
	EnvTagNone    = ""
	EnvTagDev     = "dev"
	EnvTagStaging = "staging"
	EnvTagProd    = "prod"
)

// Common sentinel errors returned by vault operations.
var (
	ErrNotFound         = errors.New("vault: credential not found")
	ErrInvalidInput     = errors.New("vault: invalid input")
	ErrWrongKind        = errors.New("vault: credential kind mismatch")
	ErrScopeDenied      = errors.New("vault: credential scope does not match workspace")
	ErrDomainMismatch   = errors.New("vault: credential does not match target domain")
	ErrAgentReadDenied  = errors.New("vault: agent read access is disabled for this password")
	ErrBlockedTarget    = errors.New("vault: target address is blocked by policy")
	ErrInvalidOTPAuth   = errors.New("vault: invalid otpauth URI")
	ErrInvalidSeed      = errors.New("vault: invalid TOTP Base32 seed")
	ErrCorruptVault     = errors.New("vault: encrypted vault file is corrupt or tampered")
	ErrKeyUnavailable   = errors.New("vault: encryption key unavailable")
	ErrDuplicateName    = errors.New("vault: credential name already exists")
	ErrKindChangeDenied = errors.New("vault: cannot change credential kind on update")
)

// CredentialRecord is the full persisted representation of a credential stored inside
// the AES-256-GCM encrypted vault envelope. Never serialize this type to MCP or logs.
type CredentialRecord struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Kind      CredentialKind `json:"kind"`
	Scope     string         `json:"scope"`
	EnvTag    string         `json:"envTag,omitempty"`
	Notes     string         `json:"notes,omitempty"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`

	// Secret fields (KindSecret)
	EnvVar          string `json:"envVar,omitempty"`
	Value           string `json:"value,omitempty"`
	AutoInjectShell bool   `json:"autoInjectShell,omitempty"`

	// Password fields (KindPassword)
	Domains          []string `json:"domains,omitempty"`
	Username         string   `json:"username,omitempty"`
	Password         string   `json:"password,omitempty"`
	LinkedAuthCodeID string   `json:"linkedAuthCodeId,omitempty"`
	AllowAgentRead   bool     `json:"allowAgentRead,omitempty"`

	// Auth code fields (KindAuthCode)
	Issuer    string `json:"issuer,omitempty"`
	Account   string `json:"account,omitempty"`
	Seed      string `json:"seed,omitempty"`
	Digits    int    `json:"digits,omitempty"`
	Period    int    `json:"period,omitempty"`
	Algorithm string `json:"algorithm,omitempty"`

	// SSH Key fields (KindSSHKey)
	SSHPrivateKey     string   `json:"sshPrivateKey,omitempty"`
	SSHPassphrase     string   `json:"sshPassphrase,omitempty"`
	SSHPublicKey      string   `json:"sshPublicKey,omitempty"`
	SSHKeyFingerprint string   `json:"sshKeyFingerprint,omitempty"`
	AllowedHosts      []string `json:"allowedHosts,omitempty"`
}

// CredentialInput is accepted by Store.Upsert when creating or updating a credential.
// When updating an existing ID, omitting or passing empty Value/Password/Seed/SSHPrivateKey
// preserves the currently stored encrypted secret. For KindSSHKey updates, when SSHPrivateKey
// is omitted and SSHPassphrase is empty, the existing passphrase is also preserved.
type CredentialInput struct {
	ID     string         `json:"id,omitempty"`
	Name   string         `json:"name"`
	Kind   CredentialKind `json:"kind"`
	Scope  string         `json:"scope,omitempty"`
	EnvTag string         `json:"envTag,omitempty"`
	Notes  string         `json:"notes,omitempty"`

	// Secret fields
	EnvVar          string `json:"envVar,omitempty"`
	Value           string `json:"value,omitempty"`
	AutoInjectShell bool   `json:"autoInjectShell,omitempty"`

	// Password fields
	Domains          []string `json:"domains,omitempty"`
	Username         string   `json:"username,omitempty"`
	Password         string   `json:"password,omitempty"`
	LinkedAuthCodeID string   `json:"linkedAuthCodeId,omitempty"`
	AllowAgentRead   bool     `json:"allowAgentRead,omitempty"`

	// Auth code fields
	Issuer    string `json:"issuer,omitempty"`
	Account   string `json:"account,omitempty"`
	Seed      string `json:"seed,omitempty"`
	Digits    int    `json:"digits,omitempty"`
	Period    int    `json:"period,omitempty"`
	Algorithm string `json:"algorithm,omitempty"`

	// SSH Key fields
	SSHPrivateKey string   `json:"sshPrivateKey,omitempty"`
	SSHPassphrase string   `json:"sshPassphrase,omitempty"`
	SSHPublicKey  string   `json:"sshPublicKey,omitempty"`
	AllowedHosts  []string `json:"allowedHosts,omitempty"`
}

// CredentialSummary exposes non-secret metadata safe for MCP tools and list views.
// It NEVER contains raw Value, Password, Seed, SSHPrivateKey, or SSHPassphrase fields.
type CredentialSummary struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Kind      CredentialKind `json:"kind"`
	Scope     string         `json:"scope"`
	EnvTag    string         `json:"envTag,omitempty"`
	Notes     string         `json:"notes,omitempty"`
	HasSecret bool           `json:"hasSecret"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`

	// Secret metadata
	EnvVar          string `json:"envVar,omitempty"`
	AutoInjectShell bool   `json:"autoInjectShell,omitempty"`

	// Password metadata
	Domains          []string `json:"domains,omitempty"`
	Username         string   `json:"username,omitempty"`
	LinkedAuthCodeID string   `json:"linkedAuthCodeId,omitempty"`
	AllowAgentRead   bool     `json:"allowAgentRead,omitempty"`

	// Auth code metadata
	Issuer    string `json:"issuer,omitempty"`
	Account   string `json:"account,omitempty"`
	Digits    int    `json:"digits,omitempty"`
	Period    int    `json:"period,omitempty"`
	Algorithm string `json:"algorithm,omitempty"`

	// SSH Key metadata
	SSHPublicKey      string   `json:"sshPublicKey,omitempty"`
	SSHKeyFingerprint string   `json:"sshKeyFingerprint,omitempty"`
	HasPassphrase     bool     `json:"hasPassphrase,omitempty"`
	AllowedHosts      []string `json:"allowedHosts,omitempty"`
}

// CredentialDetail includes secret material and MUST ONLY be returned to the local Wails UI,
// never over MCP.
type CredentialDetail struct {
	CredentialSummary
	Value         string `json:"value,omitempty"`
	Password      string `json:"password,omitempty"`
	Seed          string `json:"seed,omitempty"`
	SSHPrivateKey string `json:"sshPrivateKey,omitempty"`
	SSHPassphrase string `json:"sshPassphrase,omitempty"`
}

// ListFilter filters Store.List results.
type ListFilter struct {
	Kind   CredentialKind `json:"kind,omitempty"`
	Domain string         `json:"domain,omitempty"`
	Query  string         `json:"query,omitempty"`
	Scope  string         `json:"scope,omitempty"`
}

// OTPAuthParams holds parsed parameters from an otpauth://totp/... URI.
type OTPAuthParams struct {
	Issuer    string `json:"issuer"`
	Account   string `json:"account"`
	Seed      string `json:"seed"`
	Digits    int    `json:"digits"`
	Period    int    `json:"period"`
	Algorithm string `json:"algorithm"`
}

// AuthCodeResult is the response from Store.GetAuthCode and Store.PeekAuthCodeForUI.
// It never includes the Base32 seed.
type AuthCodeResult struct {
	CredentialID     string `json:"credentialId"`
	Name             string `json:"name"`
	Issuer           string `json:"issuer,omitempty"`
	Account          string `json:"account,omitempty"`
	Code             string `json:"code"`
	ExpiresInSeconds int    `json:"expiresInSeconds"`
	Period           int    `json:"period"`
}

// PasswordResult is returned by Store.GetPasswordForAgent only when both domain matching
// and allowAgentRead == true pass.
type PasswordResult struct {
	CredentialID     string `json:"credentialId"`
	Name             string `json:"name"`
	Host             string `json:"host"`
	Username         string `json:"username,omitempty"`
	Password         string `json:"password"`
	LinkedAuthCodeID string `json:"linkedAuthCodeId,omitempty"`
}

// AutofillLogin is returned ONLY to ApexCode's trusted internal browser control plane
// for blind origin-verified DOM autofill. Password is tagged json:"-" so accidental
// serialization can never leak it.
type AutofillLogin struct {
	CredentialID     string   `json:"credentialId"`
	CredentialName   string   `json:"credentialName"`
	MatchedDomain    string   `json:"matchedDomain"`
	Username         string   `json:"username"`
	Password         string   `json:"-"`
	LinkedAuthCodeID string   `json:"linkedAuthCodeId,omitempty"`
	AllowedDomains   []string `json:"allowedDomains"`
}

// EnvCredentialMaterial is returned ONLY to ApexCode's trusted internal environment transport
// (never over MCP, never to agents, never serialized to JSON).
type EnvCredentialMaterial struct {
	CredentialID   string         `json:"credentialId"`
	CredentialName string         `json:"credentialName"`
	Kind           CredentialKind `json:"kind"`
	Username       string         `json:"username,omitempty"`
	PrivateKey     string         `json:"-"` // KindSSHKey PEM material
	Passphrase     string         `json:"-"` // Optional KindSSHKey passphrase
	Password       string         `json:"-"` // KindPassword password
	SecretToken    string         `json:"-"` // KindSecret token (only for envexec:daemon when !AutoInjectShell)
}

// DomainMatchResult lists metadata-only credentials matching a target URL.
type DomainMatchResult struct {
	Host      string              `json:"host"`
	Valid     bool                `json:"valid"`
	Passwords []CredentialSummary `json:"passwords"`
	AuthCodes []CredentialSummary `json:"authCodes"`
}

// AuditEntry records a single vault access event without ever storing secret values.
type AuditEntry struct {
	ID             string         `json:"id"`
	Timestamp      time.Time      `json:"timestamp"`
	Action         string         `json:"action"`
	Outcome        string         `json:"outcome"`
	Caller         string         `json:"caller,omitempty"`
	CredentialID   string         `json:"credentialId,omitempty"`
	CredentialName string         `json:"credentialName,omitempty"`
	CredentialKind CredentialKind `json:"credentialKind,omitempty"`
	CredentialIDs  []string       `json:"credentialIds,omitempty"`
	Target         string         `json:"target,omitempty"`
	WorkspaceID    string         `json:"workspaceId,omitempty"`
	ScrubbedCount  int            `json:"scrubbedCount,omitempty"`
	Detail         string         `json:"detail,omitempty"`
}

// VaultStatus summarizes the current vault state and credential counts.
type VaultStatus struct {
	Initialized     bool   `json:"initialized"`
	StorageBackend  string `json:"storageBackend"`
	CredentialCount int    `json:"credentialCount"`
	SecretCount     int    `json:"secretCount"`
	PasswordCount   int    `json:"passwordCount"`
	AuthCodeCount   int    `json:"authCodeCount"`
	SSHKeyCount     int    `json:"sshKeyCount"`
}

// RunRequest configures Store.RunWithSecrets.
type RunRequest struct {
	Command       string          `json:"command"`
	Args          []string        `json:"args,omitempty"`
	Cwd           string          `json:"cwd,omitempty"`
	Secrets       []string        `json:"secrets,omitempty"`
	WorkspaceID   string          `json:"workspaceId,omitempty"`
	Timeout       time.Duration   `json:"timeout,omitempty"`
	Caller        string          `json:"caller,omitempty"`
	SandboxPolicy *sandbox.Policy `json:"-"`
}

// RunResult holds bounded, secret-scrubbed output from Store.RunWithSecrets.
type RunResult struct {
	ExitCode      int    `json:"exitCode"`
	Stdout        string `json:"stdout"`
	Stderr        string `json:"stderr"`
	TimedOut      bool   `json:"timedOut"`
	ScrubbedCount int    `json:"scrubbedCount"`
}

// HTTPRequest configures Store.HTTPWithSecrets.
type HTTPRequest struct {
	Method      string            `json:"method"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers,omitempty"`
	Body        string            `json:"body,omitempty"`
	Secrets     []string          `json:"secrets,omitempty"`
	WorkspaceID string            `json:"workspaceId,omitempty"`
	Caller      string            `json:"caller,omitempty"`
	Timeout     time.Duration     `json:"timeout,omitempty"`
}

// HTTPResult holds secret-scrubbed response data from Store.HTTPWithSecrets.
type HTTPResult struct {
	StatusCode    int               `json:"statusCode"`
	Headers       map[string]string `json:"headers"`
	Body          string            `json:"body"`
	ScrubbedCount int               `json:"scrubbedCount"`
}
