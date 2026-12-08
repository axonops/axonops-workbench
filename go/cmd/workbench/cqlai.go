package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/sshtunnel"
)

// tunnelPorts lets the cqlai service resolve an SSH tunnel ID to the local
// port it listens on, once the tunnel is open.
type tunnelPorts struct {
	m *sshtunnel.Manager
}

func (t tunnelPorts) LocalPort(ctx context.Context, id string) (int, error) {
	st, err := t.m.Status(ctx, id)
	if err != nil {
		return 0, err
	}
	if st.State != sshtunnel.StateOpen {
		return 0, errors.New("tunnel not open")
	}
	return st.LocalPort, nil
}

// newCQLDriver makes the cqlai driver with a private folder of its own. The
// folder holds the driver's config file and, while a TLS connection is being
// made, its private key, so it must be out of the webview's reach: it is a
// sibling of the files service's temp folder (named like it, so a folder left
// by a killed run is swept with the others), never inside a files root. It
// returns the folder that holds the driver's, and the cleanup of both.
func newCQLDriver(roots []files.RootSpec) (drv *cqlai.CQLAIDriver, home string, cleanup func(), err error) {
	home, err = os.MkdirTemp("", tempPrefix)
	if err != nil {
		return nil, "", nil, err
	}
	if root, in := insideAnyRoot(home, roots); in {
		_ = os.RemoveAll(home)
		return nil, "", nil, fmt.Errorf("cqlai: private folder is inside the files root %q", root)
	}
	drv, err = cqlai.NewDriver(home)
	if err != nil {
		_ = os.RemoveAll(home)
		return nil, "", nil, err
	}
	return drv, home, func() {
		_ = drv.Close()
		_ = os.RemoveAll(home)
	}, nil
}

// insideAnyRoot reports whether dir is a files root or lies under one, and
// which. Links are resolved on both sides.
func insideAnyRoot(dir string, roots []files.RootSpec) (string, bool) {
	d := realPath(dir)
	for _, r := range roots {
		if r.Dir == "" {
			continue
		}
		rel, err := filepath.Rel(realPath(r.Dir), d)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return r.Name, true
		}
	}
	return "", false
}

// realPath is p made absolute with links resolved; for a path that does not
// exist yet, the nearest existing ancestor is resolved.
func realPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	rest := ""
	for cur := abs; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}
