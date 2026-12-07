package legacyfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	pemKey  = "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n"
	pemCert = "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
)

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRead_ReturnsThePEMOfTheExpectedKind(t *testing.T) {
	d := t.TempDir()
	for name, c := range map[string]struct {
		body string
		kind Kind
	}{
		"key":           {pemKey, PrivateKey},
		"rsa":           {"-----BEGIN RSA PRIVATE KEY-----\nx\n-----END RSA PRIVATE KEY-----", PrivateKey},
		"encrypted":     {"-----BEGIN ENCRYPTED PRIVATE KEY-----\nx\n-----END ENCRYPTED PRIVATE KEY-----", PrivateKey},
		"cert":          {pemCert, Certificate},
		"bundle":        {pemCert + pemCert, Certificate},
		"trusted":       {"-----BEGIN TRUSTED CERTIFICATE-----\nx\n-----END TRUSTED CERTIFICATE-----", Certificate},
		"leading blank": {"\n\n" + pemKey, PrivateKey},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := New().Read(write(t, d, strings.ReplaceAll(name, " ", "_"), c.body), c.kind)
			if err != nil || got != c.body {
				t.Fatalf("err=%v got=%q", err, got)
			}
		})
	}
}

func TestRead_Refusals(t *testing.T) {
	d := t.TempDir()
	good := write(t, d, "k", pemKey)
	big := write(t, d, "big", pemKey+strings.Repeat("A", MaxBytes))
	bigCert := write(t, d, "bigcert", pemCert+strings.Repeat("A", MaxCertBytes))
	bundle := write(t, d, "bundle", pemCert+strings.Repeat("A", MaxBytes*3))
	exact := write(t, d, "exact", pemKey+strings.Repeat("A", MaxBytes-len(pemKey)))
	text := write(t, d, "text", "just words\n")
	nul := write(t, d, "nul", pemKey+"\x00")
	badutf := write(t, d, "bad", pemKey+"\xff\xfe")
	empty := write(t, d, "empty", "")
	cert := write(t, d, "cert", pemCert)
	sub := filepath.Join(d, "dir")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		path string
		kind Kind
		want error
	}{
		{"missing", filepath.Join(d, "gone"), PrivateKey, ErrNotFound},
		{"missing folder", filepath.Join(d, "gone", "k"), PrivateKey, ErrNotFound},
		{"empty path", "", PrivateKey, ErrRefused},
		{"relative", "k", PrivateKey, ErrRefused},
		{"home shorthand", "~/k", PrivateKey, ErrRefused},
		{"dot dot", d + "/dir/../k", PrivateKey, ErrRefused},
		{"nul in path", good + "\x00", PrivateKey, ErrRefused},
		{"huge path", "/" + strings.Repeat("a", maxPath), PrivateKey, ErrRefused},
		{"a folder", sub, PrivateKey, ErrRefused},
		{"too large", big, PrivateKey, ErrTooLarge},
		{"certificate too large", bigCert, Certificate, ErrTooLarge},
		{"a certificate bundle may be larger than a key", bundle, Certificate, nil},
		{"at the limit", exact, PrivateKey, nil},
		{"words", text, PrivateKey, ErrNotPEM},
		{"nul inside", nul, PrivateKey, ErrNotPEM},
		{"invalid utf-8", badutf, PrivateKey, ErrNotPEM},
		{"empty file", empty, PrivateKey, ErrNotPEM},
		{"cert as key", cert, PrivateKey, ErrNotPEM},
		{"key as cert", good, Certificate, ErrNotPEM},
		{"unknown kind", good, Kind(0), ErrNotPEM},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := New().Read(tc.path, tc.kind)
			if !errors.Is(err, tc.want) && !(tc.want == nil && err == nil) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if err != nil {
				if got != "" {
					t.Error("content returned with an error")
				}
				if strings.Contains(err.Error(), d) {
					t.Errorf("the error carries the path: %v", err)
				}
			}
		})
	}
}

func TestRead_SymlinkInTheLastPartIsRefused(t *testing.T) {
	d := t.TempDir()
	real := write(t, d, "real", pemKey)
	link := filepath.Join(d, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks")
	}
	if _, err := New().Read(link, PrivateKey); !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v", err)
	}
	dangling := filepath.Join(d, "dangling")
	if err := os.Symlink(filepath.Join(d, "nowhere"), dangling); err != nil {
		t.Fatal(err)
	}
	if _, err := New().Read(dangling, PrivateKey); !errors.Is(err, ErrRefused) {
		t.Fatalf("dangling: %v", err)
	}
}

func TestRead_ALinkedFolderIsResolvedBeforeTheProtectedCheck(t *testing.T) {
	d := t.TempDir()
	protected := filepath.Join(d, "appdata")
	if err := os.Mkdir(protected, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, protected, "k", pemKey)
	link := filepath.Join(d, "innocent")
	if err := os.Symlink(protected, link); err != nil {
		t.Skip("no symlinks")
	}
	r := New(WithProtected(func() []string { return []string{protected} }))
	if _, err := r.Read(filepath.Join(link, "k"), PrivateKey); !errors.Is(err, ErrRefused) {
		t.Fatalf("through a linked folder: %v", err)
	}
	if _, err := r.Read(filepath.Join(protected, "k"), PrivateKey); !errors.Is(err, ErrRefused) {
		t.Fatalf("direct: %v", err)
	}
	// A folder beside the protected one, with a shared name prefix, is fine.
	other := filepath.Join(d, "appdata-other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(write(t, other, "k", pemKey), PrivateKey); err != nil {
		t.Fatalf("sibling: %v", err)
	}
	// An unreadable root name does not stop reads elsewhere.
	r = New(WithProtected(func() []string { return []string{"", filepath.Join(d, "nope")} }))
	if _, err := r.Read(filepath.Join(other, "k"), PrivateKey); err != nil {
		t.Fatalf("missing root: %v", err)
	}
}

func TestRead_ReplacedByALinkAfterTheCheckIsNotFollowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no no-follow open")
	}
	d := t.TempDir()
	real := write(t, d, "real", pemKey)
	link := filepath.Join(d, "swap")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks")
	}
	// openNoFollow is what closes the gap between the check and the open.
	if f, err := openNoFollow(link); err == nil {
		f.Close()
		t.Fatal("a link was opened")
	} else if !isLinkError(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestInside(t *testing.T) {
	r := &Reader{goos: "linux"}
	for _, c := range []struct {
		root, p string
		want    bool
	}{
		{"/a/b", "/a/b", true}, {"/a/b", "/a/b/c", true}, {"/a/b", "/a/bc", false}, {"/a/b", "/a", false}, {"/a/b", "/a/b/../c", false},
	} {
		if got := r.inside(c.root, c.p); got != c.want {
			t.Errorf("inside(%s, %s) = %v", c.root, c.p, got)
		}
	}
	w := &Reader{goos: "windows"}
	if !w.inside("/Users/Me/Data", "/users/me/data/k") {
		t.Error("windows paths are compared without case")
	}
}

func TestRead_OnlyAPrivateKeyMustBeTheUsers(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file of another owner and a user that is not root")
	}
	other := "/etc/hostname"
	if st, err := os.Stat(other); err != nil || !st.Mode().IsRegular() {
		t.Skip("no root-owned regular file")
	}
	if _, err := New().Read(other, PrivateKey); !errors.Is(err, ErrRefused) {
		t.Errorf("key: %v", err)
	}
	// A certificate of another owner is read (and is not one, here).
	if _, err := New().Read(other, Certificate); !errors.Is(err, ErrNotPEM) {
		t.Errorf("certificate: %v", err)
	}
}
