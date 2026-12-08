//go:build !cqlai_public

package cqlai

import "context"

// CQLAIDriver is the placeholder used when the package is built without the
// cqlai_public tag: the application starts, and Connect fails with
// ErrUnsupported. Build with -tags cqlai_public (see the package
// documentation) to use github.com/axonops/cqlai/pkg/db.
type CQLAIDriver struct{}

// NewDriver returns the placeholder driver.
func NewDriver(string) (*CQLAIDriver, error) { return &CQLAIDriver{}, nil }

// Open implements Driver.
func (*CQLAIDriver) Open(context.Context, ConnectParams) (Session, error) {
	return nil, ErrUnsupported
}

// Close implements the cleanup real.go's driver has.
func (*CQLAIDriver) Close() error { return nil }
