package ipc

import (
	"context"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/go/internal/services/legacyfile"
	"github.com/axonops/axonops-workbench/go/internal/services/vault"
)

// vaultAPI is the part of the Vault client the CQL channels use.
type vaultAPI interface {
	Credentials(ctx context.Context, s vault.Settings, token vault.Secret) (vault.Credentials, *vault.Lease, error)
}

// useVault reads the username and password of a connection from its Vault
// settings into req and returns the lease behind them, which the caller ends
// when the session or the test is over (the lease may be nil, and ending a nil
// one is fine).
//
// The token is the one typed for this call, else the one kept with the saved
// connection sc. The CA certificate is the one staged for this call, else the
// one kept with sc, else the file the Electron app saved the path of, which is
// read from sc's own settings and never from a path the page sends.
func (h *cqlHandlers) useVault(ctx context.Context, req *cqlai.ConnectRequest, sc *storedConnection, v vaultInfo, staged stagedContent, typed *typedCredentials) (*vault.Lease, error) {
	if h.vault == nil {
		return nil, cqlai.ErrUnsupported
	}
	var token, ca string
	if sc != nil {
		var err error
		if token, err = h.open(ctx, *sc, "vaultToken"); err != nil {
			return nil, err
		}
	}
	token = typed.vaultToken(token)
	if ca = staged.of(stageVaultCA); ca == "" && sc != nil {
		var err error
		if ca, err = h.open(ctx, *sc, "vaultCACert"); err != nil {
			return nil, err
		}
		if ca == "" && sc.Vault != nil && asLegacyPath(sc.Vault.CACert) {
			if ca, err = h.legacyContent(ctx, *sc, "vaultCACert", sc.Vault.CACert, legacyfile.Certificate); err != nil {
				return nil, err
			}
		}
	}
	creds, lease, err := h.vault.Credentials(ctx, vault.Settings{Addr: v.Addr, Path: v.Path, Namespace: v.Namespace, CAPEM: ca}, vault.Secret(token))
	if err != nil {
		return nil, err
	}
	req.Username, req.Password = creds.Username, creds.Password.Reveal()
	return lease, nil
}

// revokeLease ends a lease whatever became of the call that made it: the call's
// own context may be canceled or past its deadline by then.
func revokeLease(ctx context.Context, l *vault.Lease) {
	if l == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cqlCloseTimeout)
	defer cancel()
	l.Revoke(rctx)
}
