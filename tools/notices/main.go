// Command notices writes THIRD-PARTY-NOTICES.txt for a release: the licence
// texts of the Go modules linked into the binary, of the npm packages in the
// renderer bundles and in the staged renderer tree, and the licence headers of
// the scripts vendored under renderer/js/external.
//
//	go run ./tools/notices -modules dist/workbench-linux-amd64/go-modules.txt \
//	  -npm dist/bundle-packages.txt -staged cmd/workbench/embedded/node_modules \
//	  -vendored renderer/js/external -out dist/workbench-linux-amd64/THIRD-PARTY-NOTICES.txt
//
// The module folders come from `go list -m -json all`, so the module cache
// filled by the build is enough and no network is used. A Go module or npm package without a licence
// file or licence field fails the run: a release must not ship without one.
// It uses the standard library only, and the output depends only on its inputs.
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("notices", flag.ContinueOnError)
	modules := fs.String("modules", "", "go-modules.txt of the binary (go version -m)")
	npm := fs.String("npm", "", "bundled npm package folders, one per line (tools/bundle/build.mjs)")
	staged := fs.String("staged", "", "staged node_modules folder of the embedded renderer")
	vendored := fs.String("vendored", "", "folder of vendored scripts (renderer/js/external)")
	vendoredList := fs.String("vendored-list", "", "licences of the vendored scripts without a header (tools/notices/vendored.txt)")
	root := fs.String("root", ".", "folder the paths in -npm are relative to")
	nodeModules := fs.String("node-modules", "node_modules", "installed packages; the staged ones are read from here")
	goCmd := fs.String("go", envOr("GO", "go"), "go command")
	moduleRoot := fs.String("module-root", ".", "folder of the main Go module")
	out := fs.String("out", "", "file to write")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *modules == "" || *out == "" {
		return fmt.Errorf("-modules and -out are required")
	}

	mods, err := readModules(*modules)
	if err != nil {
		return err
	}
	goEntries, err := goNotices(*goCmd, *moduleRoot, mods)
	if err != nil {
		return err
	}
	npmDirs, err := npmFolders(*npm, *root, *staged, *nodeModules)
	if err != nil {
		return err
	}
	npmEntries, err := npmNotices(npmDirs)
	if err != nil {
		return err
	}
	var vendorEntries []entry
	if *vendored != "" {
		known, err := readKnown(*vendoredList)
		if err != nil {
			return err
		}
		if vendorEntries, err = vendoredNotices(*vendored, known); err != nil {
			return err
		}
	}
	return os.WriteFile(*out, render(goEntries, npmEntries, vendorEntries), 0o644)
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
