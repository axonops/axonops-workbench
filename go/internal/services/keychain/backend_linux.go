package keychain

import (
	"errors"

	dbus "github.com/godbus/dbus/v5"
	ss "github.com/zalando/go-keyring/secret_service"
)

// linuxBackend talks to the Secret Service over the session bus, with the
// attributes keytar (libsecret) and the key generator use (see ssAttributes).
// go-keyring's own Get/Set use "username" for every entry, which keytar
// cannot see.
type linuxBackend struct{}

func platformBackend() backend { return linuxBackend{} }

// schemaAttr is added by libsecret to every lookup made with a schema, so
// items written here carry it for the Electron app to find them.
const schemaAttr, schemaName = "xdg:schema", "org.freedesktop.Secret.Generic"

func find(svc *ss.SecretService, service, account string) ([]dbus.ObjectPath, error) {
	c := svc.GetLoginCollection()
	if err := svc.Unlock(c.Path()); err != nil {
		return nil, err
	}
	return svc.SearchItems(c, ssAttributes(service, account))
}

func (linuxBackend) get(service, account string) (string, error) {
	svc, err := ss.NewSecretService()
	if err != nil {
		return "", err
	}
	items, err := find(svc, service, account)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", errAbsent
	}
	session, err := svc.OpenSession()
	if err != nil {
		return "", err
	}
	defer svc.Close(session)
	item := items[0]
	if err := svc.Unlock(item); err != nil {
		return "", err
	}
	secret, err := svc.GetSecret(item, session.Path())
	if err != nil {
		return "", err
	}
	return string(secret.Value), nil
}

func (linuxBackend) set(service, account, value string) error {
	svc, err := ss.NewSecretService()
	if err != nil {
		return err
	}
	session, err := svc.OpenSession()
	if err != nil {
		return err
	}
	defer svc.Close(session)
	c := svc.GetLoginCollection()
	if err := svc.Unlock(c.Path()); err != nil {
		return err
	}
	attrs := ssAttributes(service, account)
	attrs[schemaAttr] = schemaName
	// CreateItem replaces an item that has the same attributes.
	if err := svc.CreateItem(c, ssLabel(service, account), attrs, ss.NewSecret(session.Path(), value)); err != nil {
		return err
	}
	// Upstream handlePrompt discards whether the user dismissed the prompt, so
	// CreateItem returns nil even when nothing was stored. Read the value back.
	got, err := linuxBackend{}.get(service, account)
	if err != nil {
		return err
	}
	if got != value {
		return errNotStored
	}
	return nil
}

// errNotStored reports a Set that returned success but left a different value.
var errNotStored = errors.New("keychain: value not stored")

func (linuxBackend) delete(service, account string) error {
	svc, err := ss.NewSecretService()
	if err != nil {
		return err
	}
	items, err := find(svc, service, account)
	if err != nil {
		return err
	}
	for _, it := range items {
		if err := svc.Delete(it); err != nil {
			return err
		}
	}
	return nil
}
