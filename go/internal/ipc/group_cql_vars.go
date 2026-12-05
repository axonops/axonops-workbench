package ipc

import (
	"context"
	"errors"
	"sync"

	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/variables"
)

// The variables of Settings are expanded where a connection is used: the
// options of its cqlsh.rc that a session reads (host, port, TLS options and
// file paths), the host and port of its tunnel and its stored credentials. The
// two documents are read from the keychain once per call, and only when a
// placeholder is found.

// errVariablesStore is returned when the saved variables cannot be fetched.
var errVariablesStore = errors.New("ipc: saved variables unavailable")

// variableLoader returns the user's variables.
type variableLoader interface {
	load(ctx context.Context) (*variables.Set, error)
}

type keychainVariables struct{ kc keychainAPI }

func (k keychainVariables) load(ctx context.Context) (*variables.Set, error) {
	get := func(slot string) (string, error) {
		v, err := k.kc.Get(ctx, slot, "")
		switch {
		case err == nil:
			return v, nil
		case errors.Is(err, keychain.ErrNotFound):
			return "", nil
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return "", err
		}
		return "", errVariablesStore
	}
	manifest, err := get(keychain.SlotVarsManifest)
	if err != nil {
		return nil, err
	}
	values, err := get(keychain.SlotVarsValues)
	if err != nil {
		return nil, err
	}
	return variables.Parse(manifest, values)
}

// expander expands placeholders for one workspace during one call. A nil
// expander, or one with no loader, finds no variables.
type expander struct {
	ctx    context.Context
	ws     string
	loader variableLoader

	once sync.Once
	set  *variables.Set
	err  error
}

func (h *cqlHandlers) newExpander(ctx context.Context, workspaceID string) *expander {
	return &expander{ctx: ctx, ws: workspaceID, loader: h.vars}
}

func (x *expander) get() (*variables.Set, error) {
	x.once.Do(func() {
		if x.loader != nil {
			x.set, x.err = x.loader.load(x.ctx)
		}
	})
	return x.set, x.err
}

// strict expands text and fails when it names a variable that is not defined.
func (x *expander) strict(text string) (string, error) {
	if x == nil || !variables.Has(text) {
		return text, nil
	}
	set, err := x.get()
	if err != nil {
		return "", err
	}
	return set.Expand(x.ws, text)
}

// lenient expands the variables that are defined and leaves other text alone:
// a password may hold "${" without meaning a variable. A variable that cannot
// be loaded still fails.
func (x *expander) lenient(text string) (string, error) {
	if x == nil || !variables.Has(text) {
		return text, nil
	}
	set, err := x.get()
	if err != nil {
		return "", err
	}
	return set.ExpandKnown(x.ws, text)
}

// expandStrict is parseRCWith's argument for an expander that may be nil.
func (x *expander) expandStrict() func(string) (string, error) {
	if x == nil {
		return nil
	}
	return x.strict
}
