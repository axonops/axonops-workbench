package files

import (
	"path/filepath"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
)

// Names of the built-in roots.
const (
	RootWorkspaces    = "workspaces"
	RootLocalClusters = "localclusters"
	RootInternalData  = "internalData"
	RootLogs          = "logs"
	RootTemp          = "temp"
)

// DefaultRoots returns the roots of the app's data layout. Folder locations
// follow config.ResolveBase, as the Electron main process did:
// data/workspaces, data/localclusters and internal_data below it. logDir is
// the logging folder (read-only here, written only by the logging service)
// and tempDir a private folder created by the shell; either is left out when
// empty. config/ is not a root.
func DefaultRoots(goos string, packaged bool, appRoot, homeDir, logDir, tempDir string) []RootSpec {
	base := config.ResolveBase(goos, packaged, homeDir, appRoot)
	roots := []RootSpec{
		{Name: RootWorkspaces, Dir: filepath.Join(base, "data", "workspaces")},
		{Name: RootLocalClusters, Dir: filepath.Join(base, "data", "localclusters")},
		{Name: RootInternalData, Dir: filepath.Join(base, "internal_data"), Suffixes: []string{".blob"}},
	}
	if logDir != "" {
		roots = append(roots, RootSpec{Name: RootLogs, Dir: logDir, ReadOnly: true})
	}
	if tempDir != "" {
		roots = append(roots, RootSpec{Name: RootTemp, Dir: tempDir})
	}
	return roots
}
