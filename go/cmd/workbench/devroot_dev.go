//go:build dev

package main

import "os"

// devRoot points at the source tree for development runs. It only exists in
// builds made with -tags dev, so a packaged binary cannot be redirected by
// its environment.
func devRoot() string { return os.Getenv(devRootEnv) }
