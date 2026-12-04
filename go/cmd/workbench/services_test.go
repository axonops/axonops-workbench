package main

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

func TestBoundServices_ExactlyTheIPCService(t *testing.T) {
	svc := ipc.NewService(&ipc.Registry{})
	got := boundServices(svc)
	if len(got) != 1 {
		t.Fatalf("%d bound services, want exactly 1", len(got))
	}
	if inst, ok := got[0].Instance().(*ipc.Service); !ok || inst != svc {
		t.Fatalf("the bound service is %T, want the *ipc.Service", got[0].Instance())
	}
}

// Binding goes through boundServices only. A second NewService or
// RegisterService call in a build that is not the probe would bind another
// service to every page.
func TestBinding_OnlyInServicesGo(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "services.go" || probeOnly(t, name) {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fun := call.Fun
			if ix, isIx := fun.(*ast.IndexExpr); isIx { // application.NewService[T](...)
				fun = ix.X
			}
			sel, ok := fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, _ := sel.X.(*ast.Ident)
			binds := sel.Sel.Name == "RegisterService" ||
				pkg != nil && pkg.Name == "application" && (sel.Sel.Name == "NewService" || sel.Sel.Name == "NewServiceWithOptions")
			if binds {
				t.Errorf("%s: %s binds a service outside services.go", fset.Position(call.Pos()), sel.Sel.Name)
			}
			return true
		})
	}
}

// probeOnly reports whether the file is built only with the probe tag.
func probeOnly(t *testing.T, name string) bool {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !constraint.IsGoBuild(line) {
			continue
		}
		expr, err := constraint.Parse(line)
		if err != nil {
			t.Fatal(err)
		}
		// Built with the probe tag and without it? Then it is not probe-only.
		return expr.Eval(func(tag string) bool { return tag == "probe" }) &&
			!expr.Eval(func(string) bool { return false })
	}
	return false
}
