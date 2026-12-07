package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/toolpaths"
)

type fakeToolPaths struct {
	tools   []toolpaths.Tool
	res     toolpaths.AddResult
	err     error
	adds    [][2]string
	removes [][2]string
}

func (f *fakeToolPaths) List(context.Context) ([]toolpaths.Tool, error) { return f.tools, f.err }

func (f *fakeToolPaths) Add(_ context.Context, tool, grant string) (toolpaths.AddResult, error) {
	f.adds = append(f.adds, [2]string{tool, grant})
	return f.res, f.err
}

func (f *fakeToolPaths) Remove(_ context.Context, tool, id string) ([]toolpaths.Tool, error) {
	f.removes = append(f.removes, [2]string{tool, id})
	return f.tools, f.err
}

func TestToolPaths_GetAddRemoveAnswerWithTheServiceResult(t *testing.T) {
	tools := []toolpaths.Tool{{Tool: "docker", Folders: []toolpaths.Entry{{ID: "0123456789abcdef", Path: "/opt/bin", Status: toolpaths.StatusOK}}}}
	f := &fakeToolPaths{tools: tools, res: toolpaths.AddResult{Status: toolpaths.StatusNoTool, Tools: tools}}
	svc := serviceOf(t, WindowMain, toolPathsEntries(f))
	ctx := context.Background()

	got, err := svc.Invoke(ctx, ToolPathsGet, nil)
	if err != nil || !reflect.DeepEqual(got, tools) {
		t.Fatalf("get: %v %v", got, err)
	}
	got, err = svc.Invoke(ctx, ToolPathsAdd, json.RawMessage(`{"tool":"podman","grant":"`+grantTok+`"}`))
	if err != nil || !reflect.DeepEqual(got, f.res) || f.adds[0] != [2]string{"podman", grantTok} {
		t.Fatalf("add: %v %v %v", got, err, f.adds)
	}
	got, err = svc.Invoke(ctx, ToolPathsRemove, json.RawMessage(`{"tool":"docker","id":"0123456789abcdef"}`))
	if err != nil || !reflect.DeepEqual(got, tools) || f.removes[0] != [2]string{"docker", "0123456789abcdef"} {
		t.Fatalf("remove: %v %v %v", got, err, f.removes)
	}
}

func TestToolPaths_NoChannelTakesAPath(t *testing.T) {
	f := &fakeToolPaths{}
	svc := serviceOf(t, WindowMain, toolPathsEntries(f))
	ctx := context.Background()
	for name, c := range map[string]struct{ channel, body string }{
		"add with a path":             {ToolPathsAdd, `{"tool":"docker","path":"/opt/bin"}`},
		"add with a path as a grant":  {ToolPathsAdd, `{"tool":"docker","grant":"/opt/bin"}`},
		"add with both":               {ToolPathsAdd, `{"tool":"docker","grant":"` + grantTok + `","path":"/opt/bin"}`},
		"add without a grant":         {ToolPathsAdd, `{"tool":"docker"}`},
		"add with a long grant":       {ToolPathsAdd, `{"tool":"docker","grant":"` + strings.Repeat("a", 130) + `"}`},
		"remove with a path":          {ToolPathsRemove, `{"tool":"docker","path":"/opt/bin"}`},
		"remove with a path as an id": {ToolPathsRemove, `{"tool":"docker","id":"/opt/bin","path":"x"}`},
		"get with a payload":          {ToolPathsGet, `{"path":"/opt/bin"}`},
		"not an object":               {ToolPathsAdd, `"/opt/bin"`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := svc.Invoke(ctx, c.channel, json.RawMessage(c.body)); !errors.Is(err, ErrBadPayload) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if len(f.adds)+len(f.removes) != 0 {
		t.Fatalf("a refused call reached the service: %v %v", f.adds, f.removes)
	}
}

func TestToolPaths_ServiceInputErrorsAreBadPayloads(t *testing.T) {
	f := &fakeToolPaths{err: toolpaths.ErrInvalidInput}
	svc := serviceOf(t, WindowMain, toolPathsEntries(f))
	ctx := context.Background()
	if _, err := svc.Invoke(ctx, ToolPathsAdd, json.RawMessage(`{"tool":"evil","grant":"`+grantTok+`"}`)); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("add: %v", err)
	}
	if _, err := svc.Invoke(ctx, ToolPathsRemove, json.RawMessage(`{"tool":"evil","id":"x"}`)); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("remove: %v", err)
	}
}

func TestToolPaths_OnlyTheMainWindow(t *testing.T) {
	for _, w := range []string{WindowIntro, "", "other"} {
		f := &fakeToolPaths{}
		svc := serviceOf(t, w, toolPathsEntries(f))
		for _, c := range []struct{ channel, body string }{
			{ToolPathsGet, ``},
			{ToolPathsAdd, `{"tool":"docker","grant":"` + grantTok + `"}`},
			{ToolPathsRemove, `{"tool":"docker","id":"0123456789abcdef"}`},
		} {
			if _, err := svc.Invoke(context.Background(), c.channel, json.RawMessage(c.body)); !errors.Is(err, ErrForbiddenWindow) {
				t.Errorf("window %q %s: %v", w, c.channel, err)
			}
		}
		if len(f.adds)+len(f.removes) != 0 {
			t.Errorf("window %q reached the service", w)
		}
	}
}

func TestToolPaths_WithoutAServiceTheChannelsFail(t *testing.T) {
	svc := serviceOf(t, WindowMain, toolPathsEntries(nil))
	for _, c := range []struct{ channel, body string }{
		{ToolPathsGet, ``},
		{ToolPathsAdd, `{"tool":"docker","grant":"` + grantTok + `"}`},
		{ToolPathsRemove, `{"tool":"docker","id":"0123456789abcdef"}`},
	} {
		if _, err := svc.Invoke(context.Background(), c.channel, json.RawMessage(c.body)); !errors.Is(err, errToolPathsUnavailable) {
			t.Errorf("%s: %v", c.channel, err)
		}
	}
}

func TestToolPaths_TargetsAreRealMethods(t *testing.T) {
	var specs []Spec
	for _, e := range toolPathsEntries(nil) {
		specs = append(specs, e.Spec())
	}
	services := map[string]reflect.Type{"toolpaths": reflect.TypeFor[*toolpaths.Service]()}
	if p := CheckTargets(specs, services); len(p) != 0 {
		t.Fatal(p)
	}
}
