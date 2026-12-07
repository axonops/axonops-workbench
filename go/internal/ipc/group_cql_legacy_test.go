package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/legacyfile"
	"github.com/axonops/axonops-workbench/go/internal/services/variables"
)

const (
	legacyKeyPath  = "/home/me/.ssh/id_ed25519"
	legacyKeyPEM   = "-----BEGIN OPENSSH PRIVATE KEY-----\nSECRETKEYBODY\n-----END OPENSSH PRIVATE KEY-----\n"
	legacyCAPath   = "/home/me/certs/ca.pem"
	legacyCertPath = "/home/me/certs/client.pem"
	legacyUKeyPath = "/home/me/certs/client.key"
	legacyCAPEM    = "-----BEGIN CERTIFICATE-----\nCABODY\n-----END CERTIFICATE-----\n"
	legacyCertPEM  = "-----BEGIN CERTIFICATE-----\nCLIENTBODY\n-----END CERTIFICATE-----\n"
	legacyUKeyPEM  = "-----BEGIN PRIVATE KEY-----\nUSERKEYBODY\n-----END PRIVATE KEY-----\n"
)

type fakeLegacy struct {
	mu    sync.Mutex
	files map[string]string
	errs  map[string]error
	reads []string
	kinds []legacyfile.Kind
}

func (f *fakeLegacy) Read(path string, kind legacyfile.Kind) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, path)
	f.kinds = append(f.kinds, kind)
	if err := f.errs[path]; err != nil {
		return "", err
	}
	if c, ok := f.files[path]; ok {
		return c, nil
	}
	return "", legacyfile.ErrNotFound
}

type keptSecret struct{ name, plain string }

// keeperSource is a saved connection that can keep what is read from a file.
type keeperSource struct {
	fakeSource
	mu   sync.Mutex
	kept []keptSecret
	err  error
}

func (k *keeperSource) keepSecret(_ context.Context, _ storedConnection, name, plain string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.kept = append(k.kept, keptSecret{name, plain})
	return k.err
}

func legacyFiles() *fakeLegacy {
	return &fakeLegacy{files: map[string]string{
		legacyKeyPath: legacyKeyPEM, legacyCAPath: legacyCAPEM, legacyCertPath: legacyCertPEM, legacyUKeyPath: legacyUKeyPEM,
	}}
}

func legacyRig(t *testing.T, src connectionSource, lf *fakeLegacy) *cqlRig {
	t.Helper()
	r := newCQLRig(t, src)
	if lf != nil {
		r.h.legacy = lf
	}
	return r
}

func sshSource(secrets map[string]string) *keeperSource {
	return &keeperSource{fakeSource: fakeSource{conn: storedConnection{
		CQLSHRC: "[connection]\nhostname = db.internal\nport = 9042\n",
		SSH:     &sshFile{Host: "bastion.example", Port: "22"},
		Secrets: secrets, WorkspaceID: "ws1", ID: "conn1", Folder: "f1",
	}}}
}

func createStatus(t *testing.T, r *cqlRig) string {
	t.Helper()
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	return asJSON(t, replies[0].Payload)
}

// ---- D3: the SSH key saved as a path ----

func TestLegacySSHKey_PathIsReadFromTheStoredRecordAndKept(t *testing.T) {
	src := sshSource(map[string]string{"sshUsername": "enc:tun", "sshPrivatekey": "enc:" + legacyKeyPath})
	lf := legacyFiles()
	r := legacyRig(t, src, lf)
	got := createStatus(t, r)
	if !strings.Contains(got, `"connected":true`) {
		t.Fatalf("%s", got)
	}
	if len(r.tun.reqs) != 1 || r.tun.reqs[0].PrivateKey != legacyKeyPEM {
		t.Fatalf("tunnel request %+v", r.tun.reqs)
	}
	if len(lf.reads) != 1 || lf.reads[0] != legacyKeyPath || lf.kinds[0] != legacyfile.PrivateKey {
		t.Fatalf("reads %v %v", lf.reads, lf.kinds)
	}
	if len(src.kept) != 1 || src.kept[0] != (keptSecret{"sshPrivatekey", legacyKeyPEM}) {
		t.Fatalf("kept %+v", src.kept)
	}
	for _, leak := range []string{"SECRETKEYBODY", legacyKeyPath, "id_ed25519"} {
		if strings.Contains(got, leak) {
			t.Errorf("the answer carries %q", leak)
		}
	}
}

func TestLegacySSHKey_AKeyThatIsAlreadyContentIsNotLookedUp(t *testing.T) {
	src := sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPEM})
	lf := legacyFiles()
	r := legacyRig(t, src, lf)
	if got := createStatus(t, r); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	if len(lf.reads) != 0 || len(src.kept) != 0 || r.tun.reqs[0].PrivateKey != legacyKeyPEM {
		t.Fatalf("reads %v kept %v", lf.reads, src.kept)
	}
}

func TestLegacySSHKey_AStagedKeyWinsOverThePath(t *testing.T) {
	src := sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath})
	lf := legacyFiles()
	r := legacyRig(t, src, lf)
	st := newFileStage(&fakeGrants{files: map[string][]byte{"g": []byte(pickedKey)}})
	r.h.stage = st
	ref, err := st.put(context.Background(), WindowMain, stageSSHKey, "g")
	if err != nil {
		t.Fatal(err)
	}
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","files":{"sshKey":"`+ref+`"}}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	if r.tun.reqs[0].PrivateKey != pickedKey || len(lf.reads) != 0 || len(src.kept) != 0 {
		t.Fatalf("key %q reads %v kept %v", r.tun.reqs[0].PrivateKey, lf.reads, src.kept)
	}
}

func TestLegacySSHKey_Failures(t *testing.T) {
	tests := []struct {
		name    string
		secrets map[string]string
		lf      *fakeLegacy
		want    string
	}{
		{"file gone", map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath}, &fakeLegacy{}, "[file-missing]"},
		{"refused", map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath}, &fakeLegacy{errs: map[string]error{legacyKeyPath: legacyfile.ErrRefused}}, "[file]"},
		{"not a key", map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath}, &fakeLegacy{errs: map[string]error{legacyKeyPath: legacyfile.ErrNotPEM}}, "[file]"},
		{"too large", map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath}, &fakeLegacy{errs: map[string]error{legacyKeyPath: legacyfile.ErrTooLarge}}, "[file]"},
		{"unreadable", map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath}, &fakeLegacy{errs: map[string]error{legacyKeyPath: legacyfile.ErrUnreadable}}, "[file]"},
		{"a relative path is not a path to read", map[string]string{"sshPrivatekey": "enc:id_rsa"}, legacyFiles(), "[ssh-key]"},
		{"free text is not a path either", map[string]string{"sshPrivatekey": "enc:not a key"}, legacyFiles(), "[ssh-key]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := sshSource(tc.secrets)
			r := legacyRig(t, src, tc.lf)
			got := createStatus(t, r)
			if !strings.Contains(got, `"connected":false`) || !strings.Contains(got, tc.want) {
				t.Fatalf("%s", got)
			}
			if len(r.tun.reqs) != 0 || len(r.cql.connects) != 0 || len(src.kept) != 0 {
				t.Fatalf("a tunnel or session was opened, or something was kept: %v %v %v", r.tun.reqs, r.cql.connects, src.kept)
			}
			for _, leak := range []string{legacyKeyPath, "id_ed25519", "id_rsa"} {
				if strings.Contains(got, leak) {
					t.Errorf("the answer carries %q: %s", leak, got)
				}
			}
		})
	}
}

func TestLegacySSHKey_NoReaderMeansTheFileIsNotRead(t *testing.T) {
	src := sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath})
	r := legacyRig(t, src, nil)
	if got := createStatus(t, r); !strings.Contains(got, "[file]") {
		t.Fatal(got)
	}
}

func TestLegacySSHKey_APasswordCarriesOnWhenTheFileIsGone(t *testing.T) {
	src := sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath, "sshPassword": "enc:tunpw"})
	r := legacyRig(t, src, &fakeLegacy{})
	if got := createStatus(t, r); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	if o := r.tun.reqs[0]; o.PrivateKey != "" || o.Password != "tunpw" {
		t.Fatalf("%+v", o)
	}
}

func TestLegacySSHKey_AFailedKeepDoesNotStopTheConnection(t *testing.T) {
	src := sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath})
	src.err = errors.New("keychain locked at /secret/place")
	r := legacyRig(t, src, legacyFiles())
	got := createStatus(t, r)
	if !strings.Contains(got, `"connected":true`) || strings.Contains(got, "/secret/place") {
		t.Fatal(got)
	}
	if r.tun.reqs[0].PrivateKey != legacyKeyPEM {
		t.Fatal("the key was not used")
	}
}

func TestLegacySSHKey_TestConnectionOfASavedConnection(t *testing.T) {
	src := sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath, "sshUsername": "enc:tun"})
	lf := legacyFiles()
	r := legacyRig(t, src, lf)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1"}`)
	if len(r.tun.reqs) != 1 || r.tun.reqs[0].PrivateKey != legacyKeyPEM || len(src.kept) != 1 {
		t.Fatalf("%+v kept %v", r.tun.reqs, src.kept)
	}
}

func TestLegacySSHKey_TestConnectionWithTheHopAsTyped(t *testing.T) {
	src := sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath})
	lf := legacyFiles()
	r := legacyRig(t, src, lf)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"db.internal","port":9042,"workspaceID":"ws1","connectionID":"conn1","ssh":{"host":"bastion.example","port":22,"username":"tun"}}`)
	if len(r.tun.reqs) != 1 || r.tun.reqs[0].PrivateKey != legacyKeyPEM {
		t.Fatalf("%+v", r.tun.reqs)
	}
	// With a typed password the saved key is not looked at.
	lf2 := legacyFiles()
	r = legacyRig(t, sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath}), lf2)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"db.internal","port":9042,"workspaceID":"ws1","connectionID":"conn1","ssh":{"host":"bastion.example","port":22,"username":"tun","password":"pw"}}`)
	if len(lf2.reads) != 0 {
		t.Fatalf("read %v", lf2.reads)
	}
}

func TestLegacySSHKey_TestConnectionGoneIsAClearAnswer(t *testing.T) {
	src := sshSource(map[string]string{"sshPrivatekey": "enc:" + legacyKeyPath})
	r := legacyRig(t, src, &fakeLegacy{})
	replies := r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"db.internal","port":9042,"workspaceID":"ws1","connectionID":"conn1","ssh":{"host":"bastion.example","port":22,"username":"tun"}}`)
	got := asJSON(t, replies[0].Payload)
	if !strings.Contains(got, "[file-missing]") || strings.Contains(got, legacyKeyPath) || len(r.tun.reqs) != 0 {
		t.Fatalf("%s", got)
	}
}

// ---- D4: TLS files saved as paths in cqlsh.rc ----

const legacyRC = "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\nvalidate = true\n" +
	"certfile = " + legacyCAPath + "\nusercert = " + legacyCertPath + "\nuserkey = " + legacyUKeyPath + "\n"

func tlsSource(rc string, secrets map[string]string) *keeperSource {
	return &keeperSource{fakeSource: fakeSource{conn: storedConnection{
		CQLSHRC: rc, Secrets: secrets, WorkspaceID: "ws1", ID: "conn1", Folder: "f1",
	}}}
}

func TestLegacyTLS_CreateReadsTheFilesAndKeepsThem(t *testing.T) {
	src := tlsSource(legacyRC, map[string]string{})
	lf := legacyFiles()
	r := legacyRig(t, src, lf)
	got := createStatus(t, r)
	if !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	ssl := r.cql.connects[0].SSL
	if !ssl.Enabled || !ssl.HostVerification || ssl.InsecureSkipVerify ||
		ssl.CACert != legacyCAPEM || ssl.ClientCert != legacyCertPEM || ssl.ClientKey != legacyUKeyPEM {
		t.Fatalf("ssl %+v", ssl)
	}
	want := []keptSecret{{"tlsCA", legacyCAPEM}, {"tlsCert", legacyCertPEM}, {"tlsKey", legacyUKeyPEM}}
	if len(src.kept) != 3 {
		t.Fatalf("kept %+v", src.kept)
	}
	for i, k := range want {
		if src.kept[i] != k {
			t.Errorf("kept[%d] = %+v", i, src.kept[i])
		}
	}
	if lf.kinds[0] != legacyfile.Certificate || lf.kinds[1] != legacyfile.Certificate || lf.kinds[2] != legacyfile.PrivateKey {
		t.Errorf("kinds %v", lf.kinds)
	}
	for _, leak := range []string{"CABODY", "USERKEYBODY", legacyCAPath, "client.key"} {
		if strings.Contains(got, leak) {
			t.Errorf("the answer carries %q", leak)
		}
	}
}

func TestLegacyTLS_ValidateFalseStillSendsTheFiles(t *testing.T) {
	rc := strings.Replace(legacyRC, "validate = true", "validate = false", 1)
	r := legacyRig(t, tlsSource(rc, map[string]string{}), legacyFiles())
	createStatus(t, r)
	ssl := r.cql.connects[0].SSL
	if !ssl.Enabled || ssl.HostVerification || !ssl.InsecureSkipVerify || ssl.CACert != legacyCAPEM || ssl.ClientCert != legacyCertPEM {
		t.Fatalf("ssl %+v", ssl)
	}
}

func TestLegacyTLS_StoredContentWinsOverThePath(t *testing.T) {
	src := tlsSource(legacyRC, map[string]string{"tlsCA": "enc:KEPTCA", "tlsCert": "enc:KEPTCERT", "tlsKey": "enc:KEPTKEY"})
	lf := legacyFiles()
	r := legacyRig(t, src, lf)
	createStatus(t, r)
	if ssl := r.cql.connects[0].SSL; ssl.CACert != "KEPTCA" || ssl.ClientCert != "KEPTCERT" || ssl.ClientKey != "KEPTKEY" {
		t.Fatalf("ssl %+v", ssl)
	}
	if len(lf.reads) != 0 || len(src.kept) != 0 {
		t.Fatalf("reads %v kept %v", lf.reads, src.kept)
	}
}

func TestLegacyTLS_OnlyTheMissingPartIsRead(t *testing.T) {
	src := tlsSource(legacyRC, map[string]string{"tlsCA": "enc:KEPTCA"})
	lf := legacyFiles()
	r := legacyRig(t, src, lf)
	createStatus(t, r)
	if ssl := r.cql.connects[0].SSL; ssl.CACert != "KEPTCA" || ssl.ClientCert != legacyCertPEM {
		t.Fatalf("ssl %+v", ssl)
	}
	if len(lf.reads) != 2 {
		t.Fatalf("reads %v", lf.reads)
	}
}

func TestLegacyTLS_WithoutSSLThePathsAreIgnored(t *testing.T) {
	rc := strings.Replace(legacyRC, "ssl = true", "ssl = false", 1)
	lf := legacyFiles()
	r := legacyRig(t, tlsSource(rc, map[string]string{}), lf)
	createStatus(t, r)
	if ssl := r.cql.connects[0].SSL; ssl.Enabled || ssl.CACert != "" {
		t.Fatalf("ssl %+v", ssl)
	}
	if len(lf.reads) != 0 {
		t.Fatalf("reads %v", lf.reads)
	}
}

func TestLegacyTLS_PartsThatAreNotAbsolutePathsAreIgnored(t *testing.T) {
	rc := "[connection]\nhostname = db.internal\nssl = true\n\n[ssl]\ncertfile = ca.pem\nusercert =\nuserkey = ~/client.key\n"
	lf := legacyFiles()
	r := legacyRig(t, tlsSource(rc, map[string]string{}), lf)
	got := createStatus(t, r)
	if !strings.Contains(got, `"connected":true`) || len(lf.reads) != 0 {
		t.Fatalf("%s reads %v", got, lf.reads)
	}
}

func TestLegacyTLS_Failures(t *testing.T) {
	tests := []struct {
		name string
		rc   string
		lf   *fakeLegacy
		want string
	}{
		{"the CA is gone", legacyRC, &fakeLegacy{files: map[string]string{legacyCertPath: legacyCertPEM, legacyUKeyPath: legacyUKeyPEM}}, "[file-missing]"},
		{"the key is refused", legacyRC, &fakeLegacy{files: legacyFiles().files, errs: map[string]error{legacyUKeyPath: legacyfile.ErrRefused}}, "[file]"},
		{"a certificate without a key", "[connection]\nhostname = db.internal\nssl = true\n[ssl]\nusercert = " + legacyCertPath + "\n", legacyFiles(), "[invalid]"},
		{"a key without a certificate", "[connection]\nhostname = db.internal\nssl = true\n[ssl]\nuserkey = " + legacyUKeyPath + "\n", legacyFiles(), "[invalid]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := tlsSource(tc.rc, map[string]string{})
			r := legacyRig(t, src, tc.lf)
			got := createStatus(t, r)
			if !strings.Contains(got, `"connected":false`) || !strings.Contains(got, tc.want) {
				t.Fatalf("%s", got)
			}
			if len(r.cql.connects) != 0 {
				t.Fatal("a session was opened")
			}
			for _, leak := range []string{"/home/me", "client.key", "ca.pem"} {
				if strings.Contains(got, leak) {
					t.Errorf("the answer carries %q", leak)
				}
			}
		})
	}
}

func TestLegacyTLS_BothTestPathsHonourThem(t *testing.T) {
	// The saved connection named by ID.
	src := tlsSource(legacyRC, map[string]string{})
	r := legacyRig(t, src, legacyFiles())
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1"}`)
	if ssl := r.cql.tests[0].SSL; ssl.CACert != legacyCAPEM || ssl.ClientCert != legacyCertPEM || ssl.ClientKey != legacyUKeyPEM || !ssl.HostVerification {
		t.Fatalf("stored test ssl %+v", ssl)
	}
	// The dialog's fields, with the saved connection beside them.
	src = tlsSource(legacyRC, map[string]string{})
	r = legacyRig(t, src, legacyFiles())
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"db.internal","port":9142,"tls":true,"validate":false,"username":"u","password":"p","workspaceID":"ws1","connectionID":"conn1"}`)
	ssl := r.cql.tests[0].SSL
	if ssl.CACert != legacyCAPEM || ssl.ClientCert != legacyCertPEM || ssl.ClientKey != legacyUKeyPEM || !ssl.InsecureSkipVerify {
		t.Fatalf("typed test ssl %+v", ssl)
	}
	if len(src.kept) != 3 {
		t.Fatalf("kept %v", src.kept)
	}
	// A dialog for a new connection has no saved record, so no path is read.
	lf := legacyFiles()
	r = legacyRig(t, tlsSource(legacyRC, map[string]string{}), lf)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"db.internal","port":9142,"tls":true,"validate":true}`)
	if len(lf.reads) != 0 || r.cql.tests[0].SSL.CACert != "" {
		t.Fatalf("reads %v", lf.reads)
	}
}

func TestLegacyTLS_PayloadCannotNameAPath(t *testing.T) {
	lf := legacyFiles()
	r := legacyRig(t, tlsSource(legacyRC, map[string]string{}), lf)
	for _, body := range []string{
		`{"requestID":"req1","processID":"proc1","host":"h","port":9042,"tls":true,"certfile":"/etc/passwd"}`,
		`{"requestID":"req1","processID":"proc1","host":"h","port":9042,"tls":true,"files":{"ca":"/etc/passwd"}}`,
	} {
		replies := r.send(t, PtyTestConnection, body)
		if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"connected":false`) {
			t.Fatalf("%s", got)
		}
	}
	if len(lf.reads) != 0 || len(r.cql.tests) != 0 {
		t.Fatalf("reads %v", lf.reads)
	}
}

// ---- D6: variables ----

type fakeVars struct {
	set   *variables.Set
	err   error
	calls int
}

func (f *fakeVars) load(context.Context) (*variables.Set, error) {
	f.calls++
	return f.set, f.err
}

func varSet(t *testing.T, manifest, values string) *variables.Set {
	t.Helper()
	s, err := variables.Parse(manifest, values)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const (
	varManifest = `[{"name":"db_host","scope":["ws1"]},{"name":"db_port","scope":["workspace-all"]},{"name":"db_user","scope":["workspace-all"]},{"name":"ca","scope":["workspace-all"]},{"name":"bastion","scope":["workspace-all"]},{"name":"other","scope":["ws2"]}]`
	varValues   = `[{"name":"db_host","scope":["ws1"],"value":"db-var.internal"},{"name":"db_port","scope":["workspace-all"],"value":"9242"},{"name":"db_user","scope":["workspace-all"],"value":"var-user"},{"name":"ca","scope":["workspace-all"],"value":"` + legacyCAPath + `"},{"name":"bastion","scope":["workspace-all"],"value":"jump.example"},{"name":"other","scope":["ws2"],"value":"SECRET-OTHER-VALUE"}]`
)

func varRig(t *testing.T, src connectionSource, fv *fakeVars) *cqlRig {
	t.Helper()
	r := newCQLRig(t, src)
	r.h.vars = fv
	return r
}

func TestVariables_ExpandHostAndPortOfTheRC(t *testing.T) {
	src := fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = ${db_host}\nport = ${db_port}\n"}}
	fv := &fakeVars{set: varSet(t, varManifest, varValues)}
	r := varRig(t, src, fv)
	if got := createStatus(t, r); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	if c := r.cql.connects[0]; c.Host != "db-var.internal" || c.Port != 9242 {
		t.Fatalf("connect %+v", c)
	}
	if fv.calls != 1 {
		t.Errorf("the variables were loaded %d times", fv.calls)
	}
	// The test of the saved connection reads them the same way.
	r = varRig(t, src, &fakeVars{set: varSet(t, varManifest, varValues)})
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1"}`)
	if c := r.cql.tests[0]; c.Host != "db-var.internal" || c.Port != 9242 {
		t.Fatalf("test %+v", c)
	}
}

func TestVariables_AConnectionWithoutPlaceholdersNeverLoadsThem(t *testing.T) {
	fv := &fakeVars{err: errors.New("keychain locked")}
	r := varRig(t, fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = plain.example\n", Secrets: map[string]string{"username": "enc:u", "password": "enc:p"}}}, fv)
	if got := createStatus(t, r); !strings.Contains(got, `"connected":true`) || fv.calls != 0 {
		t.Fatalf("%s calls %d", got, fv.calls)
	}
}

func TestVariables_UnknownOrOutOfScopeIsAClearError(t *testing.T) {
	for _, tc := range []struct{ name, host string }{
		{"not defined", "${nope}"},
		{"another workspace's", "${other}"},
		{"inside text", "a.${nope}.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = " + tc.host + "\n"}}
			r := varRig(t, src, &fakeVars{set: varSet(t, varManifest, varValues)})
			got := createStatus(t, r)
			if !strings.Contains(got, `"connected":false`) || !strings.Contains(got, "[variable]") || !strings.Contains(got, "not defined") {
				t.Fatalf("%s", got)
			}
			if len(r.cql.connects) != 0 {
				t.Fatal("connected")
			}
			for _, leak := range []string{"SECRET-OTHER-VALUE", "db-var.internal", "var-user"} {
				if strings.Contains(got, leak) {
					t.Errorf("the error carries a value: %s", got)
				}
			}
		})
	}
}

func TestVariables_NoLoaderMeansNoVariables(t *testing.T) {
	src := fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = ${db_host}\n"}}
	r := newCQLRig(t, src)
	if got := createStatus(t, r); !strings.Contains(got, "[variable]") {
		t.Fatal(got)
	}
}

func TestVariables_StoreProblemsAreFixedTextsWithNoContent(t *testing.T) {
	src := fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = ${db_host}\n"}}
	for name, err := range map[string]error{
		"keychain":  errVariablesStore,
		"malformed": variables.ErrInvalid,
		"too large": variables.ErrTooLarge,
	} {
		r := varRig(t, src, &fakeVars{err: err})
		got := createStatus(t, r)
		if !strings.Contains(got, `"connected":false`) || !strings.Contains(got, "[variables]") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestVariables_CredentialsAreExpandedLeniently(t *testing.T) {
	src := fakeSource{conn: storedConnection{
		CQLSHRC: "[connection]\nhostname = db.internal\n",
		Secrets: map[string]string{"username": "enc:${db_user}", "password": "enc:pa${ss${unknown}word"},
	}}
	r := varRig(t, src, &fakeVars{set: varSet(t, varManifest, varValues)})
	createStatus(t, r)
	if c := r.cql.connects[0]; c.Username != "var-user" || c.Password != "pa${ss${unknown}word" {
		t.Fatalf("%+v", c)
	}
}

func TestVariables_TypedCredentialsAreNeverExpanded(t *testing.T) {
	src := fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = db.internal\n"}}
	r := varRig(t, src, &fakeVars{set: varSet(t, varManifest, varValues)})
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","credentials":{"username":"${db_user}","password":"${db_user}"}}`)
	if c := r.cql.connects[0]; c.Username != "${db_user}" || c.Password != "${db_user}" {
		t.Fatalf("%+v", c)
	}
}

func TestVariables_TunnelFieldsAndPathsOfTheRC(t *testing.T) {
	src := &keeperSource{fakeSource: fakeSource{conn: storedConnection{
		CQLSHRC:     "[connection]\nhostname = ${db_host}\nssl = true\n[ssl]\ncertfile = ${ca}\n",
		SSH:         &sshFile{Host: "${bastion}", Port: "${db_port}", DstAddr: "${db_host}"},
		Secrets:     map[string]string{"sshUsername": "enc:${db_user}", "sshPassword": "enc:pw"},
		WorkspaceID: "ws1", ID: "conn1", Folder: "f1",
	}}}
	lf := legacyFiles()
	r := varRig(t, src, &fakeVars{set: varSet(t, varManifest, varValues)})
	r.h.legacy = lf
	if got := createStatus(t, r); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	o := r.tun.reqs[0]
	if o.Host != "jump.example" || o.Port != 9242 || o.DstAddr != "db-var.internal" || o.Username != "var-user" {
		t.Fatalf("tunnel %+v", o)
	}
	if len(lf.reads) != 1 || lf.reads[0] != legacyCAPath {
		t.Fatalf("the path was not expanded before reading: %v", lf.reads)
	}
	if r.cql.connects[0].SSL.CACert != legacyCAPEM {
		t.Fatalf("%+v", r.cql.connects[0].SSL)
	}
}

func TestVariables_TheTypedHostOfATestIsExpandedInTheWorkspace(t *testing.T) {
	fv := &fakeVars{set: varSet(t, varManifest, varValues)}
	r := varRig(t, nil, fv)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"${db_host}","port":9042,"workspaceID":"ws1"}`)
	if r.cql.tests[0].Host != "db-var.internal" {
		t.Fatalf("%+v", r.cql.tests[0])
	}
	// A variable of another workspace is unknown here.
	r = varRig(t, nil, &fakeVars{set: varSet(t, varManifest, varValues)})
	replies := r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"${db_host}","port":9042,"workspaceID":"ws2"}`)
	got := asJSON(t, replies[0].Payload)
	if !strings.Contains(got, "[variable]") || len(r.cql.tests) != 0 || strings.Contains(got, "db-var") {
		t.Fatalf("%s", got)
	}
	// And a hop host.
	r = varRig(t, nil, &fakeVars{set: varSet(t, varManifest, varValues)})
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"db.internal","port":9042,"workspaceID":"ws1","ssh":{"host":"${bastion}","port":22,"username":"u","password":"p"}}`)
	if r.tun.reqs[0].Host != "jump.example" {
		t.Fatalf("%+v", r.tun.reqs)
	}
}

func TestVariables_NestedValuesAreResolvedAndCyclesAreLeftAlone(t *testing.T) {
	m := `[{"name":"a","scope":["workspace-all"]},{"name":"b","scope":["workspace-all"]},{"name":"h","scope":["workspace-all"]},{"name":"nest","scope":["workspace-all"]}]`
	v := `[{"name":"a","scope":["workspace-all"],"value":"${b}"},{"name":"b","scope":["workspace-all"],"value":"${a}"},` +
		`{"name":"h","scope":["workspace-all"],"value":"nested.internal"},{"name":"nest","scope":["workspace-all"],"value":"${h}"}]`
	for host, want := range map[string]string{"${nest}": "nested.internal", "${a}": "${a}"} {
		src := fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = " + host + "\n"}}
		r := varRig(t, src, &fakeVars{set: varSet(t, m, v)})
		createStatus(t, r)
		if len(r.cql.connects) == 0 {
			t.Fatalf("%s: no connect", host)
		}
		if got := r.cql.connects[0].Host; got != want {
			t.Errorf("%s: host %q, want %q", host, got, want)
		}
	}
}

func TestVariables_OversizedTextIsRefused(t *testing.T) {
	src := fakeSource{conn: storedConnection{CQLSHRC: "[connection]\nhostname = " + strings.Repeat("${db_port}", variables.MaxPlaceholders+1) + "\n"}}
	r := varRig(t, src, &fakeVars{set: varSet(t, varManifest, varValues)})
	got := createStatus(t, r)
	if !strings.Contains(got, "[variables]") || len(r.cql.connects) != 0 {
		t.Fatal(got)
	}
}

func TestParseRC_ReadsTheSSLFilesAndExpands(t *testing.T) {
	rc := "[connection]\nhostname = ${h}\nport = 9042\nssl = true\n[ssl]\ncertfile = /a/ca\nusercert = /a/c\nuserkey = /a/k\nvalidate = false\n; hostname = ${ignored}\n[cql]\nversion = ${unused}\n"
	got, err := parseRCWith(rc, func(s string) (string, error) { return strings.ReplaceAll(s, "${h}", "host1"), nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "host1" || got.CAFile != "/a/ca" || got.CertFile != "/a/c" || got.KeyFile != "/a/k" || got.Validate || !got.TLS {
		t.Fatalf("%+v", got)
	}
	// Only the options a session reads are expanded: another option naming an
	// unknown variable does not break the connection.
	if _, err := parseRCWith(rc, func(s string) (string, error) {
		if strings.Contains(s, "${") && !strings.Contains(s, "${h}") {
			return "", errors.New("expanded " + s)
		}
		return strings.ReplaceAll(s, "${h}", "host1"), nil
	}); err != nil {
		t.Fatal(err)
	}
	// An expansion error is the caller's, whole.
	boom := errors.New("boom")
	if _, err := parseRCWith(rc, func(string) (string, error) { return "", boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestFailureText_VariableNamesAreOnlyEchoedWhenPlain(t *testing.T) {
	if got := failureText(&variables.UnknownError{Name: "db_host"}); !strings.Contains(got, "db_host") || !strings.HasSuffix(got, "[variable]") {
		t.Errorf("%s", got)
	}
	if got := failureText(&variables.UnknownError{}); strings.Contains(got, "${") || !strings.HasSuffix(got, "[variable]") {
		t.Errorf("%s", got)
	}
}

// ---- the real store: a path read once is kept as ciphertext ----

// realLegacyRig saves a connection through the channels and then leaves its
// record as the Electron app did: the encrypted path of the key in the
// keychain entry, and the paths in the cqlsh.rc file of its folder.
func realLegacyRig(t *testing.T, lf *fakeLegacy, secrets map[string]string, cqlshrc, keyPath string, withTunnel bool) (*cqlRig, *connRig) {
	t.Helper()
	rig := newConnRig(t)
	secJSON, _ := json.Marshal(secrets)
	ssh := ""
	if withTunnel {
		ssh = `,"ssh":{"host":"bastion.example","port":22,"dstAddr":"db.internal","dstPort":9042}`
	}
	payload := `{"workspaceId":"` + testWS + `","connection":{"name":"Old","cqlshrc":"[connection]\nhostname = db.internal\n",` +
		`"info":{"id":"connection-legacy01","datacenter":"dc1","secrets":` + string(secJSON) + `}` + ssh + `}}`
	if _, err := invoke(t, rig.svc, ConnectionsSave, payload); err != nil {
		t.Fatal(err)
	}
	if cqlshrc != "" {
		if err := os.WriteFile(rig.base("Old", "config", "cqlsh.rc"), []byte(cqlshrc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if keyPath != "" {
		kc := keychain.NewService(rig.kc)
		cur := map[string]string{}
		if raw, err := kc.Get(context.Background(), keychain.SlotClusterSecrets, "connection-legacy01"); err == nil {
			if err := json.Unmarshal([]byte(raw), &cur); err != nil {
				t.Fatal(err)
			}
		}
		ct, err := crypto.NewService(rig.mgr).Encrypt(context.Background(), keyPath)
		if err != nil {
			t.Fatal(err)
		}
		cur["sshPrivatekey"] = ct
		b, _ := json.Marshal(cur)
		if err := kc.Set(context.Background(), keychain.SlotClusterSecrets, "connection-legacy01", string(b)); err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootWorkspaces, Dir: rig.dir}})
	if err != nil {
		t.Fatal(err)
	}
	f := files.NewService(mgr)
	store := &connectionStore{fs: f, ws: newWorkspaceStore(f), kc: keychain.NewService(rig.kc), enc: crypto.NewService(rig.mgr)}
	r := newCQLRig(t, store)
	r.h.crypto = crypto.NewService(rig.mgr)
	r.h.legacy = lf
	return r, rig
}

func jsonText(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestLegacySSHKey_RealStoreKeepsTheContentEncryptedAndReadsThePathOnce(t *testing.T) {
	lf := legacyFiles()
	r, rig := realLegacyRig(t, lf, map[string]string{"sshUsername": "tun"}, "", legacyKeyPath, true)
	body := `{"id":"connection-legacy01","workspaceID":"` + testWS + `"}`
	if got := asJSON(t, r.send(t, PtyCreate, body)[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	if r.tun.reqs[0].PrivateKey != legacyKeyPEM {
		t.Fatalf("key %q", r.tun.reqs[0].PrivateKey)
	}
	rig.noCleartext(t, "connection-legacy01", "SECRETKEYBODY")
	// What is kept decrypts to the key, and the list still shows ciphertext only.
	l := rig.list(t)
	ct := l[0].Info.Secrets["sshPrivatekey"]
	if !crypto.LooksEncrypted(ct) {
		t.Fatalf("kept %q", ct)
	}
	if got, err := crypto.NewService(rig.mgr).Decrypt(context.Background(), ct); err != nil || got != legacyKeyPEM {
		t.Fatalf("decrypts to %q, %v", got, err)
	}
	if l[0].Info.Secrets["sshUsername"] == "" {
		t.Error("another credential was lost")
	}
	// The second connection uses what was kept; the file is not read again.
	lf.files = nil
	if got := asJSON(t, r.send(t, PtyCreate, body)[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	if len(lf.reads) != 1 || r.tun.reqs[1].PrivateKey != legacyKeyPEM {
		t.Fatalf("reads %v, key %q", lf.reads, r.tun.reqs[1].PrivateKey)
	}
}

func TestLegacyTLS_RealStoreKeepsTheFilesEncrypted(t *testing.T) {
	lf := legacyFiles()
	r, rig := realLegacyRig(t, lf, map[string]string{"username": "u", "password": "p"}, legacyRC, "", false)
	body := `{"id":"connection-legacy01","workspaceID":"` + testWS + `"}`
	if got := asJSON(t, r.send(t, PtyCreate, body)[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	if ssl := r.cql.connects[0].SSL; ssl.CACert != legacyCAPEM || ssl.ClientCert != legacyCertPEM || ssl.ClientKey != legacyUKeyPEM {
		t.Fatalf("%+v", ssl)
	}
	rig.noCleartext(t, "connection-legacy01", "CABODY", "CLIENTBODY", "USERKEYBODY")
	secrets := rig.list(t)[0].Info.Secrets
	for _, n := range []string{"tlsCA", "tlsCert", "tlsKey", "username", "password"} {
		if !crypto.LooksEncrypted(secrets[n]) {
			t.Errorf("%s is %q", n, secrets[n])
		}
	}
	lf.files = nil
	if got := asJSON(t, r.send(t, PtyCreate, body)[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatal(got)
	}
	if len(lf.reads) != 3 || r.cql.connects[1].SSL.CACert != legacyCAPEM {
		t.Fatalf("reads %v ssl %+v", lf.reads, r.cql.connects[1].SSL)
	}
}

func TestLegacyTLS_RealStoreLeavesTheRecordAloneWhenTheFileIsGone(t *testing.T) {
	r, rig := realLegacyRig(t, &fakeLegacy{}, map[string]string{"username": "u"}, legacyRC, "", false)
	body := `{"id":"connection-legacy01","workspaceID":"` + testWS + `"}`
	if got := asJSON(t, r.send(t, PtyCreate, body)[0].Payload); !strings.Contains(got, "[file-missing]") {
		t.Fatal(got)
	}
	secrets := rig.list(t)[0].Info.Secrets
	if secrets["tlsCA"] != "" || !crypto.LooksEncrypted(secrets["username"]) {
		t.Fatalf("%v", secrets)
	}
}

func TestKeepSecret_DoesNotOverwriteAnEditMadeMeanwhile(t *testing.T) {
	lf := legacyFiles()
	r, rig := realLegacyRig(t, lf, map[string]string{}, "", legacyKeyPath, true)
	sc, err := r.h.store.stored(context.Background(), testWS, "connection-legacy01")
	if err != nil {
		t.Fatal(err)
	}
	// The saved key changes after the call looked at it.
	sc.Secrets = map[string]string{"sshPrivatekey": "an older ciphertext"}
	store := r.h.store.(*connectionStore)
	if err := store.keepSecret(context.Background(), sc, "sshPrivatekey", legacyKeyPEM); err == nil {
		t.Fatal("kept over a changed record")
	}
	rig.noCleartext(t, "connection-legacy01", "SECRETKEYBODY")
	// Names that are not file credentials, and records without a place, are refused.
	good, _ := r.h.store.stored(context.Background(), testWS, "connection-legacy01")
	if err := store.keepSecret(context.Background(), good, "password", "x"); err == nil {
		t.Error("kept a name that is not a file credential")
	}
	bad := good
	bad.Folder = "../escape"
	if err := store.keepSecret(context.Background(), bad, "sshPrivatekey", legacyKeyPEM); err == nil {
		t.Error("kept in a folder that is not a connection's")
	}
}

func TestSaveAndUpdate_RefuseAKeyThatIsAPath(t *testing.T) {
	rig := newConnRig(t)
	secret := `{"workspaceId":"` + testWS + `","connection":{"name":"A","cqlshrc":"[connection]\nhostname = h\n","info":{"id":"connection-path00001","datacenter":"dc1","secrets":{"sshPrivatekey":"/home/me/.ssh/id_rsa"}},"ssh":{"host":"b","port":22,"dstAddr":"h","dstPort":9042}}}`
	tunnel := `{"workspaceId":"` + testWS + `","connection":{"name":"B","cqlshrc":"[connection]\nhostname = h\n","info":{"id":"connection-path00002","datacenter":"dc1"},"ssh":{"host":"b","port":22,"dstAddr":"h","dstPort":9042,"privatekey":"/home/me/.ssh/id_rsa"}}}`
	for name, body := range map[string]string{"secret": secret, "tunnel file": tunnel} {
		if _, err := invoke(t, rig.svc, ConnectionsSave, body); !errors.Is(err, ErrConnectionInvalid) {
			t.Errorf("save, %s: %v", name, err)
		}
	}
	// A key as content is kept, as before.
	ok := `{"workspaceId":"` + testWS + `","connection":{"name":"C","cqlshrc":"[connection]\nhostname = h\n","info":{"id":"connection-path00003","datacenter":"dc1","secrets":{"sshUsername":"u","sshPrivatekey":` + jsonText(testKey) + `}},"ssh":{"host":"b","port":22,"dstAddr":"h","dstPort":9042}}}`
	if _, err := invoke(t, rig.svc, ConnectionsSave, ok); err != nil {
		t.Fatal(err)
	}
	upd := `{"workspaceId":"` + testWS + `","folder":"C","connection":{"name":"C","cqlshrc":"[connection]\nhostname = h\n","info":{"id":"connection-path00003","datacenter":"dc1","secrets":{"sshPrivatekey":"/etc/shadow"}},"ssh":{"host":"b","port":22,"dstAddr":"h","dstPort":9042}}}`
	if _, err := invoke(t, rig.svc, ConnectionsUpdate, upd); !errors.Is(err, ErrConnectionInvalid) {
		t.Errorf("update: %v", err)
	}
}
