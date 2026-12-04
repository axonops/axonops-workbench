//go:build !dev

package main

import (
	"io/fs"
	"strings"
	"testing"
)

// A packaged binary either has the staged renderer or says how to get it; it
// never starts with an empty window.
func TestAssetSource_StagedOrClearError(t *testing.T) {
	src, err := assetSource()
	if err != nil {
		if !strings.Contains(err.Error(), "make -C go release") {
			t.Fatalf("error does not say how to build: %v", err)
		}
		return
	}
	if src.root != "" {
		t.Fatalf("a packaged build reads a folder: %q", src.root)
	}
	if _, err := fs.Stat(src.fsys, embeddedEntry); err != nil {
		t.Fatal(err)
	}
}
