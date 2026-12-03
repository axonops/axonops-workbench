package main

import "path/filepath"

// knownHostsPath is where trusted SSH host keys are kept: in the config
// folder, which is not a files root, so the webview cannot reach it.
func knownHostsPath(cfgPath string) string {
	return filepath.Join(filepath.Dir(cfgPath), "ssh_known_hosts")
}

// creditsPath locates the credits database shipped with the app. A
// development run reads the source tree's data/credits.db; a packaged build
// expects data/credits.db next to the executable (Electron shipped it as an
// extra resource). Where the Wails packaging puts it is still to be decided;
// a missing file only makes the About credits report ErrNotFound.
func creditsPath(packaged bool, appRoot, exeDir string) string {
	if !packaged {
		return filepath.Join(appRoot, "data", "credits.db")
	}
	return filepath.Join(exeDir, "data", "credits.db")
}
