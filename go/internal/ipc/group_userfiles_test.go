package ipc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const snippetText = "---\ntitle: Count orders\ncreated_date: 2024-01-02\n---\nSELECT count(*) FROM shop.orders;\n"

func (r *connRig) snippetCall(t *testing.T, channel, body string) (any, error) {
	t.Helper()
	return invoke(t, r.svc, channel, body)
}

func TestSnippets_CreateListUpdateDeleteInTheirPlace(t *testing.T) {
	r := newConnRig(t)
	for _, where := range []string{"global", testWS} {
		v, err := r.snippetCall(t, SnippetsCreate, `{"where":"`+where+`","title":"Count orders!","text":`+quote(snippetText)+`}`)
		if err != nil {
			t.Fatalf("%s: %v", where, err)
		}
		name := v.(createdSnippet).Name
		if !strings.HasPrefix(name, "Count-orders-") || !strings.HasSuffix(name, ".cql") {
			t.Fatalf("name %q", name)
		}
		got := mustInvoke(t, r.svc, SnippetsList, `{"where":"`+where+`"}`).([]snippetItem)
		if len(got) != 1 || got[0].Name != name || got[0].Text != snippetText || got[0].Modified == 0 {
			t.Fatalf("%s: list %+v", where, got)
		}
		if _, err := r.snippetCall(t, SnippetsUpdate, `{"where":"`+where+`","name":"`+name+`","text":"changed"}`); err != nil {
			t.Fatal(err)
		}
		if got := mustInvoke(t, r.svc, SnippetsList, `{"where":"`+where+`"}`).([]snippetItem); got[0].Text != "changed" {
			t.Fatalf("update: %+v", got)
		}
		if _, err := r.snippetCall(t, SnippetsDelete, `{"where":"`+where+`","name":"`+name+`"}`); err != nil {
			t.Fatal(err)
		}
		if got := mustInvoke(t, r.svc, SnippetsList, `{"where":"`+where+`"}`).([]snippetItem); len(got) != 0 {
			t.Fatalf("delete: %+v", got)
		}
	}
	// A place that holds nothing yet lists nothing.
	if got := mustInvoke(t, r.svc, SnippetsList, `{"where":"global"}`).([]snippetItem); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	// The files are where the Electron app kept them.
	if _, err := os.Stat(r.base("_snippets")); err != nil {
		t.Fatalf("no workspace snippets folder: %v", err)
	}
}

func TestSnippets_ListShowsOnlySnippetFilesAndKeepsExistingNames(t *testing.T) {
	r := newConnRig(t)
	dir := r.base("_snippets")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"daily report-ab12.cql": "a", "données-x1.cql": "b", "notes.txt": "c", ".hidden.cql": "d", "UPPER.CQL": "e",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "big.cql"), []byte(strings.Repeat("x", maxSnippetText+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(dir, "link.cql")); err != nil {
		t.Skip("no symlinks")
	}
	var names []string
	for _, it := range mustInvoke(t, r.svc, SnippetsList, `{"where":"`+testWS+`"}`).([]snippetItem) {
		names = append(names, it.Name)
	}
	if strings.Join(names, ",") != "daily report-ab12.cql,données-x1.cql" {
		t.Fatalf("names %v", names)
	}
}

func TestSnippets_BadRequestsAreRefused(t *testing.T) {
	r := newConnRig(t)
	long := strings.Repeat("a", 300)
	for name, c := range map[string]struct{ ch, body string }{
		"traversal in name":    {SnippetsUpdate, `{"where":"global","name":"../x.cql","text":"t"}`},
		"slash in name":        {SnippetsDelete, `{"where":"global","name":"a/b.cql"}`},
		"backslash":            {SnippetsDelete, `{"where":"global","name":"a\\b.cql"}`},
		"colon":                {SnippetsDelete, `{"where":"global","name":"a:b.cql"}`},
		"wrong extension":      {SnippetsDelete, `{"where":"global","name":"a.sh"}`},
		"hidden":               {SnippetsDelete, `{"where":"global","name":".a.cql"}`},
		"extension only":       {SnippetsDelete, `{"where":"global","name":".cql"}`},
		"long name":            {SnippetsDelete, `{"where":"global","name":"` + long + `.cql"}`},
		"control char":         {SnippetsDelete, `{"where":"global","name":"a\u0007.cql"}`},
		"place is a path":      {SnippetsList, `{"where":"../etc"}`},
		"place is the sandbox": {SnippetsList, `{"where":"workspace-sandbox"}`},
		"empty place":          {SnippetsList, `{"where":""}`},
		"nul in text":          {SnippetsCreate, `{"where":"global","title":"t","text":"a\u0000b"}`},
		"big text":             {SnippetsCreate, `{"where":"global","title":"t","text":"` + strings.Repeat("x", maxSnippetText+1) + `"}`},
		"long title":           {SnippetsCreate, `{"where":"global","title":"` + strings.Repeat("t", 200) + `","text":"t"}`},
		"unknown field":        {SnippetsList, `{"where":"global","path":"/etc"}`},
		"path in payload":      {SnippetsUpdate, `{"path":"/etc/x.cql","text":"t"}`},
	} {
		if _, err := r.snippetCall(t, c.ch, c.body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := r.snippetCall(t, SnippetsList, `{"where":"workspace-nope0000000"}`); !errors.Is(err, ErrWorkspaceNotFound) {
		t.Errorf("unknown workspace: %v", err)
	}
	if _, err := r.snippetCall(t, SnippetsUpdate, `{"where":"global","name":"missing.cql","text":"t"}`); !errors.Is(err, ErrUserFileNotFound) {
		t.Errorf("update of a missing file: %v", err)
	}
	// Removing what is not there is fine.
	if _, err := r.snippetCall(t, SnippetsDelete, `{"where":"global","name":"missing.cql"}`); err != nil {
		t.Errorf("delete of a missing file: %v", err)
	}
}

func TestSnippets_ErrorsCarryNoPathOrContent(t *testing.T) {
	r := newConnRig(t)
	_, err := r.snippetCall(t, SnippetsUpdate, `{"where":"global","name":"missing.cql","text":"SECRET-TEXT"}`)
	if err == nil || strings.Contains(err.Error(), r.dir) || strings.Contains(err.Error(), "SECRET-TEXT") {
		t.Fatalf("%v", err)
	}
}

func TestSnippets_ASnippetsFolderNameIsReserved(t *testing.T) {
	r := newConnRig(t)
	if _, err := invoke(t, r.svc, WorkspacesCreate, `{"id":"workspace-snip0000001","name":"_snippets","color":"#0e8cc4"}`); err == nil {
		t.Error("a workspace took the name of the global snippets folder")
	}
	if _, err := r.save(t, "_snippets", "conn-snip-0001", nil, ""); err == nil {
		t.Error("a connection took the name of the snippets folder")
	}
}

// ---- snapshots ----

func (r *connRig) saveConn(t *testing.T, name, id string) {
	t.Helper()
	if _, err := r.save(t, name, id, nil, ""); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshots_WriteListReadDelete(t *testing.T) {
	r := newConnRig(t)
	r.saveConn(t, "Prod", "conn-snap-0001")
	base := `"workspaceId":"` + testWS + `","folder":"Prod"`
	for _, name := range []string{"2024-01-01 10_00_00.json", "2024-02-01 10_00_00_after.JSON"} {
		if _, err := invoke(t, r.svc, SnapshotsWrite, `{`+base+`,"name":"`+name+`","content":"{\"time\":1}"}`); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	got := mustInvoke(t, r.svc, SnapshotsList, `{`+base+`}`).([]snapshotItem)
	if len(got) != 2 || got[0].Time < got[1].Time || got[0].Size != 10 {
		t.Fatalf("list %+v", got)
	}
	c := mustInvoke(t, r.svc, SnapshotsRead, `{`+base+`,"name":"`+got[0].Name+`"}`).(snapshotContent)
	if c.Content != `{"time":1}` {
		t.Fatalf("read %q", c.Content)
	}
	if _, err := os.Stat(r.base("Prod", "snapshots", got[0].Name)); err != nil {
		t.Fatal(err)
	}
	// Keeping renames the file so the app ignores it.
	mustInvoke(t, r.svc, SnapshotsDelete, `{`+base+`,"name":"`+got[0].Name+`","keep":true}`)
	mustInvoke(t, r.svc, SnapshotsDelete, `{`+base+`,"name":"`+got[1].Name+`"}`)
	if l := mustInvoke(t, r.svc, SnapshotsList, `{`+base+`}`).([]snapshotItem); len(l) != 0 {
		t.Fatalf("left %+v", l)
	}
	entries, _ := os.ReadDir(r.base("Prod", "snapshots"))
	if len(entries) != 1 || !strings.Contains(entries[0].Name(), "_DEL") {
		t.Fatalf("kept %v", entries)
	}
}

func TestSnapshots_OnlyTheListedConnectionsOfAKnownWorkspaceAreReachable(t *testing.T) {
	r := newConnRig(t)
	r.saveConn(t, "Prod", "conn-snap-0001")
	if err := os.MkdirAll(r.base("Unlisted", "snapshots"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"unlisted folder":        `{"workspaceId":"` + testWS + `","folder":"Unlisted"}`,
		"traversal":              `{"workspaceId":"` + testWS + `","folder":"../Main/Prod"}`,
		"manifest name":          `{"workspaceId":"` + testWS + `","folder":"connections.json"}`,
		"unknown workspace":      `{"workspaceId":"workspace-nope0000000","folder":"Prod"}`,
		"workspace is a path":    `{"workspaceId":"../x","folder":"Prod"}`,
		"sandbox without docker": `{"workspaceId":"workspace-sandbox","folder":"Prod"}`,
		"empty folder":           `{"workspaceId":"` + testWS + `","folder":""}`,
	} {
		if _, err := invoke(t, r.svc, SnapshotsList, body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	base := `"workspaceId":"` + testWS + `","folder":"Prod"`
	for name, body := range map[string]struct{ ch, b string }{
		"traversal name":   {SnapshotsRead, `{` + base + `,"name":"../../connections.json"}`},
		"other extension":  {SnapshotsRead, `{` + base + `,"name":"a.txt"}`},
		"write other ext":  {SnapshotsWrite, `{` + base + `,"name":"a.sh","content":"x"}`},
		"nul content":      {SnapshotsWrite, `{` + base + `,"name":"a.json","content":"a\u0000"}`},
		"big content":      {SnapshotsWrite, `{` + base + `,"name":"a.json","content":"` + strings.Repeat("x", maxSnapshotText+1) + `"}`},
		"delete traversal": {SnapshotsDelete, `{` + base + `,"name":"..\\x.json"}`},
	} {
		if _, err := invoke(t, r.svc, body.ch, body.b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := invoke(t, r.svc, SnapshotsRead, `{`+base+`,"name":"missing.json"}`); !errors.Is(err, ErrUserFileNotFound) {
		t.Errorf("missing: %v", err)
	}
	// A connection with no snapshots folder lists none.
	if l := mustInvoke(t, r.svc, SnapshotsList, `{`+base+`}`).([]snapshotItem); len(l) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestSnapshots_ListIgnoresNonSnapshotsAndFolders(t *testing.T) {
	r := newConnRig(t)
	r.saveConn(t, "Prod", "conn-snap-0001")
	dir := r.base("Prod", "snapshots")
	_ = os.MkdirAll(filepath.Join(dir, "sub.json"), 0o700)
	for _, n := range []string{"a.json", "b.txt", "c.json_DEL_12345", ".d.json"} {
		_ = os.WriteFile(filepath.Join(dir, n), []byte("{}"), 0o600)
	}
	l := mustInvoke(t, r.svc, SnapshotsList, `{"workspaceId":"`+testWS+`","folder":"Prod"}`).([]snapshotItem)
	if len(l) != 1 || l[0].Name != "a.json" {
		t.Fatalf("%+v", l)
	}
}

func TestUserFiles_OtherWindowsAreRefused(t *testing.T) {
	r := newConnRig(t)
	intro := serviceOf(t, WindowIntro, userFileEntries(nil, nil))
	for _, ch := range []string{SnippetsList, SnippetsCreate, SnippetsUpdate, SnippetsDelete, SnapshotsList, SnapshotsRead, SnapshotsWrite, SnapshotsDelete} {
		if _, err := invoke(t, intro, ch, `{}`); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("%s: %v", ch, err)
		}
	}
	_ = r
}

func TestUserFiles_WithoutAFilesServiceTheStoreIsUnavailable(t *testing.T) {
	svc := serviceOf(t, WindowMain, userFileEntries(nil, nil))
	if _, err := invoke(t, svc, SnippetsList, `{"where":"global"}`); !errors.Is(err, ErrUserFileStore) {
		t.Fatalf("%v", err)
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
