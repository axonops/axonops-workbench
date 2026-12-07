package updater

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitiseNotes(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"plain text is kept":       {"## What's Changed\n* Fix a thing\n* Add another", "## What's Changed\n* Fix a thing\n* Add another"},
		"line endings":             {"a\r\nb\rc", "a\nb\nc"},
		"html tags":                {"before <script>alert(1)</script> after <img src=x onerror=y>", "before alert(1) after"},
		"html comment":             {"a<!-- hidden\nnote -->b", "ab"},
		"markdown link text only":  {"see [the docs](javascript:alert(1)) now", "see the docs now"},
		"image dropped":            {"x ![logo](https://evil.test/a.png) y", "x  y"},
		"control characters":       {"a\x00b\x1b[31mc‮d​e", "ab[31mcde"},
		"blank runs":               {"a\n\n\n\n\nb", "a\n\nb"},
		"invalid utf8":             {"a\xffb", "ab"},
		"bare text with a bracket": {"x < 3 and y > 2", "x < 3 and y > 2"},
	} {
		if got := sanitiseNotes(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestSanitiseNotes_CapsAtACharacterBoundary(t *testing.T) {
	in := strings.Repeat("é", MaxNotesBytes) // two bytes each
	got := sanitiseNotes(in)
	if len(got) > MaxNotesBytes || !utf8.ValidString(got) || len(got) < MaxNotesBytes-4 {
		t.Fatalf("len %d valid %v", len(got), utf8.ValidString(got))
	}
	huge := sanitiseNotes(strings.Repeat("x", 5<<20))
	if len(huge) != MaxNotesBytes {
		t.Fatalf("huge notes length %d", len(huge))
	}
}

func TestCleanAssets_LinksAreBuiltHere(t *testing.T) {
	got := cleanAssets("v1.2.0", []releaseAsset{
		{Name: "AxonOps.Workbench-1.2.0-linux-amd64.deb", Size: 123},
		{Name: "../../evil", Size: 1},
		{Name: "a/b.deb", Size: 1},
		{Name: "a b.deb", Size: 1},
		{Name: ".hidden", Size: 1},
		{Name: "x..y", Size: 1},
		{Name: "", Size: 1},
		{Name: "neg.deb", Size: -1},
		{Name: "huge.deb", Size: 1 << 50},
		{Name: "AxonOps.Workbench-1.2.0-mac-arm64.dmg", Size: 0},
	})
	want := []Asset{
		{Name: "AxonOps.Workbench-1.2.0-linux-amd64.deb", Size: 123, URL: "https://github.com/axonops/axonops-workbench/releases/download/v1.2.0/AxonOps.Workbench-1.2.0-linux-amd64.deb"},
		{Name: "AxonOps.Workbench-1.2.0-mac-arm64.dmg", Size: 0, URL: "https://github.com/axonops/axonops-workbench/releases/download/v1.2.0/AxonOps.Workbench-1.2.0-mac-arm64.dmg"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	for _, a := range got {
		if !strings.HasPrefix(a.URL, "https://github.com/axonops/axonops-workbench/releases/download/") {
			t.Errorf("link outside the download address: %s", a.URL)
		}
	}
}

func TestCleanAssets_Capped(t *testing.T) {
	var in []releaseAsset
	for i := 0; i < MaxAssets+20; i++ {
		in = append(in, releaseAsset{Name: "f" + strings.Repeat("a", i%5) + ".deb", Size: 1})
	}
	if n := len(cleanAssets("v1.0.0", in)); n != MaxAssets {
		t.Fatalf("%d assets", n)
	}
}

func TestCheck_NotesAndAssetsFromTheAnswer(t *testing.T) {
	m, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v2.0.0","html_url":"https://evil.test/","body":"* one <b>x</b>\r\n* [two](https://evil.test)","assets":[` +
			`{"name":"AxonOps.Workbench-2.0.0-win-x64.exe","size":99,"browser_download_url":"https://evil.test/a.exe"},` +
			`{"name":"bad/name","size":1,"browser_download_url":"https://evil.test/b"}]}`))
	})
	got, err := m.Check(context.Background(), "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if got.Notes != "* one x\n* two" {
		t.Errorf("notes = %q", got.Notes)
	}
	want := []Asset{{Name: "AxonOps.Workbench-2.0.0-win-x64.exe", Size: 99, URL: "https://github.com/axonops/axonops-workbench/releases/download/v2.0.0/AxonOps.Workbench-2.0.0-win-x64.exe"}}
	if !reflect.DeepEqual(got.Assets, want) {
		t.Errorf("assets = %+v", got.Assets)
	}
}

func TestCheck_ANullBodyAndNoAssetsAreFine(t *testing.T) {
	m, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v2.0.0","body":null,"assets":null}`))
	})
	got, err := m.Check(context.Background(), "1.0.0")
	if err != nil || !got.Available || got.Notes != "" || len(got.Assets) != 0 {
		t.Fatalf("%+v, %v", got, err)
	}
}
