package keychain

import (
	"errors"

	keyring "github.com/zalando/go-keyring"
)

// darwinBackend uses go-keyring, which drives /usr/bin/security with the same
// service and account names keytar uses.
type darwinBackend struct{}

func platformBackend() backend { return darwinBackend{} }

func (darwinBackend) get(service, account string) (string, error) {
	v, err := keyring.Get(service, account)
	if err != nil {
		return "", mapKeyringErr(err)
	}
	return decodeSecurityHex(v), nil
}

func (darwinBackend) set(service, account, value string) error {
	// go-keyring leaks its child process when it rejects a large value.
	if keyringSetTooBig(service, account, value) {
		return errTooBig
	}
	return mapKeyringErr(keyring.Set(service, account, value))
}

func (darwinBackend) delete(service, account string) error {
	err := keyring.Delete(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return mapKeyringErr(err)
}

func mapKeyringErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, keyring.ErrNotFound):
		return errAbsent
	case errors.Is(err, keyring.ErrSetDataTooBig):
		return errTooBig
	default:
		return err
	}
}
