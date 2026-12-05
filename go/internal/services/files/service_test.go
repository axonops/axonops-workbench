package files

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func exportedMethods(v any) []string {
	t := reflect.TypeOf(v)
	var names []string
	for i := 0; i < t.NumMethod(); i++ {
		names = append(names, t.Method(i).Name)
	}
	slices.Sort(names)
	return names
}

func TestService_BoundSurface(t *testing.T) {
	want := []string{
		"AdoptFolder", "AppendText", "ChooseFolder", "ChooseOpenFile", "ChooseSaveFile", "Copy", "Exists",
		"ExportFile", "ExportTree", "ImportFile", "ImportTree", "List", "Mkdir", "ReadBytes",
		"ReadGrantBytes", "ReadGrantText", "ReadText", "Remove", "RemoveTree", "Rename", "Roots",
		"Stat", "StatGrant", "WriteBytes", "WriteGrantBytes", "WriteGrantText", "WriteText",
	}
	if got := exportedMethods(&Service{}); !slices.Equal(got, want) {
		t.Fatalf("methods bound to the webview = %v, want %v", got, want)
	}
}

// No method of the bound type may take a path-like absolute argument by
// design, or hand one back: the only strings in and out are names, relative
// paths, tokens and content.
func TestService_NoMethodReturnsAnAbsolutePathField(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeOf(Info{}), reflect.TypeOf(Grant{}), reflect.TypeOf(RootInfo{})} {
		for i := 0; i < typ.NumField(); i++ {
			if n := strings.ToLower(typ.Field(i).Name); strings.Contains(n, "path") || strings.Contains(n, "dir") {
				t.Errorf("%s.%s looks like a path", typ.Name(), typ.Field(i).Name)
			}
		}
	}
}

func TestService_DoesNotEmbedManager(t *testing.T) {
	typ := reflect.TypeOf(Service{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Anonymous {
			t.Fatalf("Service embeds %s", typ.Field(i).Type)
		}
	}
}

func TestService_ErrorsAreBareSentinels(t *testing.T) {
	e := newEnv(t, Limits{MaxFileBytes: 4})
	ctx := context.Background()
	e.put("secret-name.txt", "12345")
	e.m.beforeRename = nil
	cases := map[string]struct {
		err  error
		want error
	}{}
	_, err := e.svc.ReadText(ctx, "ws", "missing-file.txt")
	cases["notfound"] = struct{ err, want error }{err, ErrNotFound}
	_, err = e.svc.ReadText(ctx, "ws", "secret-name.txt")
	cases["toolarge"] = struct{ err, want error }{err, ErrTooLarge}
	_, err = e.svc.ReadText(ctx, "nope", "x")
	cases["root"] = struct{ err, want error }{err, ErrUnknownRoot}
	_, err = e.svc.ReadText(ctx, "ws", "../x")
	cases["path"] = struct{ err, want error }{err, ErrInvalidPath}
	cases["readonly"] = struct{ err, want error }{e.svc.WriteText(ctx, "logs", "x", ""), ErrReadOnly}
	cases["grant"] = struct{ err, want error }{e.svc.WriteGrantText(ctx, "bogus", ""), ErrGrant}
	e.m.beforeRename = func() error { return errors.New(e.dir + " exploded") }
	cases["io"] = struct{ err, want error }{e.svc.WriteText(ctx, "ws", "n.txt", "ab"), ErrIO}
	for name, c := range cases {
		if c.err != c.want { // identical value, not merely wrapping it
			t.Errorf("%s: err = %v, want exactly %v", name, c.err, c.want)
		}
		if c.err != nil && strings.Contains(c.err.Error(), e.dir) {
			t.Errorf("%s: error leaks a path: %v", name, c.err)
		}
	}
}

func TestService_RoundTrip(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	if err := e.svc.Mkdir(ctx, "ws", "w1"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.WriteText(ctx, "ws", "w1/connections.json", `{"a":1}`); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AppendText(ctx, "ws", "w1/connections.json", "\n"); err != nil {
		t.Fatal(err)
	}
	s, err := e.svc.ReadText(ctx, "ws", "w1/connections.json")
	if err != nil || s != "{\"a\":1}\n" {
		t.Fatalf("ReadText = %q, %v", s, err)
	}
	if ok, _ := e.svc.Exists(ctx, "ws", "w1/connections.json"); !ok {
		t.Fatal("Exists")
	}
	l, err := e.svc.List(ctx, "ws", "w1")
	if err != nil || len(l) != 1 {
		t.Fatalf("List = %v, %v", l, err)
	}
	roots, err := e.svc.Roots(ctx)
	if err != nil || len(roots) != 3 || roots[0].Name != "blobs" || !roots[2].ReadOnly && roots[2].Name == "logs" {
		t.Fatalf("Roots = %+v, %v", roots, err)
	}
	if err := e.svc.RemoveTree(ctx, "ws", "w1"); err != nil {
		t.Fatal(err)
	}
}

func TestPublic_Mapping(t *testing.T) {
	if public(nil) != nil {
		t.Fatal("nil")
	}
	if got := public(context.Canceled); got != context.Canceled {
		t.Fatal(got)
	}
	if got := public(errors.New("/home/u/secret: boom")); got != ErrIO {
		t.Fatal(got)
	}
	if got := public(errors.Join(ErrExists, errors.New("x"))); got != ErrExists {
		t.Fatal(got)
	}
}
