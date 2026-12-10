package keychain

import (
	"errors"
	"syscall"

	"github.com/danieljoos/wincred"
)

// windowsBackend calls the Credential Manager directly: go-keyring names
// targets "service:user" while keytar and the key generator do not (see
// winTarget).
type windowsBackend struct{}

func platformBackend() backend { return windowsBackend{} }

func (windowsBackend) get(service, account string) (string, error) {
	cred, err := wincred.GetGenericCredential(winTarget(service, account))
	if err != nil {
		if errors.Is(err, syscall.ERROR_NOT_FOUND) {
			return "", errAbsent
		}
		return "", err
	}
	return string(cred.CredentialBlob), nil
}

func (windowsBackend) set(service, account, value string) error {
	if exceedsWindowsBlob(value) {
		return errTooBig
	}
	cred := wincred.NewGenericCredential(winTarget(service, account))
	cred.UserName = account
	cred.CredentialBlob = []byte(value)
	if isKeyPairService(service) {
		cred.Persist = wincred.PersistLocalMachine // as the key generator
	} else {
		cred.Persist = wincred.PersistEnterprise // as keytar
	}
	return cred.Write()
}

func (windowsBackend) delete(service, account string) error {
	cred, err := wincred.GetGenericCredential(winTarget(service, account))
	if err != nil {
		if errors.Is(err, syscall.ERROR_NOT_FOUND) {
			return nil
		}
		return err
	}
	if err := cred.Delete(); err != nil && !errors.Is(err, syscall.ERROR_NOT_FOUND) {
		return err
	}
	return nil
}
