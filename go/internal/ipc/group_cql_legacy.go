package ipc

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/legacyfile"
)

// A connection saved by the Electron app names its SSH key file by path (the
// encrypted path is the stored key) and its TLS files by path in the [ssl]
// part of cqlsh.rc. The paths are read from the stored record when the
// connection is tested or opened; the content is encrypted and kept like a
// picked file, so a path is read once.

var (
	// errLegacyGone is returned when a file the connection was saved with is no
	// longer there.
	errLegacyGone = errors.New("ipc: a file saved with the connection is gone")
	// errLegacyUnusable is returned when such a file may not be read or is not
	// the kind of file it should be.
	errLegacyUnusable = errors.New("ipc: a file saved with the connection cannot be used")
)

// legacyReader is the part of legacyfile.Reader the channels use.
type legacyReader interface {
	Read(path string, kind legacyfile.Kind) (string, error)
}

// secretKeeper is implemented by a connection source that can keep a
// credential it was given the plain text of.
type secretKeeper interface {
	keepSecret(ctx context.Context, sc storedConnection, name, plain string) error
}

// legacyContent reads the file at path for the stored credential name and
// keeps its content. Keeping it can fail; the content is still good for this
// call.
func (h *cqlHandlers) legacyContent(ctx context.Context, sc storedConnection, name, path string, kind legacyfile.Kind) (string, error) {
	if h.legacy == nil {
		return "", errLegacyUnusable
	}
	content, err := h.legacy.Read(path, kind)
	switch {
	case err == nil:
	case errors.Is(err, legacyfile.ErrNotFound):
		return "", errLegacyGone
	default:
		return "", errLegacyUnusable
	}
	if k, ok := h.store.(secretKeeper); ok && sc.ID != "" {
		_ = k.keepSecret(ctx, sc, name, content)
	}
	return content, nil
}

// asLegacyPath says whether a stored value or an rc option is the path of a
// file: an absolute one. A bare file name or other text is not read.
func asLegacyPath(v string) bool { return v != "" && filepath.IsAbs(v) }

// keepSecret encrypts plain and keeps it as the credential name of the
// connection, when the credential is still what sc saw: an edit made meanwhile
// is not overwritten.
func (s *connectionStore) keepSecret(ctx context.Context, sc storedConnection, name, plain string) error {
	if !fileSecrets[name] || checkConnFolder(sc.Folder) != nil || !connectionIDRe.MatchString(sc.ID) {
		return ErrConnectionSecrets
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := s.workspaceLoc(ctx, sc.WorkspaceID)
	if err != nil {
		return err
	}
	base := loc.sub(sc.Folder)
	stored, ok := s.storedSecrets(ctx, base, sc.ID)
	if !ok || stored[name] != sc.Secrets[name] {
		return ErrConnectionSecrets
	}
	c, err := s.encrypt(ctx, plain)
	if err != nil {
		return err
	}
	stored[name] = c
	for _, v := range stored {
		if !crypto.LooksEncrypted(v) {
			return ErrConnectionSecrets // an unencrypted value is for the list to deal with
		}
	}
	return s.putSecrets(ctx, base, sc.ID, stored)
}

func (s sandboxSource) keepSecret(ctx context.Context, sc storedConnection, name, plain string) error {
	if k, ok := s.inner.(secretKeeper); ok {
		return k.keepSecret(ctx, sc, name, plain)
	}
	return ErrConnectionSecrets
}
