//go:build bdd && !unix

package bdd_test

import "github.com/cucumber/godog"

// Named pipes do not exist here; the scenario is skipped, not failed.
func mkfifo(string) error { return godog.ErrSkip }
