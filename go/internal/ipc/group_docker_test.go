package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/docker"
)

type fakeDocker struct {
	calls   []string
	folder  string
	keep    bool
	created docker.CreateRequest
	err     error
	result  docker.Result
	projs   []docker.Project
	block   bool
}

func (f *fakeDocker) note(s string) { f.calls = append(f.calls, s) }

func (f *fakeDocker) Check(context.Context) (docker.CheckResult, error) {
	f.note("check")
	return docker.CheckResult{Tool: "docker", Installed: true, GroupOK: true}, f.err
}
func (f *fakeDocker) Projects(context.Context) ([]docker.Project, error) {
	f.note("projects")
	return f.projs, f.err
}
func (f *fakeDocker) Create(_ context.Context, r docker.CreateRequest) (docker.Project, error) {
	f.note("create")
	f.created = r
	return docker.Project{Folder: "abc12", Name: r.Name, Nodes: r.Nodes}, f.err
}
func (f *fakeDocker) Ports(_ context.Context, folder string) (docker.Ports, error) {
	f.note("ports")
	f.folder = folder
	return docker.Ports{AxonOps: 33787, Cassandra: 41000}, f.err
}
func (f *fakeDocker) IsRunning(_ context.Context, folder string) (bool, error) {
	f.note("is-running")
	f.folder = folder
	return true, f.err
}
func (f *fakeDocker) Start(ctx context.Context, folder string) (docker.Result, error) {
	f.note("start")
	f.folder = folder
	if f.block {
		<-ctx.Done()
		return docker.Result{}, ctx.Err()
	}
	return f.result, f.err
}
func (f *fakeDocker) Stop(_ context.Context, folder string) (docker.Result, error) {
	f.note("stop")
	f.folder = folder
	return f.result, f.err
}
func (f *fakeDocker) Cancel(_ context.Context, folder string) (bool, error) {
	f.note("cancel")
	f.folder = folder
	return true, f.err
}
func (f *fakeDocker) Delete(_ context.Context, folder string, keep bool) error {
	f.note("delete")
	f.folder, f.keep = folder, keep
	return f.err
}

func dockerRig(t *testing.T, window string) (*Service, *fakeDocker) {
	t.Helper()
	f := &fakeDocker{result: docker.Result{OK: true, Output: "done"}}
	return serviceOf(t, window, dockerEntries(f)), f
}

func TestDocker_EachChannelCallsItsMethod(t *testing.T) {
	svc, f := dockerRig(t, WindowMain)
	ctx := context.Background()
	tests := []struct {
		channel, payload, call string
		want                   any
	}{
		{DockerCheck, "", "check", docker.CheckResult{Tool: "docker", Installed: true, GroupOK: true}},
		{DockerPorts, `{"folder":"abc12"}`, "ports", docker.Ports{AxonOps: 33787, Cassandra: 41000}},
		{DockerIsRunning, `{"folder":"abc12"}`, "is-running", true},
		{DockerStart, `{"folder":"abc12"}`, "start", docker.Result{OK: true, Output: "done"}},
		{DockerStop, `{"folder":"abc12"}`, "stop", docker.Result{OK: true, Output: "done"}},
		{DockerCancel, `{"folder":"abc12"}`, "cancel", true},
	}
	for _, tt := range tests {
		t.Run(tt.channel, func(t *testing.T) {
			f.calls = nil
			var raw json.RawMessage
			if tt.payload != "" {
				raw = json.RawMessage(tt.payload)
			}
			v, err := svc.Invoke(ctx, tt.channel, raw)
			if err != nil || !reflect.DeepEqual(v, tt.want) {
				t.Fatalf("value = %#v, %v", v, err)
			}
			if !reflect.DeepEqual(f.calls, []string{tt.call}) {
				t.Fatalf("calls = %v", f.calls)
			}
			if tt.payload != "" && f.folder != "abc12" {
				t.Fatalf("folder = %q", f.folder)
			}
		})
	}
}

func TestDocker_ProjectsAreNeverNull(t *testing.T) {
	svc, f := dockerRig(t, WindowMain)
	v, err := svc.Invoke(context.Background(), DockerProjects, nil)
	b, _ := json.Marshal(v)
	if err != nil || string(b) != "[]" {
		t.Fatalf("empty list = %s, %v", b, err)
	}
	f.projs = []docker.Project{{Folder: "abc12", Nodes: 3}}
	v, _ = svc.Invoke(context.Background(), DockerProjects, nil)
	if !reflect.DeepEqual(v, f.projs) {
		t.Fatalf("list = %v", v)
	}
}

func TestDocker_CreateAndDeletePayloads(t *testing.T) {
	svc, f := dockerRig(t, WindowMain)
	ctx := context.Background()
	v, err := svc.Invoke(ctx, DockerCreate, json.RawMessage(`{"name":"Dev","cassandraVersion":"4.1","nodes":2,"installAxonOps":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if p := v.(docker.Project); p.Folder != "abc12" || p.Name != "Dev" || p.Nodes != 2 {
		t.Fatalf("project = %+v", p)
	}
	if f.created.InstallAxonOps == nil || *f.created.InstallAxonOps || f.created.CassandraVersion != "4.1" {
		t.Fatalf("request = %+v", f.created)
	}
	if _, err := svc.Invoke(ctx, DockerDelete, json.RawMessage(`{"folder":"abc12","keepFiles":true}`)); err != nil {
		t.Fatal(err)
	}
	if f.folder != "abc12" || !f.keep {
		t.Fatalf("delete = %q %v", f.folder, f.keep)
	}
}

func TestDocker_RefusesWhatThePageMustNotSend(t *testing.T) {
	svc, f := dockerRig(t, WindowMain)
	ctx := context.Background()
	bad := []struct{ channel, payload string }{
		{DockerStart, `{"folder":"abc12","args":["--privileged"]}`},
		{DockerStart, `{"folder":"abc12"} {"folder":"x"}`},
		{DockerStart, `{"folder":7}`},
		{DockerStart, `{"path":"/etc"}`},
		{DockerCreate, `{"nodes":2,"command":"sh"}`},
		{DockerCreate, `{"nodes":"2"}`},
		{DockerDelete, `{"folder":"abc12","keepFiles":"yes"}`},
		{DockerCheck, `{"tool":"sh"}`},
		{DockerProjects, `[]`},
		{DockerStart, `{"folder":"` + strings.Repeat("a", dockerMaxPayload) + `"}`},
	}
	for _, tt := range bad {
		if _, err := svc.Invoke(ctx, tt.channel, json.RawMessage(tt.payload)); err == nil {
			t.Errorf("%s %.40s was accepted", tt.channel, tt.payload)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("service reached: %v", f.calls)
	}
}

func TestDocker_OtherWindowsAreRefused(t *testing.T) {
	for _, w := range []string{WindowIntro, "", "other"} {
		svc, f := dockerRig(t, w)
		for _, ch := range []string{DockerCheck, DockerProjects, DockerCreate, DockerPorts, DockerIsRunning, DockerStart, DockerStop, DockerCancel, DockerDelete} {
			if _, err := svc.Invoke(context.Background(), ch, nil); !errors.Is(err, ErrForbiddenWindow) {
				t.Errorf("window %q %s: %v", w, ch, err)
			}
		}
		if len(f.calls) != 0 {
			t.Errorf("window %q reached the service: %v", w, f.calls)
		}
	}
}

func TestDocker_ServiceErrorsAreBareSentinels(t *testing.T) {
	svc, f := dockerRig(t, WindowMain)
	f.err = docker.ErrRunning
	_, err := svc.Invoke(context.Background(), DockerDelete, json.RawMessage(`{"folder":"abc12"}`))
	if !errors.Is(err, docker.ErrRunning) || err.Error() != docker.ErrRunning.Error() {
		t.Fatalf("err = %v", err)
	}
}

func TestDocker_StartAndStopOutliveTheDefaultTimeout(t *testing.T) {
	limits := map[string]time.Duration{DockerStart: docker.DefaultLimits.StartTimeout, DockerStop: docker.DefaultLimits.StopTimeout}
	for _, e := range dockerEntries(nil) {
		s := e.Spec()
		if s.Timeout > 0 && s.Timeout <= DefaultTimeout && limits[s.Channel] > 0 {
			t.Errorf("%s times out in %v", s.Channel, s.Timeout)
		}
		if min, ok := limits[s.Channel]; ok && s.Timeout <= min {
			t.Errorf("%s: timeout %v does not exceed the service's %v", s.Channel, s.Timeout, min)
		}
		if s.Kind != KindInvoke || len(s.Windows) != 1 || s.Windows[0] != WindowMain || s.MaxPayload <= 0 || s.MaxPayload > 4<<10 {
			t.Errorf("%s: kind %v windows %v max %d", s.Channel, s.Kind, s.Windows, s.MaxPayload)
		}
	}
}

func TestDocker_CancelledCallEnds(t *testing.T) {
	svc, f := dockerRig(t, WindowMain)
	f.block = true
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	_, err := svc.Invoke(ctx, DockerStart, json.RawMessage(`{"folder":"abc12"}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestDocker_TargetsAreRealMethods(t *testing.T) {
	var specs []Spec
	for _, e := range dockerEntries(nil) {
		specs = append(specs, e.Spec())
	}
	services := map[string]reflect.Type{"docker": reflect.TypeFor[*docker.Service]()}
	if p := CheckTargets(specs, services); len(p) != 0 {
		t.Fatal(p)
	}
	if len(specs) != 9 {
		t.Fatalf("channels = %d", len(specs))
	}
}

type savedSource struct{ called int }

func (s *savedSource) stored(context.Context, string, string) (storedConnection, error) {
	s.called++
	return storedConnection{CQLSHRC: "saved"}, nil
}

func TestSandboxSource_ResolvesAClusterToItsLoopbackPort(t *testing.T) {
	f := &fakeDocker{projs: []docker.Project{
		{Folder: "abc12", Ports: docker.Ports{Cassandra: 41773}},
		{Folder: "noprt", Ports: docker.Ports{}},
	}}
	inner := &savedSource{}
	src := sandboxSource{inner: inner, projects: f}
	ctx := context.Background()

	sc, err := src.stored(ctx, sandboxWorkspaceID, "abc12")
	if err != nil {
		t.Fatal(err)
	}
	rc, err := parseRC(sc.CQLSHRC)
	if err != nil || rc.Host != "127.0.0.1" || rc.Port != 41773 || rc.TLS || sc.SSH != nil || len(sc.Secrets) != 0 {
		t.Fatalf("target = %+v, %v; stored = %+v", rc, err, sc)
	}
	for _, id := range []string{"noprt", "other", "../abc12", ""} {
		if _, err := src.stored(ctx, sandboxWorkspaceID, id); !errors.Is(err, ErrConnectionNotFound) {
			t.Errorf("id %q: %v", id, err)
		}
	}
	f.err = docker.ErrStorage
	if _, err := src.stored(ctx, sandboxWorkspaceID, "abc12"); !errors.Is(err, ErrConnectionNotFound) {
		t.Errorf("listing failure: %v", err)
	}
	if inner.called != 0 {
		t.Fatalf("saved connections consulted for the sandbox: %d", inner.called)
	}
	if sc, _ := src.stored(ctx, "workspace-abc1234567", "abc12"); sc.CQLSHRC != "saved" || inner.called != 1 {
		t.Fatalf("other workspaces must reach the saved connections: %+v %d", sc, inner.called)
	}
	if _, err := (sandboxSource{projects: f}).stored(ctx, "workspace-abc1234567", "abc12"); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("no saved connections: %v", err)
	}
}
