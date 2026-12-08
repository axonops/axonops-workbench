// Command winres writes the Windows resources of workbench.exe (icons,
// version information and manifest) as a COFF object the Go linker links in
// when it is named rsrc_windows_<arch>.syso next to the main package.
//
//	go run ./tools/winres -arch amd64 -version 1.2.3 \
//	  -icon ../renderer/assets/images/axonops-icon-256x256.ico \
//	  -out cmd/workbench/rsrc_windows_amd64.syso
//	go run ./tools/winres -check dist/workbench-windows-amd64/workbench.exe
//
// It uses the standard library only, so it runs where no resource compiler
// is installed.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "winres:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("winres", flag.ContinueOnError)
	arch := fs.String("arch", "amd64", "amd64 or arm64")
	version := fs.String("version", "", "release version, x.y.z[-suffix]")
	out := fs.String("out", "", "the .syso to write")
	check := fs.String("check", "", "instead of generating, verify this exe carries the icon, version and manifest")
	var icons list
	fs.Var(&icons, "icon", ".ico file (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *check != "" {
		if err := Check(*check); err != nil {
			return fmt.Errorf("%s: %w", *check, err)
		}
		return nil
	}
	if *version == "" || *out == "" || len(icons) == 0 {
		return fmt.Errorf("usage: winres -arch amd64|arm64 -version x.y.z -icon file.ico [-icon ...] -out file.syso")
	}
	v, err := ParseVersion(*version)
	if err != nil {
		return err
	}
	var raws [][]byte
	for _, p := range icons {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		raws = append(raws, b)
	}
	obj, err := Build(*arch, raws, v)
	if err != nil {
		return err
	}
	return os.WriteFile(*out, obj, 0o644)
}
