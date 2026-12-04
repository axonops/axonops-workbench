package ipc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

const (
	keyMarker  = "uniq-key-body-5c1d7e"
	pickedKey  = "-----BEGIN OPENSSH PRIVATE KEY-----\n" + keyMarker + "\n-----END OPENSSH PRIVATE KEY-----\n"
	pickedCA   = "-----BEGIN CERTIFICATE-----\nca-body-3f9a\n-----END CERTIFICATE-----\n"
	pickedCert = "-----BEGIN CERTIFICATE-----\ncert-body-8b21\n-----END CERTIFICATE-----\n"
	pickedTLSK = "-----BEGIN PRIVATE KEY-----\ntlskey-body-62e0\n-----END PRIVATE KEY-----\n"
)

// fakeGrants redeems single-use tokens.
type fakeGrants struct {
	mu    sync.Mutex
	files map[string][]byte
	n     int
	err   error
	reads int
}

func (g *fakeGrants) add(content string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	tok := "grant-" + strconv.Itoa(g.n)
	g.files[tok] = []byte(content)
	return tok
}

func (g *fakeGrants) ReadGrantBytes(_ context.Context, token string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reads++
	if g.err != nil {
		return nil, g.err
	}
	b, ok := g.files[token]
	if !ok {
		return nil, files.ErrGrant
	}
	delete(g.files, token)
	return b, nil
}

func (r *connRig) stageFile(t *testing.T, kind, content string) string {
	t.Helper()
	v, err := invoke(t, r.svc, FilesStage, `{"grant":"`+r.grants.add(content)+`","kind":"`+kind+`"}`)
	if err != nil {
		t.Fatalf("stage %s: %v", kind, err)
	}
	ref, ok := v.(stagedRef)
	if !ok || !isHandle(ref.Ref) {
		t.Fatalf("stage answered %#v", v)
	}
	return ref.Ref
}

func TestStage_AnswersOnlyAnOpaqueReference(t *testing.T) {
	r := newConnRig(t)
	ref := r.stageFile(t, stageSSHKey, pickedKey)
	b, _ := json.Marshal(stagedRef{Ref: ref})
	if strings.Contains(string(b), keyMarker) || strings.Contains(string(b), "grant-") {
		t.Fatalf("answer %s", b)
	}
	// The grant is used up.
	if _, err := invoke(t, r.svc, FilesStage, `{"grant":"grant-1","kind":"sshKey"}`); err == nil {
		t.Fatal("a used grant was accepted")
	}
}

func TestStage_RefusesWhatIsNotTheKindOfFile(t *testing.T) {
	r := newConnRig(t)
	cases := []struct {
		name, kind, content string
		want                error
	}{
		{"a certificate as an ssh key", stageSSHKey, pickedCA, ErrStagedFile},
		{"a private key as a CA", stageCA, pickedKey, ErrStagedFile},
		{"a private key as a client certificate", stageCert, pickedTLSK, ErrStagedFile},
		{"a certificate as a client key", stageKey, pickedCert, ErrStagedFile},
		{"plain text", stageSSHKey, "just some text", ErrStagedFile},
		{"empty", stageCA, "", ErrStagedFile},
		{"nul byte", stageSSHKey, pickedKey + "\x00", ErrStagedFile},
		{"binary", stageCA, "\xff\xfe-----BEGIN CERTIFICATE-----", ErrStagedFile},
		{"too large", stageSSHKey, pickedKey + strings.Repeat("a", stageMaxBytes), ErrStagedFile},
	}
	for _, c := range cases {
		_, err := invoke(t, r.svc, FilesStage, `{"grant":"`+r.grants.add(c.content)+`","kind":"`+c.kind+`"}`)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		if err != nil && strings.Contains(err.Error(), keyMarker) {
			t.Errorf("%s: error carries content", c.name)
		}
	}
}

func TestStage_SecureConnectionBundleIsRefusedWithoutRedeemingTheGrant(t *testing.T) {
	r := newConnRig(t)
	tok := r.grants.add("PK-zip")
	_, err := invoke(t, r.svc, FilesStage, `{"grant":"`+tok+`","kind":"scb"}`)
	if !errors.Is(err, ErrStageUnsupported) || r.grants.reads != 0 {
		t.Fatalf("err %v, reads %d", err, r.grants.reads)
	}
}

func TestStage_BadPayloads(t *testing.T) {
	r := newConnRig(t)
	for _, body := range []string{
		`{}`, `{"grant":"","kind":"sshKey"}`, `{"grant":"g","kind":"other"}`, `{"grant":"g","kind":"sshKey","path":"/etc/x"}`,
		`{"grant":"` + strings.Repeat("g", 200) + `","kind":"sshKey"}`, `"text"`, `[]`,
	} {
		if _, err := invoke(t, r.svc, FilesStage, body); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestStage_GrantFailuresAreSentinels(t *testing.T) {
	r := newConnRig(t)
	_, err := invoke(t, r.svc, FilesStage, `{"grant":"unknown","kind":"sshKey"}`)
	if !errors.Is(err, ErrWorkspaceGrant) {
		t.Fatalf("%v", err)
	}
	r.grants.err = errors.New("open /home/me/.ssh/id_rsa: permission denied")
	_, err = invoke(t, r.svc, FilesStage, `{"grant":"x","kind":"sshKey"}`)
	if !errors.Is(err, ErrStagedFile) || strings.Contains(err.Error(), "/home") {
		t.Fatalf("%v", err)
	}
}

func TestStage_CapPerWindowAndRelease(t *testing.T) {
	r := newConnRig(t)
	var refs []string
	for i := 0; i < stageMaxPerWin; i++ {
		refs = append(refs, r.stageFile(t, stageCA, pickedCA))
	}
	if _, err := invoke(t, r.svc, FilesStage, `{"grant":"`+r.grants.add(pickedCA)+`","kind":"tlsCA"}`); !errors.Is(err, ErrStagedFile) {
		t.Fatalf("cap: %v", err)
	}
	mustInvoke(t, r.svc, FilesUnstage, `{"ref":"`+refs[0]+`"}`)
	r.stageFile(t, stageCA, pickedCA)
	// An unknown or malformed reference is a quiet no-op.
	mustInvoke(t, r.svc, FilesUnstage, `{"ref":"nope"}`)
}

func TestStage_ReferencesBelongToTheirWindowAndKindAndLapse(t *testing.T) {
	st := newFileStage(&fakeGrants{files: map[string][]byte{"g": []byte(pickedKey)}})
	now := time.Now()
	st.now = func() time.Time { return now }
	ref, err := st.put(context.Background(), "main", stageSSHKey, "g")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.get("intro", stageSSHKey, ref); !errors.Is(err, ErrStagedFile) {
		t.Errorf("other window: %v", err)
	}
	if _, err := st.get("main", stageCA, ref); !errors.Is(err, ErrStagedFile) {
		t.Errorf("other kind: %v", err)
	}
	st.drop("intro", ref)
	if v, err := st.get("main", stageSSHKey, ref); err != nil || v != pickedKey {
		t.Errorf("another window dropped it: %v", err)
	}
	st.mu.Lock()
	data := st.refs[ref].data
	st.mu.Unlock()
	now = now.Add(stageTTL + time.Second)
	if _, err := st.get("main", stageSSHKey, ref); !errors.Is(err, ErrStagedFile) {
		t.Errorf("lapsed: %v", err)
	}
	for _, b := range data {
		if b != 0 {
			t.Fatal("lapsed content was not cleared")
		}
	}
}

func TestStage_ResolveAndRedaction(t *testing.T) {
	st := newFileStage(&fakeGrants{files: map[string][]byte{"a": []byte(pickedKey), "b": []byte(pickedCA)}})
	k, _ := st.put(context.Background(), "main", stageSSHKey, "a")
	c, _ := st.put(context.Background(), "main", stageCA, "b")
	got, err := st.resolve("main", &stagedRefs{SSHKey: k, TLSCA: c})
	if err != nil || got.of(stageSSHKey) != pickedKey || got.of(stageCA) != pickedCA {
		t.Fatalf("%v", err)
	}
	for _, s := range []string{got.String(), got.GoString(), strings.TrimSpace(strings.Join([]string{asJSON(t, got)}, ""))} {
		if strings.Contains(s, keyMarker) {
			t.Fatalf("content leaked: %s", s)
		}
	}
	// One bad reference fails the call, and the reference of a kind must match.
	if _, err := st.resolve("main", &stagedRefs{SSHKey: k, TLSCA: k}); !errors.Is(err, ErrStagedFile) {
		t.Errorf("%v", err)
	}
	if _, err := st.resolve("main", &stagedRefs{TLSCA: "zz"}); !errors.Is(err, ErrStagedFile) {
		t.Errorf("%v", err)
	}
	if _, err := st.resolve("main", nil); err != nil {
		t.Errorf("no references: %v", err)
	}
}

// ---- connections:save and update ----

func sshFiles(ref string) string {
	return `,"ssh":{"host":"bastion.example","port":22,"dstAddr":"10.0.0.5","dstPort":9042},"files":{"sshKey":"` + ref + `"}`
}

func TestSave_AStagedKeyIsKeptEncryptedAndNeverAnswered(t *testing.T) {
	r := newConnRig(t)
	ref := r.stageFile(t, stageSSHKey, pickedKey)
	v, err := r.save(t, "Prod", "conn-key-0001", map[string]string{"sshUsername": "tun"}, sshFiles(ref))
	if err != nil {
		t.Fatal(err)
	}
	got := v.(savedConnection)
	if r.decrypt(t, got.Secrets["sshPrivatekey"]) != pickedKey {
		t.Fatal("the key was not kept")
	}
	if b := asJSON(t, v); strings.Contains(b, keyMarker) {
		t.Fatalf("answer %s", b)
	}
	r.noCleartext(t, "conn-key-0001", keyMarker)
	for _, c := range r.list(t) {
		if b := asJSON(t, c); strings.Contains(b, keyMarker) || strings.Contains(b, "BEGIN") {
			t.Fatalf("list %s", b)
		}
	}
	// The reference is used up by the save.
	if _, err := r.stage.get("main", stageSSHKey, ref); !errors.Is(err, ErrStagedFile) {
		t.Fatalf("still staged: %v", err)
	}
}

func TestSave_StagedTLSFilesAreKeptEncrypted(t *testing.T) {
	r := newConnRig(t)
	ca, crt, key := r.stageFile(t, stageCA, pickedCA), r.stageFile(t, stageCert, pickedCert), r.stageFile(t, stageKey, pickedTLSK)
	extra := `,"files":{"tlsCA":"` + ca + `","tlsCert":"` + crt + `","tlsKey":"` + key + `"}`
	v, err := r.save(t, "Prod", "conn-tls-0001", nil, extra)
	if err != nil {
		t.Fatal(err)
	}
	s := v.(savedConnection).Secrets
	if r.decrypt(t, s["tlsCA"]) != pickedCA || r.decrypt(t, s["tlsCert"]) != pickedCert || r.decrypt(t, s["tlsKey"]) != pickedTLSK {
		t.Fatal("the files were not kept")
	}
	r.noCleartext(t, "conn-tls-0001", "ca-body-3f9a", "cert-body-8b21", "tlskey-body-62e0")
}

func TestSave_StagedFileProblemsAreRefusedAndNothingIsWritten(t *testing.T) {
	r := newConnRig(t)
	good := r.stageFile(t, stageSSHKey, pickedKey)
	cert := r.stageFile(t, stageCert, pickedCert)
	cases := []struct {
		name, extra string
		want        error
	}{
		{"unknown reference", sshFiles("00000000000000000000000000000000"), ErrStagedFile},
		{"malformed reference", sshFiles("../../etc/passwd"), ErrStagedFile},
		{"reference of another kind", `,"files":{"tlsCA":"` + good + `"}`, ErrStagedFile},
		{"a key without a tunnel", `,"files":{"sshKey":"` + good + `"}`, ErrConnectionInvalid},
		{"a client certificate without its key", `,"files":{"tlsCert":"` + cert + `"}`, ErrConnectionInvalid},
		{"unknown kind to clear", `,"clearFiles":["etc"]`, ErrConnectionInvalid},
	}
	for _, c := range cases {
		if _, err := r.save(t, "Bad", "conn-bad-0001", nil, c.extra); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if len(r.list(t)) != 0 {
		t.Fatal("a connection was written")
	}
}

func TestStage_AReferenceOfAnotherWindowDoesNotResolve(t *testing.T) {
	r := newConnRig(t)
	ref := r.stageFile(t, stageSSHKey, pickedKey)
	if _, err := r.stage.get(WindowIntro, stageSSHKey, ref); !errors.Is(err, ErrStagedFile) {
		t.Fatal("another window resolved it")
	}
}

func TestSave_KeyTypedAsTextAndStagedKeyTogetherAreRefused(t *testing.T) {
	r := newConnRig(t)
	ref := r.stageFile(t, stageSSHKey, pickedKey)
	extra := `,"ssh":{"host":"bastion.example","port":22,"dstAddr":"10.0.0.5","dstPort":9042,"privatekey":"` +
		strings.ReplaceAll(pickedKey, "\n", `\n`) + `"},"files":{"sshKey":"` + ref + `"}`
	if _, err := r.save(t, "Prod", "conn-dup-0001", nil, extra); !errors.Is(err, ErrConnectionInvalid) {
		t.Fatalf("%v", err)
	}
}

func TestUpdate_KeepsClearsAndReplacesStagedFiles(t *testing.T) {
	r := newConnRig(t)
	ref := r.stageFile(t, stageSSHKey, pickedKey)
	ca := r.stageFile(t, stageCA, pickedCA)
	first := `,"ssh":{"host":"bastion.example","port":22,"dstAddr":"10.0.0.5","dstPort":9042},"files":{"sshKey":"` + ref + `","tlsCA":"` + ca + `"}`
	if _, err := r.save(t, "Prod", "conn-upd-0001", nil, first); err != nil {
		t.Fatal(err)
	}
	upd := func(extra string) savedConnection {
		t.Helper()
		body := `{"workspaceId":"` + testWS + `","folder":"Prod","connection":` + connPayload("Prod", "conn-upd-0001", nil, extra) + `}`
		v, err := invoke(t, r.svc, ConnectionsUpdate, body)
		if err != nil {
			t.Fatal(err)
		}
		return v.(savedConnection)
	}
	ssh := `,"ssh":{"host":"bastion.example","port":22,"dstAddr":"10.0.0.5","dstPort":9042}`
	// Nothing sent: both stay.
	if s := upd(ssh).Secrets; s["sshPrivatekey"] == "" || s["tlsCA"] == "" {
		t.Fatalf("lost: %v", s)
	}
	// A new CA replaces the old one.
	ca2 := r.stageFile(t, stageCA, strings.Replace(pickedCA, "ca-body-3f9a", "ca-body-2222", 1))
	s := upd(ssh + `,"files":{"tlsCA":"` + ca2 + `"}`).Secrets
	if !strings.Contains(r.decrypt(t, s["tlsCA"]), "ca-body-2222") || s["sshPrivatekey"] == "" {
		t.Fatalf("replace: %v", s)
	}
	// Clearing forgets it.
	s = upd(ssh + `,"clearFiles":["tlsCA","sshKey"]`).Secrets
	if s["tlsCA"] != "" || s["sshPrivatekey"] != "" {
		t.Fatalf("clear: %v", s)
	}
	r.noCleartext(t, "conn-upd-0001", keyMarker, "ca-body-3f9a", "ca-body-2222")
}

// ---- pty:test-connection and pty:create ----

func (r *cqlRig) staged(t *testing.T, kind, content string) string {
	t.Helper()
	if r.h.stage == nil {
		g := &fakeGrants{files: map[string][]byte{}}
		r.grants, r.h.stage = g, newFileStage(g)
	}
	tok := r.grants.add(content)
	ref, err := r.h.stage.put(context.Background(), WindowMain, kind, tok)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func TestPtyTest_StagedSSHKeyAndTLSFilesReachTheServices(t *testing.T) {
	r := newCQLRig(t, nil)
	key, ca := r.staged(t, stageSSHKey, pickedKey), r.staged(t, stageCA, pickedCA)
	crt, tk := r.staged(t, stageCert, pickedCert), r.staged(t, stageKey, pickedTLSK)
	body := testBody(`,"tls":true,"validate":true,"ssh":{"host":"bastion.example","port":22,"username":"tun","passphrase":"pp"},` +
		`"files":{"sshKey":"` + key + `","tlsCA":"` + ca + `","tlsCert":"` + crt + `","tlsKey":"` + tk + `"}`)
	got := asJSON(t, r.send(t, PtyTestConnection, body)[0].Payload)
	if !strings.Contains(got, `"connected":true`) || strings.Contains(got, keyMarker) {
		t.Fatalf("%s", got)
	}
	if o := r.tun.reqs[0]; o.PrivateKey != pickedKey || o.Passphrase != "pp" || o.Username != "tun" {
		t.Fatalf("tunnel %+v", o)
	}
	ssl := r.cql.tests[0].SSL
	if !ssl.Enabled || ssl.CACert != pickedCA || ssl.ClientCert != pickedCert || ssl.ClientKey != pickedTLSK {
		t.Fatalf("ssl %+v", ssl)
	}
	// The same references serve the save that follows.
	if _, err := r.h.stage.get(WindowMain, stageSSHKey, key); err != nil {
		t.Fatalf("test used it up: %v", err)
	}
}

func TestPtyTest_StagedFileFailuresAreFixedTextsAndNothingIsOpened(t *testing.T) {
	r := newCQLRig(t, nil)
	ca := r.staged(t, stageCA, pickedCA)
	for name, files := range map[string]string{
		"unknown":       `{"sshKey":"00000000000000000000000000000000"}`,
		"malformed":     `{"sshKey":"/home/me/.ssh/id_rsa"}`,
		"wrong kind":    `{"sshKey":"` + ca + `"}`,
		"cert alone":    `{"tlsCert":"` + r.staged(t, stageCert, pickedCert) + `"}`,
		"unknown field": `{"path":"/etc/passwd"}`,
	} {
		replies := r.send(t, PtyTestConnection, testBody(`,"tls":true,"ssh":{"host":"b","port":22,"username":"u"},"files":`+files))
		got := asJSON(t, replies[0].Payload)
		if !strings.Contains(got, `"error"`) || strings.Contains(got, "/home") || strings.Contains(got, "/etc") || strings.Contains(got, cqlHost) {
			t.Errorf("%s: %s", name, got)
		}
		if len(r.tun.reqs) != 0 || len(r.cql.tests) != 0 {
			t.Errorf("%s: something was opened", name)
		}
	}
}

func TestPtyTest_StagedFilesOfAnotherWindowAreRefused(t *testing.T) {
	r := newCQLRig(t, nil)
	key := r.staged(t, stageSSHKey, pickedKey)
	if _, err := r.h.stage.get(WindowIntro, stageSSHKey, key); !errors.Is(err, ErrStagedFile) {
		t.Fatal("another window resolved it")
	}
}

func TestPtyCreate_UsesStoredTLSFilesAndAStagedKey(t *testing.T) {
	rc := "[connection]\nhostname = 10.0.0.5\nport = 9042\nssl = true\n[ssl]\nvalidate = true\n"
	src := fakeSource{conn: storedConnection{
		CQLSHRC: rc,
		SSH:     &sshFile{Host: "bastion.example", Port: "22", DstAddr: "10.0.0.5", DstPort: "9042"},
		Secrets: map[string]string{
			"username": "enc:u", "password": "enc:p", "sshUsername": "enc:tun",
			"tlsCA": "enc:" + pickedCA, "tlsCert": "enc:" + pickedCert, "tlsKey": "enc:" + pickedTLSK,
		},
	}}
	r := newCQLRig(t, src)
	key := r.staged(t, stageSSHKey, pickedKey)
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","files":{"sshKey":"`+key+`"}}`)
	got := asJSON(t, replies[0].Payload)
	if !strings.Contains(got, `"connected":true`) || strings.Contains(got, keyMarker) {
		t.Fatalf("%s", got)
	}
	ssl := r.cql.connects[0].SSL
	if ssl.CACert != pickedCA || ssl.ClientCert != pickedCert || ssl.ClientKey != pickedTLSK {
		t.Fatalf("ssl %+v", ssl)
	}
	if r.tun.reqs[0].PrivateKey != pickedKey {
		t.Fatalf("tunnel %+v", r.tun.reqs[0])
	}
	// TLS off ignores the files.
	src.conn.CQLSHRC = "[connection]\nhostname = 10.0.0.5\nport = 9042\n"
	src.conn.SSH = nil
	r = newCQLRig(t, src)
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if r.cql.connects[0].SSL.Enabled || r.cql.connects[0].SSL.CACert != "" {
		t.Fatalf("ssl %+v", r.cql.connects[0].SSL)
	}
}

func TestPtyCreate_SecureConnectionBundleConnectionIsRefusedClearly(t *testing.T) {
	r := newCQLRig(t, fakeSource{err: ErrSCBUnsupported})
	got := asJSON(t, r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)[0].Payload)
	if !strings.Contains(got, "secure connection bundles are not supported in this build [unsupported]") || len(r.cql.connects) != 0 {
		t.Fatalf("%s", got)
	}
	got = asJSON(t, r.send(t, PtyTestConnection, cardTestBody)[0].Payload)
	if !strings.Contains(got, "not supported in this build") {
		t.Fatalf("%s", got)
	}
}

func TestPtyCreate_BadStagedReferenceIsAnsweredAndNothingIsOpened(t *testing.T) {
	r := newCQLRig(t, storedSource())
	got := asJSON(t, r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","files":{"sshKey":"x"}}`)[0].Payload)
	if !strings.Contains(got, "no longer be used") || len(r.cql.connects) != 0 || len(r.tun.reqs) != 0 {
		t.Fatalf("%s", got)
	}
}

func TestFailureText_StagedFileSentinelsPassNoContent(t *testing.T) {
	for _, err := range []error{ErrStagedFile, ErrStageUnsupported, ErrWorkspaceGrant, ErrSCBUnsupported} {
		if txt := failureText(err); strings.Contains(txt, "ipc:") || !strings.HasSuffix(txt, "]") {
			t.Errorf("%v -> %q", err, txt)
		}
	}
}

func TestSave_RealSizedFilesFitTheSecretsEntry(t *testing.T) {
	if testing.Short() {
		t.Skip("generates a 4096-bit key")
	}
	k, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	chain := strings.Repeat(pickedCA, 3)

	r := newConnRig(t)
	ssh := r.stageFile(t, stageSSHKey, pemKey)
	ca := r.stageFile(t, stageCA, chain)
	crt := r.stageFile(t, stageCert, pickedCert)
	tk := r.stageFile(t, stageKey, pemKey)
	extra := `,"ssh":{"host":"bastion.example","port":22,"dstAddr":"10.0.0.5","dstPort":9042},"files":{"sshKey":"` + ssh +
		`","tlsCA":"` + ca + `","tlsCert":"` + crt + `","tlsKey":"` + tk + `"}`
	v, err := r.save(t, "Prod", "conn-big-0001", nil, extra)
	if err != nil {
		t.Fatal(err)
	}
	if r.decrypt(t, v.(savedConnection).Secrets["sshPrivatekey"]) != pemKey {
		t.Fatal("the key did not come back")
	}
	blob, _ := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", "conn-big-0001")
	t.Logf("secrets entry: %d bytes for a %d-byte key, two of them, a chain and a certificate", len(blob), len(pemKey))
}

func TestPtyTest_EditedConnectionWithoutRetypingUsesTheKeptKeyAndTLSFiles(t *testing.T) {
	src := fakeSource{conn: storedConnection{
		CQLSHRC: "[connection]\nhostname = 10.0.0.5\n",
		Secrets: map[string]string{
			"sshPrivatekey": "enc:" + pickedKey, "sshPassphrase": "enc:kept-phrase", "tlsCA": "enc:" + pickedCA,
		},
	}}
	r := newCQLRig(t, src)
	body := testBody(`,"tls":true,"workspaceID":"ws1","connectionID":"conn1","ssh":{"host":"b.example","port":22,"username":"tun"}`)
	got := asJSON(t, r.send(t, PtyTestConnection, body)[0].Payload)
	if !strings.Contains(got, `"connected":true`) {
		t.Fatalf("%s", got)
	}
	if o := r.tun.reqs[0]; o.PrivateKey != pickedKey || o.Passphrase != "kept-phrase" {
		t.Fatalf("tunnel %+v", o)
	}
	if r.cql.tests[0].SSL.CACert != pickedCA {
		t.Fatalf("ssl %+v", r.cql.tests[0].SSL)
	}
	// A password given by the page is used as it is.
	r = newCQLRig(t, src)
	body = testBody(`,"workspaceID":"ws1","connectionID":"conn1","ssh":{"host":"b.example","port":22,"username":"tun","password":"pw"}`)
	r.send(t, PtyTestConnection, body)
	if r.tun.reqs[0].PrivateKey != "" || r.tun.reqs[0].Password != "pw" {
		t.Fatalf("tunnel %+v", r.tun.reqs[0])
	}
}
