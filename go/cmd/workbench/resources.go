package main

import (
	"path/filepath"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// knownHostsPath is where trusted SSH host keys are kept: in the config
// folder, which is not a files root, so the webview cannot reach it.
func knownHostsPath(cfgPath string) string {
	return filepath.Join(filepath.Dir(cfgPath), "ssh_known_hosts")
}

// creditsPath locates the credits database shipped with the app. A
// development run reads the source tree's data/credits.db; a packaged build
// expects data/credits.db next to the executable (Electron shipped it as an
// extra resource). Inside a macOS bundle the file is in Contents/Resources,
// because a data file in Contents/MacOS would have to be signed as code.
// A missing file only makes the About credits report ErrNotFound.
func creditsPath(packaged bool, appRoot, exeDir string) string {
	if !packaged {
		return filepath.Join(appRoot, "data", "credits.db")
	}
	if filepath.Base(exeDir) == "MacOS" && filepath.Base(filepath.Dir(exeDir)) == "Contents" {
		return filepath.Join(filepath.Dir(exeDir), "Resources", "data", "credits.db")
	}
	return filepath.Join(exeDir, "data", "credits.db")
}

// dataBase is the folder that holds the data folder of the default workspaces
// (<base>/data/workspaces), taken from the roots the files service uses. The
// renderer is sent it as the extra-resources path and shows the default
// workspaces folder from it. It is empty when the roots have no such layout.
func dataBase(roots []files.RootSpec) string {
	for _, r := range roots {
		if r.Name != files.RootWorkspaces {
			continue
		}
		data := filepath.Dir(r.Dir)
		if filepath.Base(r.Dir) != "workspaces" || filepath.Base(data) != "data" {
			return ""
		}
		return filepath.Dir(data)
	}
	return ""
}
