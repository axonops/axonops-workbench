package ipc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

type fakeDialogFiles struct {
	kind   string
	opts   files.ChooseOptions
	grants []files.Grant
	err    error
	wrote  []byte
	token  string
}

func (f *fakeDialogFiles) pick(kind string, o files.ChooseOptions) ([]files.Grant, error) {
	f.kind, f.opts = kind, o
	return f.grants, f.err
}
func (f *fakeDialogFiles) ChooseOpenFile(_ context.Context, o files.ChooseOptions) ([]files.Grant, error) {
	return f.pick("open", o)
}
func (f *fakeDialogFiles) ChooseSaveFile(_ context.Context, o files.ChooseOptions) ([]files.Grant, error) {
	return f.pick("save", o)
}
func (f *fakeDialogFiles) ChooseFolder(_ context.Context, o files.ChooseOptions) ([]files.Grant, error) {
	return f.pick("folder", o)
}
func (f *fakeDialogFiles) WriteGrantText(_ context.Context, token, text string) error {
	f.token, f.wrote = token, []byte(text)
	return f.err
}
func (f *fakeDialogFiles) WriteGrantBytes(_ context.Context, token string, data []byte) error {
	f.token, f.wrote = token, data
	return f.err
}

func (f *fakeDialogFiles) StatGrant(_ context.Context, token string) (files.GrantInfo, error) {
	f.token = token
	return files.GrantInfo{Name: "a.cql", Size: 42}, f.err
}

func dialogRig(t *testing.T, window string) (*Service, *fakeDialogFiles) {
	t.Helper()
	f := &fakeDialogFiles{grants: []files.Grant{{Token: strings.Repeat("a", 64), Name: "key.pem", Kind: "openFile"}}}
	return serviceOf(t, window, dialogEntries(f)), f
}

func TestDialog_RequestsMapToTheRightDialog(t *testing.T) {
	tests := []struct {
		name, payload, kind string
		want                files.ChooseOptions
	}{
		{"open", `{"id":"a1","title":"T","properties":["openFile","showHiddenFiles"]}`, "open", files.ChooseOptions{Title: "T"}},
		{"multiple", `{"id":"a1","properties":["openFile","multiSelections"]}`, "open", files.ChooseOptions{Multiple: true}},
		{"folder", `{"id":"a1","properties":["openDirectory","createDirectory"]}`, "folder", files.ChooseOptions{}},
		{"files and folders together are one folder", `{"id":"a1","properties":["openFile","openDirectory","multiSelections"]}`, "folder", files.ChooseOptions{}},
		{"no properties is an open dialog", `{"id":"a1"}`, "open", files.ChooseOptions{}},
		{"explicit open type", `{"id":"a1","type":"showOpenDialog"}`, "open", files.ChooseOptions{}},
		{"save keeps only the file name", `{"id":"a1","type":"showSaveDialog","defaultPath":"/home/me/Docs/export.csv"}`, "save", files.ChooseOptions{DefaultName: "export.csv"}},
		{"save with a Windows path", `{"id":"a1","type":"showSaveDialog","defaultPath":"C:\\Users\\me\\export.csv"}`, "save", files.ChooseOptions{DefaultName: "export.csv"}},
		{"a path for an open dialog is dropped", `{"id":"a1","defaultPath":"/etc/passwd"}`, "open", files.ChooseOptions{}},
		{"all-files filters are dropped", `{"id":"a1","filters":[{"name":"CSV","extensions":["csv"]},{"name":"All","extensions":["*"]}]}`, "open",
			files.ChooseOptions{Filters: []files.Filter{{Name: "CSV", Extensions: []string{"csv"}}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, f := dialogRig(t, WindowMain)
			if _, err := svc.Send(context.Background(), DialogCreate, json.RawMessage(tt.payload)); err != nil {
				t.Fatal(err)
			}
			if f.kind != tt.kind || !reflect.DeepEqual(f.opts, tt.want) {
				t.Fatalf("%s %+v, want %s %+v", f.kind, f.opts, tt.kind, tt.want)
			}
		})
	}
}

func TestDialog_AnswersOnTheRequestsChannelWithGrantsOnly(t *testing.T) {
	svc, f := dialogRig(t, WindowMain)
	replies, err := svc.Send(context.Background(), DialogCreate, json.RawMessage(`{"id":"ab-12","properties":["openFile"]}`))
	if err != nil || len(replies) != 1 || replies[0].Channel != "dialog:ab-12" {
		t.Fatalf("replies = %+v, %v", replies, err)
	}
	b, _ := json.Marshal(replies[0].Payload)
	if string(b) != `[{"token":"`+strings.Repeat("a", 64)+`","name":"key.pem","kind":"openFile"}]` {
		t.Fatalf("payload = %s", b)
	}
	f.grants = nil
	replies, _ = svc.Send(context.Background(), DialogCreate, json.RawMessage(`{"id":"ab-12"}`))
	if b, _ := json.Marshal(replies[0].Payload); string(b) != "[]" {
		t.Fatalf("cancel = %s", b)
	}
}

func TestDialog_AFailedDialogReadsAsCancelledAndACancelledCallIsAnError(t *testing.T) {
	svc, f := dialogRig(t, WindowMain)
	f.err = files.ErrDialog
	replies, err := svc.Send(context.Background(), DialogCreate, json.RawMessage(`{"id":"x1"}`))
	if err != nil || len(replies) != 1 {
		t.Fatalf("failed dialog: %v, %v", replies, err)
	}
	if b, _ := json.Marshal(replies[0].Payload); string(b) != "[]" {
		t.Fatalf("answer = %s", b)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.err = ctx.Err()
	if _, err := svc.Send(ctx, DialogCreate, json.RawMessage(`{"id":"x1"}`)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call: %v", err)
	}
}

func TestDialog_RefusesWhatTheLayerDoesNotKnow(t *testing.T) {
	bad := []string{
		`{"id":"a1","startFolder":"/etc"}`,
		`{"id":"a1","properties":["openFile","treatPackageAsDirectory"]}`,
		`{"id":"a1","type":"showMessageBox"}`,
		`{"id":"../a"}`, `{"id":""}`, `{}`, `{"id":"a1","title":1}`,
		`{"id":"a1","filters":[{"name":"x","extensions":["a"],"path":"/"}]}`,
		`{"id":"` + strings.Repeat("a", 65) + `"}`,
		`{"id":"a1"} {"id":"a2"}`,
	}
	for _, p := range bad {
		svc, f := dialogRig(t, WindowMain)
		if _, err := svc.Send(context.Background(), DialogCreate, json.RawMessage(p)); err == nil {
			t.Errorf("%.60s was accepted", p)
		}
		if f.kind != "" {
			t.Errorf("%.60s showed a dialog", p)
		}
	}
}

func TestDialog_OnlyTheMainWindow(t *testing.T) {
	for _, w := range []string{WindowIntro, "", "x"} {
		svc, f := dialogRig(t, w)
		if _, err := svc.Send(context.Background(), DialogCreate, json.RawMessage(`{"id":"a1"}`)); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("dialog, window %q: %v", w, err)
		}
		if _, err := svc.Invoke(context.Background(), GrantWrite, json.RawMessage(`{"token":"t","text":"x"}`)); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("write, window %q: %v", w, err)
		}
		if f.kind != "" || f.wrote != nil {
			t.Errorf("window %q reached the service", w)
		}
	}
}

func TestGrantWrite_TextBase64AndErrors(t *testing.T) {
	svc, f := dialogRig(t, WindowMain)
	ctx := context.Background()
	if v, err := svc.Invoke(ctx, GrantWrite, json.RawMessage(`{"token":"tok","text":"hello"}`)); err != nil || v != true {
		t.Fatalf("text: %v, %v", v, err)
	}
	if f.token != "tok" || string(f.wrote) != "hello" {
		t.Fatalf("wrote %q to %q", f.wrote, f.token)
	}
	enc := base64.StdEncoding.EncodeToString([]byte{0, 1, 255})
	if _, err := svc.Invoke(ctx, GrantWrite, json.RawMessage(`{"token":"tok","text":"`+enc+`","encoding":"base64"}`)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.wrote, []byte{0, 1, 255}) {
		t.Fatalf("bytes = %v", f.wrote)
	}
	f.wrote = nil
	for _, p := range []string{`{"token":"t","text":"!!","encoding":"base64"}`, `{"token":"t","text":"x","encoding":"hex"}`, `{"token":"t","text":"x","path":"/x"}`} {
		if _, err := svc.Invoke(ctx, GrantWrite, json.RawMessage(p)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if f.wrote != nil {
		t.Fatal("a refused request wrote")
	}
	f.err = files.ErrGrant
	if _, err := svc.Invoke(ctx, GrantWrite, json.RawMessage(`{"token":"t","text":"x"}`)); !errors.Is(err, files.ErrGrant) {
		t.Fatalf("grant error = %v", err)
	}
}

func TestGrantStat_AnswersNameAndSizeOnly(t *testing.T) {
	svc, f := dialogRig(t, WindowMain)
	tok := strings.Repeat("b", 64)
	v, err := svc.Invoke(context.Background(), GrantStat, json.RawMessage(`{"token":"`+tok+`"}`))
	if err != nil || f.token != tok {
		t.Fatalf("%v, %v, token %q", v, err, f.token)
	}
	if b, _ := json.Marshal(v); string(b) != `{"name":"a.cql","size":42}` {
		t.Fatalf("answer = %s", b)
	}
}

func TestGrantStat_RefusalsAndFixedFailures(t *testing.T) {
	ctx := context.Background()
	svc, f := dialogRig(t, WindowMain)
	for _, p := range []string{`{}`, `{"token":""}`, `{"token":"` + strings.Repeat("a", 129) + `"}`, `{"token":"t","path":"/etc/passwd"}`, `"t"`} {
		f.token = ""
		if _, err := svc.Invoke(ctx, GrantStat, json.RawMessage(p)); err == nil || f.token != "" {
			t.Errorf("%.40s: err %v, reached the service %q", p, err, f.token)
		}
	}
	f.err = files.ErrGrant
	if _, err := svc.Invoke(ctx, GrantStat, json.RawMessage(`{"token":"t"}`)); !errors.Is(err, files.ErrGrant) {
		t.Fatalf("grant error = %v", err)
	}
	for _, w := range []string{WindowIntro, "", "external-x"} {
		other, f := dialogRig(t, w)
		if _, err := other.Invoke(ctx, GrantStat, json.RawMessage(`{"token":"t"}`)); !errors.Is(err, ErrForbiddenWindow) || f.token != "" {
			t.Errorf("window %q: %v", w, err)
		}
	}
}

func TestDialog_TargetsAreRealMethods(t *testing.T) {
	var specs []Spec
	for _, e := range dialogEntries(nil) {
		specs = append(specs, e.Spec())
	}
	services := map[string]reflect.Type{"files": reflect.TypeFor[*files.Service]()}
	if p := CheckTargets(specs, services); len(p) != 0 {
		t.Fatal(p)
	}
	for _, s := range specs {
		if len(s.Windows) != 1 || s.Windows[0] != WindowMain {
			t.Errorf("%s windows = %v", s.Channel, s.Windows)
		}
	}
}
