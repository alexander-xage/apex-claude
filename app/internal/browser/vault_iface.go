package browser

import (
	"context"

	"apex/app/internal/vault"
)

// VaultProvider abstracts the subset of *vault.Store methods required by the
// browser control plane. *vault.Store satisfies this interface directly.
type VaultProvider interface {
	ResolveLoginForAutofill(idOrNameOrDomain, verifiedOriginURL, caller string) (vault.AutofillLogin, error)
	GetAuthCode(ctx context.Context, idOrNameOrDomain, rawURL, caller string, minRemainingSec int) (vault.AuthCodeResult, error)
	ResolveForDomain(rawURL string) vault.DomainMatchResult
	RecordSecurityAudit(action, outcome, caller, credID, credName, target, detail string)
}

var _ VaultProvider = (*vault.Store)(nil)
