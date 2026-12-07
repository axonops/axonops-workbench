package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// ensureConfigDir creates the directory that holds the config file, and its
// missing parents, with mode 0700. Existing directories are left as they are.
// Seeding the file itself is not done here.
func ensureConfigDir(configPath string) error {
	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	return nil
}
