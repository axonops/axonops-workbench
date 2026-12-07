//go:build !linux && !windows && !darwin

package keychain

import "errors"

var errNoKeychain = errors.New("keychain: unsupported platform")

type noBackend struct{}

func platformBackend() backend { return noBackend{} }

func (noBackend) get(string, string) (string, error) { return "", errNoKeychain }
func (noBackend) set(string, string, string) error   { return errNoKeychain }
func (noBackend) delete(string, string) error        { return errNoKeychain }
