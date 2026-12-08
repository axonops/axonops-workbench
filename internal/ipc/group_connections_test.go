package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/files"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
	"github.com/axonops/axonops-workbench/internal/services/keychain/keychaintest"
)

const (
	testWS       = "workspace-abc1234567"
	testPassword = "Zq9!hunter-two"
	testUser     = "cass-admin-7"
	testSSHPass  = "tunnel-pass-4471"
	testPassph   = "key-phrase-8820"
	testKey      = "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA-test-key-material\n-----END OPENSSH PRIVATE KEY-----\n"
)

type connRig struct {
	svc  *Service
	dir  string
	kc   *keychaintest.Store // the connection secrets
	keys *keychaintest.Store // the app's key pair
	mgr  *crypto.Manager
	// grants stand in for picked files; stage keeps them for the calls.
	grants *fakeGrants
	stage  *fileStage
}

func newConnRig(t *testing.T) *connRig {
	t.Helper()
	r := &connRig{
		dir:  filepath.Join(t.TempDir(), "workspaces"),
		kc:   keychaintest.New(),
		keys: keychaintest.New(),
	}
	r.restart(t, r.keys)
	mustInvoke(t, r.svc, WorkspacesCreate, `{"id":"`+testWS+`","name":"Main","color":"#0e8cc4"}`)
	return r
}

// restart builds new objects over the same folder and keychain; keys is the
// store of the key pair, so a different one is a new key.
func (r *connRig) restart(t *testing.T, keys *keychaintest.Store) {
	t.Helper()
	mgr, err := files.NewManager([]files.RootSpec{{Name: files.RootWorkspaces, Dir: r.dir}})
	if err != nil {
		t.Fatal(err)
	}
	f := files.NewService(mgr)
	r.mgr = crypto.NewManager(keys, nil)
	if r.grants == nil {
		r.grants = &fakeGrants{files: map[string][]byte{}}
	}
	r.stage = newFileStage(r.grants)
	entries := append(workspaceEntries(f), connectionEntries(f, keychain.NewService(r.kc), crypto.NewService(r.mgr), r.stage)...)
	entries = append(entries, stageEntries(r.stage)...)
	entries = append(entries, userFileEntries(f, nil)...)
	r.svc = serviceOf(t, WindowMain, entries)
}

func connPayload(name, id string, secrets map[string]string, extra string) string {
	sec := ""
	if secrets != nil {
		b, _ := json.Marshal(secrets)
		sec = `,"secrets":` + string(b)
	}
	return `{"name":"` + name + `","cqlshrc":"[connection]\nhostname = 10.0.0.5\nport = 9042\n",` +
		`"info":{"id":"` + id + `","datacenter":"dc1"` + sec + `}` + extra + `}`
}

func (r *connRig) save(t *testing.T, name, id string, secrets map[string]string, extra string) (any, error) {
	t.Helper()
	return invoke(t, r.svc, ConnectionsSave, `{"workspaceId":"`+testWS+`","connection":`+connPayload(name, id, secrets, extra)+`}`)
}

func (r *connRig) list(t *testing.T) []connectionView {
	t.Helper()
	v := mustInvoke(t, r.svc, ConnectionsList, `{"workspaceId":"`+testWS+`"}`)
	l, ok := v.([]connectionView)
	if !ok {
		t.Fatalf("list returned %T", v)
	}
	return l
}

func (r *connRig) base(parts ...string) string {
	return filepath.Join(append([]string{r.dir, "Main"}, parts...)...)
}

// noCleartext fails when any of the values is in a file below the data
// folder or in what the keychain holds for the connection.
func (r *connRig) noCleartext(t *testing.T, id string, values ...string) {
	t.Helper()
	err := filepath.WalkDir(r.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		for _, v := range values {
			if strings.Contains(string(b), v) {
				t.Errorf("%s holds a cleartext secret", strings.TrimPrefix(p, r.dir))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if blob, gerr := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", id); gerr == nil {
		for _, v := range values {
			if strings.Contains(blob, v) {
				t.Errorf("the keychain entry holds a cleartext secret")
			}
		}
		var m map[string]string
		if json.Unmarshal([]byte(blob), &m) != nil {
			t.Fatalf("the keychain entry is not a set of values")
		}
		for k, v := range m {
			if !crypto.LooksEncrypted(v) {
				t.Errorf("%s is not a ciphertext in the keychain", k)
			}
		}
	}
}

func (r *connRig) decrypt(t *testing.T, ct string) string {
	t.Helper()
	out, err := r.mgr.Decrypt(context.Background(), ct)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var allSecrets = map[string]string{"username": testUser, "password": testPassword}

func TestConnections_SaveListPersist(t *testing.T) {
	r := newConnRig(t)
	if l := r.list(t); len(l) != 0 {
		t.Fatalf("fresh list = %+v", l)
	}
	got, err := r.save(t, "Prod One", "connection-aaa1111111", allSecrets, "")
	if err != nil {
		t.Fatal(err)
	}
	saved := got.(savedConnection)
	if len(saved.Secrets) != 2 || !crypto.LooksEncrypted(saved.Secrets["password"]) {
		t.Fatalf("saved secrets = %v", saved.Secrets)
	}
	for _, again := range []*connRig{r} {
		l := again.list(t)
		if len(l) != 1 || l[0].Name != "Prod One" || l[0].Folder != "Prod One" || l[0].Info.ID != "connection-aaa1111111" {
			t.Fatalf("list = %+v", l)
		}
		if !strings.Contains(l[0].CQLSHRC, "hostname = 10.0.0.5") || l[0].Info.Datacenter != "dc1" || l[0].SSH != nil {
			t.Fatalf("list = %+v", l[0])
		}
		if again.decrypt(t, l[0].Info.Secrets["password"]) != testPassword || again.decrypt(t, l[0].Info.Secrets["username"]) != testUser {
			t.Fatal("the stored ciphertexts do not open to what was saved")
		}
	}
	r.noCleartext(t, "connection-aaa1111111", testPassword, testUser)

	// A restart: new objects over the same folder and keychain.
	r.restart(t, r.keys)
	if l := r.list(t); len(l) != 1 || l[0].Info.Secrets["password"] != saved.Secrets["password"] {
		t.Fatalf("after restart = %+v", l)
	}

	// Electron's layout, and private.
	for _, rel := range []string{"connections.json", "Prod One/info.json", "Prod One/config/cqlsh.rc", "Prod One/config/ssh-tunnel.json"} {
		if _, err := os.Stat(r.base(filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}
	for _, d := range []string{"logs", "snapshots"} {
		if fi, err := os.Stat(r.base("Prod One", d)); err != nil || !fi.IsDir() {
			t.Errorf("%s folder: %v", d, err)
		}
	}
	if runtime.GOOS != "windows" {
		for p, mode := range map[string]os.FileMode{
			r.base("Prod One"): 0o700, r.base("connections.json"): 0o600,
			r.base("Prod One", "info.json"): 0o600, r.base("Prod One", "config"): 0o700,
		} {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != mode {
				t.Errorf("%s: %v, %v want %v", filepath.Base(p), fi, err, mode)
			}
		}
	}
	// info.json has no credentials in it, whatever the page sent.
	var info map[string]any
	b, _ := os.ReadFile(r.base("Prod One", "info.json"))
	if json.Unmarshal(b, &info) != nil || info["secrets"] != nil || info["id"] != "connection-aaa1111111" {
		t.Fatalf("info.json = %s", b)
	}
}

func TestConnections_SSHTunnelSecretsAreEncrypted(t *testing.T) {
	r := newConnRig(t)
	secrets := map[string]string{"username": testUser, "password": testPassword, "sshUsername": "tun", "sshPassword": testSSHPass, "sshPassphrase": testPassph}
	ssh := `,"ssh":{"host":"bastion.example","port":2222,"dstAddr":"10.0.0.5","dstPort":"9042","privatekey":` + jsonString(testKey) + `,"passphrase":"` + testPassph + `"}`
	if _, err := r.save(t, "Tunnelled", "connection-bbb2222222", secrets, ssh); err != nil {
		t.Fatal(err)
	}
	l := r.list(t)
	if len(l) != 1 || l[0].SSH == nil || *l[0].SSH != (sshFile{Host: "bastion.example", Port: "2222", DstAddr: "10.0.0.5", DstPort: "9042"}) {
		t.Fatalf("list = %+v", l)
	}
	for _, k := range []string{"username", "password", "sshUsername", "sshPassword", "sshPassphrase", "sshPrivatekey"} {
		if !crypto.LooksEncrypted(l[0].Info.Secrets[k]) {
			t.Errorf("%s is not a ciphertext", k)
		}
	}
	if r.decrypt(t, l[0].Info.Secrets["sshPrivatekey"]) != testKey {
		t.Fatal("the private key does not open to what was saved")
	}
	r.noCleartext(t, "connection-bbb2222222", testPassword, testUser, testSSHPass, testPassph, "OPENSSH PRIVATE KEY", "tun\"")
}

// "Save SSH credentials locally" cleared drops what the prompt asks for (the
// username, password and passphrase) and keeps the private key, which the
// prompt has no field for, as 1.2.6 did.
func TestConnections_SSHCredentialsAskedKeepThePrivateKey(t *testing.T) {
	r := newConnRig(t)
	secrets := map[string]string{"sshUsername": "tun", "sshPassword": testSSHPass, "sshPassphrase": testPassph}
	ssh := `,"ssh":{"host":"bastion.example","port":2222,"dstAddr":"10.0.0.5","dstPort":"9042","privatekey":` + jsonString(testKey) + `}`
	payload := strings.Replace(connPayload("Keyed", "connection-kkk1111111", secrets, ssh), `"datacenter":"dc1"`, `"datacenter":"dc1","credentials":{"ssh":true}`, 1)
	if _, err := invoke(t, r.svc, ConnectionsSave, `{"workspaceId":"`+testWS+`","connection":`+payload+`}`); err != nil {
		t.Fatal(err)
	}
	l := r.list(t)
	if len(l) != 1 || l[0].Info.Credentials == nil || !l[0].Info.Credentials.SSH {
		t.Fatalf("list = %+v", l)
	}
	for _, k := range []string{"sshUsername", "sshPassword", "sshPassphrase"} {
		if _, ok := l[0].Info.Secrets[k]; ok {
			t.Errorf("%s was kept", k)
		}
	}
	if k, ok := l[0].Info.Secrets["sshPrivatekey"]; !ok || r.decrypt(t, k) != testKey {
		t.Fatal("the private key was dropped")
	}
	// Without a tunnel the key goes too.
	if _, err := invoke(t, r.svc, ConnectionsUpdate, `{"workspaceId":"`+testWS+`","folder":"Keyed","connection":`+connPayload("Keyed", "connection-kkk1111111", nil, "")+`}`); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.list(t)[0].Info.Secrets["sshPrivatekey"]; ok {
		t.Fatal("the private key outlived the tunnel")
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestConnections_UpdateRenamesAndKeepsSecrets(t *testing.T) {
	r := newConnRig(t)
	if _, err := r.save(t, "Alpha", "connection-ccc3333333", allSecrets, ""); err != nil {
		t.Fatal(err)
	}
	before := r.list(t)[0].Info.Secrets
	upd := func(folder, name string, secrets map[string]string, extra string) (any, error) {
		return invoke(t, r.svc, ConnectionsUpdate, `{"workspaceId":"`+testWS+`","folder":"`+folder+`","connection":`+connPayload(name, "connection-ccc3333333", secrets, extra)+`}`)
	}
	// Renamed, no new secret sent: the stored ones stay.
	if _, err := upd("Alpha", "Beta", nil, ""); err != nil {
		t.Fatal(err)
	}
	l := r.list(t)
	if len(l) != 1 || l[0].Name != "Beta" || l[0].Folder != "Beta" || l[0].Info.Secrets["password"] != before["password"] {
		t.Fatalf("after rename = %+v", l)
	}
	if _, err := os.Stat(r.base("Alpha")); !os.IsNotExist(err) {
		t.Fatal("the old folder is still there")
	}
	// A new password replaces the old one.
	if _, err := upd("Beta", "Beta", map[string]string{"password": "second-pass-55"}, ""); err != nil {
		t.Fatal(err)
	}
	l = r.list(t)
	if r.decrypt(t, l[0].Info.Secrets["password"]) != "second-pass-55" || l[0].Info.Secrets["username"] != before["username"] {
		t.Fatal("password not replaced, or username lost")
	}
	r.noCleartext(t, "connection-ccc3333333", testPassword, "second-pass-55", testUser)
	// Asked next time: the secrets go.
	if _, err := invoke(t, r.svc, ConnectionsUpdate, `{"workspaceId":"`+testWS+`","folder":"Beta","connection":`+
		strings.Replace(connPayload("Beta", "connection-ccc3333333", nil, ""), `"datacenter":"dc1"`, `"datacenter":"dc1","credentials":{"auth":true}`, 1)+`}`); err != nil {
		t.Fatal(err)
	}
	if l = r.list(t); len(l[0].Info.Secrets) != 0 || l[0].Info.Credentials == nil || !l[0].Info.Credentials.Auth {
		t.Fatalf("after dropping = %+v", l[0].Info)
	}
	if _, err := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", "connection-ccc3333333"); err == nil {
		t.Fatal("the keychain entry is still there")
	}
	// A name already taken, and a connection that is not there.
	if _, err := r.save(t, "Gamma", "connection-ddd4444444", nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := upd("Beta", "gamma", nil, ""); !errors.Is(err, ErrConnectionDuplicate) {
		t.Fatalf("rename onto another = %v", err)
	}
	if _, err := upd("Nope", "Nope2", nil, ""); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("missing = %v", err)
	}
	// The ID is the connection's; another one is refused.
	if _, err := invoke(t, r.svc, ConnectionsUpdate, `{"workspaceId":"`+testWS+`","folder":"Beta","connection":`+connPayload("Beta", "connection-zzz9999999", nil, "")+`}`); !errors.Is(err, ErrConnectionInvalid) {
		t.Fatalf("other id = %v", err)
	}
}

func TestConnections_Delete(t *testing.T) {
	r := newConnRig(t)
	for i, n := range []string{"One", "Two"} {
		if _, err := r.save(t, n, "connection-eee555555"+string(rune('0'+i)), allSecrets, ""); err != nil {
			t.Fatal(err)
		}
	}
	del := func(folder string, keep bool) (any, error) {
		k := "false"
		if keep {
			k = "true"
		}
		return invoke(t, r.svc, ConnectionsDelete, `{"workspaceId":"`+testWS+`","folder":"`+folder+`","keepFiles":`+k+`}`)
	}
	if v, err := del("One", false); err != nil || v != true {
		t.Fatalf("delete = %v, %v", v, err)
	}
	if _, err := os.Stat(r.base("One")); !os.IsNotExist(err) {
		t.Fatal("the folder is still there")
	}
	if _, err := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", "connection-eee5555550"); err == nil {
		t.Fatal("the credentials are still in the keychain")
	}
	if l := r.list(t); len(l) != 1 || l[0].Name != "Two" {
		t.Fatalf("after delete = %+v", l)
	}
	if v, err := del("Two", true); err != nil || v != true {
		t.Fatalf("delete keeping files = %v, %v", v, err)
	}
	if _, err := os.Stat(r.base("Two")); err != nil {
		t.Fatal("the files were not kept")
	}
	if l := r.list(t); len(l) != 0 {
		t.Fatalf("after second delete = %+v", l)
	}
	if _, err := del("Two", false); !errors.Is(err, ErrConnectionNotFound) {
		t.Fatalf("delete again = %v", err)
	}
}

func TestConnections_InvalidInput(t *testing.T) {
	r := newConnRig(t)
	good := map[string]string{"password": testPassword}
	cases := map[string]struct {
		name, id string
		secrets  map[string]string
		extra    string
		cqlshrc  string
		want     error
	}{
		"blank name":          {name: "  ", id: "connection-a000000001", want: ErrConnectionInvalid},
		"markup in name":      {name: "a<b", id: "connection-a000000002", want: ErrConnectionInvalid},
		"quote in name":       {name: `a\"b`, id: "connection-a000000003", want: ErrConnectionInvalid},
		"name is the list":    {name: "connections.json", id: "connection-a000000004", want: ErrConnectionInvalid},
		"dots name":           {name: "..", id: "connection-a000000005", want: ErrConnectionInvalid},
		"bad id":              {name: "x1", id: "../evil", want: ErrConnectionInvalid},
		"quote in id":         {name: "x2", id: `a\"b`, want: ErrConnectionInvalid},
		"unknown secret":      {name: "x3", id: "connection-a000000006", secrets: map[string]string{"root": "x"}, want: ErrConnectionInvalid},
		"empty secret":        {name: "x4", id: "connection-a000000007", secrets: map[string]string{"password": ""}, want: ErrConnectionInvalid},
		"huge secret":         {name: "x5", id: "connection-a000000008", secrets: map[string]string{"password": strings.Repeat("p", 20<<10)}, want: ErrConnectionInvalid},
		"password in cqlshrc": {name: "x6", id: "connection-a000000009", cqlshrc: "[authentication]\\npassword = hunter\\n", want: ErrConnectionInvalid},
		"bad ssh port":        {name: "x7", id: "connection-a00000000a", secrets: good, extra: `,"ssh":{"host":"h","port":"99999","dstAddr":"d","dstPort":"1"}`, want: ErrConnectionInvalid},
		"bad ssh host":        {name: "x8", id: "connection-a00000000b", secrets: good, extra: `,"ssh":{"host":"","port":"22","dstAddr":"d","dstPort":"1"}`, want: ErrConnectionInvalid},
		"unknown field":       {name: "x9", id: "connection-a00000000c", extra: `,"info2":1`, want: ErrBadPayload},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			payload := connPayload(c.name, c.id, c.secrets, c.extra)
			if c.cqlshrc != "" {
				payload = strings.Replace(payload, `"cqlshrc":"[connection]\nhostname = 10.0.0.5\nport = 9042\n"`, `"cqlshrc":"`+c.cqlshrc+`"`, 1)
			}
			_, err := invoke(t, r.svc, ConnectionsSave, `{"workspaceId":"`+testWS+`","connection":`+payload+`}`)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if err != nil && (strings.Contains(err.Error(), testPassword) || strings.Contains(err.Error(), "hunter")) {
				t.Fatalf("the error repeats a secret: %v", err)
			}
		})
	}
	if l := r.list(t); len(l) != 0 {
		t.Fatalf("a refused save left %+v", l)
	}
	if es, _ := os.ReadDir(r.base()); len(es) != 1 || es[0].Name() != "connections.json" {
		t.Fatalf("a refused save left files: %v", es)
	}

	// The workspace: unknown, malformed, the sandbox.
	for _, ws := range []string{"workspace-nothere00", "../x", "workspace-sandbox", ""} {
		_, err := invoke(t, r.svc, ConnectionsSave, `{"workspaceId":"`+ws+`","connection":`+connPayload("w1", "connection-b000000001", nil, "")+`}`)
		if err == nil {
			t.Errorf("workspace %q accepted", ws)
		}
	}
	// A folder from the page that points elsewhere.
	for _, f := range []string{"..", "../Main", "a/b", "connections.json", ".tmp1", ""} {
		for _, ch := range []string{ConnectionsDelete, ConnectionsAccessible} {
			if _, err := invoke(t, r.svc, ch, `{"workspaceId":"`+testWS+`","folder":"`+f+`"}`); !errors.Is(err, ErrConnectionInvalid) {
				t.Errorf("%s with folder %q = %v", ch, f, err)
			}
		}
	}
	// Duplicates.
	if _, err := r.save(t, "Dup", "connection-c000000001", nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.save(t, " dup ", "connection-c000000002", nil, ""); !errors.Is(err, ErrConnectionDuplicate) {
		t.Fatalf("same name = %v", err)
	}
	if _, err := r.save(t, "Other", "connection-c000000001", nil, ""); !errors.Is(err, ErrConnectionDuplicate) {
		t.Fatalf("same id = %v", err)
	}
	// The intro window may not use the channels.
	intro := serviceOf(t, WindowIntro, connectionEntries(nil, nil, nil))
	if _, err := invoke(t, intro, ConnectionsList, `{"workspaceId":"`+testWS+`"}`); !errors.Is(err, ErrForbiddenWindow) {
		t.Fatalf("intro window = %v", err)
	}
}

func TestConnections_SecretsFailureLeavesNothingBehind(t *testing.T) {
	r := newConnRig(t)
	r.keys.FailWith(errors.New("keychain says /home/u/.secret"))
	_, err := r.save(t, "Broken", "connection-d000000001", allSecrets, "")
	if !errors.Is(err, ErrConnectionSecrets) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "/home") {
		t.Fatalf("the error carries the store's text: %v", err)
	}
	r.keys.FailWith(nil)
	if es, _ := os.ReadDir(r.base()); len(es) != 1 {
		t.Fatalf("files left: %v", es)
	}
	// The keychain for the secrets failing after the files were written.
	r.kc.FailWith(errors.New("locked"))
	if _, err := r.save(t, "Broken2", "connection-d000000002", allSecrets, ""); !errors.Is(err, ErrConnectionSecrets) {
		t.Fatalf("err = %v", err)
	}
	r.kc.FailWith(nil)
	if es, _ := os.ReadDir(r.base()); len(es) != 1 {
		t.Fatalf("files left: %v", es)
	}
	if l := r.list(t); len(l) != 0 {
		t.Fatalf("list = %+v", l)
	}
}

// Credentials in the places a file or the keychain may hold a value that is
// not a ciphertext: the list entry, info.json, the tunnel file.
func seedStored(t *testing.T, r *connRig) {
	t.Helper()
	write := func(rel, text string) {
		p := r.base(filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("connections.json", `[{"name":"Old","folder":"Old","password":"`+testPassword+`","username":"`+testUser+`"}]`)
	write("Old/info.json", `{"id":"connection-f000000001","datacenter":"dc9","secrets":{"sshPassword":"`+testSSHPass+`"},"keepMe":"yes"}`)
	write("Old/config/cqlsh.rc", "[connection]\nhostname = 10.1.1.1\nport = 9042\n")
	write("Old/config/ssh-tunnel.json", `{"host":"bastion","port":"22","dstAddr":"10.1.1.1","dstPort":"9042","passphrase":"`+testPassph+`","privatekey":"KEYDATA-123"}`)
}

func TestConnections_ValuesThatAreNotCiphertextsAreEncryptedWhenListed(t *testing.T) {
	r := newConnRig(t)
	seedStored(t, r)
	// A plaintext value in the keychain entry too.
	r.kc.Seed("AxonOpsWorkbenchClustersSecrets", "connection-f000000001", `{"sshUsername":"tunuser-plain"}`)

	l := r.list(t)
	if len(l) != 1 || l[0].Name != "Old" || l[0].Info.ID != "connection-f000000001" || l[0].Info.Datacenter != "dc9" {
		t.Fatalf("list = %+v", l)
	}
	want := map[string]string{
		"password": testPassword, "username": testUser, "sshPassword": testSSHPass,
		"sshPassphrase": testPassph, "sshPrivatekey": "KEYDATA-123", "sshUsername": "tunuser-plain",
	}
	if len(l[0].Info.Secrets) != len(want) {
		t.Fatalf("secrets = %v", l[0].Info.Secrets)
	}
	for k, v := range want {
		ct := l[0].Info.Secrets[k]
		if !crypto.LooksEncrypted(ct) || r.decrypt(t, ct) != v {
			t.Errorf("%s was not encrypted to its value", k)
		}
	}
	// Nothing in clear is left anywhere, and what is not a credential stays.
	r.noCleartext(t, "connection-f000000001", testPassword, testUser, testSSHPass, testPassph, "KEYDATA-123", "tunuser-plain")
	info, _ := os.ReadFile(r.base("Old", "info.json"))
	if !strings.Contains(string(info), `"keepMe"`) || strings.Contains(string(info), "secrets") {
		t.Fatalf("info.json = %s", info)
	}
	ssh, _ := os.ReadFile(r.base("Old", "config", "ssh-tunnel.json"))
	if !strings.Contains(string(ssh), `"bastion"`) || strings.Contains(string(ssh), "privatekey") {
		t.Fatalf("ssh-tunnel.json = %s", ssh)
	}
	if l[0].SSH == nil || l[0].SSH.Host != "bastion" {
		t.Fatalf("ssh = %+v", l[0].SSH)
	}
	entries, _ := os.ReadFile(r.base("connections.json"))
	if strings.Contains(string(entries), "password") || strings.Contains(string(entries), "username") || !strings.Contains(string(entries), `"Old"`) {
		t.Fatalf("connections.json = %s", entries)
	}

	// The second read changes nothing, and a restart under a new key pair
	// does not take the ciphertexts for plain values.
	snap := func() string {
		a, _ := os.ReadFile(r.base("connections.json"))
		b, _ := os.ReadFile(r.base("Old", "info.json"))
		c, _ := os.ReadFile(r.base("Old", "config", "ssh-tunnel.json"))
		blob, _ := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", "connection-f000000001")
		return string(a) + string(b) + string(c) + blob
	}
	first := snap()
	r.restart(t, keychaintest.New())
	again := r.list(t)
	if snap() != first || again[0].Info.Secrets["password"] != l[0].Info.Secrets["password"] {
		t.Fatal("a ciphertext was encrypted again")
	}
}

func TestConnections_ValuesThatCannotBeEncryptedAreNeitherReturnedNorLost(t *testing.T) {
	r := newConnRig(t)
	seedStored(t, r)
	r.keys.FailWith(errors.New("no keys"))
	l := r.list(t)
	if len(l) != 1 {
		t.Fatalf("list = %+v", l)
	}
	b, _ := json.Marshal(l)
	for _, v := range []string{testPassword, testUser, testSSHPass, testPassph, "KEYDATA-123"} {
		if strings.Contains(string(b), v) {
			t.Fatalf("the answer holds %q", v)
		}
	}
	if len(l[0].Info.Secrets) != 0 {
		t.Fatalf("secrets = %v", l[0].Info.Secrets)
	}
	// The files are as they were, so nothing is lost; they are migrated when
	// the keys are there.
	if info, _ := os.ReadFile(r.base("Old", "info.json")); !strings.Contains(string(info), testSSHPass) {
		t.Fatal("the file was rewritten without keeping the value")
	}
	r.keys.FailWith(nil)
	r.list(t)
	r.noCleartext(t, "connection-f000000001", testPassword, testUser, testSSHPass, testPassph, "KEYDATA-123")
}

func TestConnections_WorkspaceListHoldsNoCredentials(t *testing.T) {
	r := newConnRig(t)
	seedStored(t, r)
	l := listed(t, r.svc)
	b, _ := json.Marshal(l)
	if strings.Contains(string(b), testPassword) || strings.Contains(string(b), "password") {
		t.Fatalf("workspaces:list = %s", b)
	}
	if !strings.Contains(string(b), `"folder":"Old"`) {
		t.Fatalf("workspaces:list = %s", b)
	}
}

func TestConnections_Accessible(t *testing.T) {
	r := newConnRig(t)
	if _, err := r.save(t, "Here", "connection-g000000001", nil, ""); err != nil {
		t.Fatal(err)
	}
	ask := func(folder string) any {
		return mustInvoke(t, r.svc, ConnectionsAccessible, `{"workspaceId":"`+testWS+`","folder":"`+folder+`"}`)
	}
	if ask("Here") != true || ask("Gone") != false {
		t.Fatal("accessible answers are wrong")
	}
	if err := os.RemoveAll(r.base("Here")); err != nil {
		t.Fatal(err)
	}
	if ask("Here") != false {
		t.Fatal("a removed folder is accessible")
	}
}

func TestConnections_DamagedListIsNotReplaced(t *testing.T) {
	r := newConnRig(t)
	if err := os.WriteFile(r.base("connections.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l := r.list(t); len(l) != 0 {
		t.Fatalf("list = %+v", l)
	}
	if _, err := r.save(t, "New", "connection-h000000001", nil, ""); !errors.Is(err, ErrConnectionStore) {
		t.Fatalf("save = %v", err)
	}
	if b, _ := os.ReadFile(r.base("connections.json")); string(b) != "{broken" {
		t.Fatalf("the list was replaced: %s", b)
	}
}

func TestConnections_UpdateKeepsATunnelThePageCouldNotRead(t *testing.T) {
	r := newConnRig(t)
	secrets := map[string]string{"password": testPassword, "sshUsername": "tun", "sshPassword": testSSHPass}
	ssh := `,"ssh":{"host":"bastion.example","port":"22","dstAddr":"10.0.0.5","dstPort":"9042"}`
	if _, err := r.save(t, "Tunnelled", "connection-i000000001", secrets, ssh); err != nil {
		t.Fatal(err)
	}
	before := r.list(t)[0]
	payload := func(keep string) string {
		return `{"workspaceId":"` + testWS + `","folder":"Tunnelled",` + keep + `"connection":` + connPayload("Renamed", "connection-i000000001", nil, "") + `}`
	}
	// Without the flag a connection without a tunnel has none.
	if _, err := invoke(t, r.svc, ConnectionsUpdate, strings.Replace(payload(""), "Renamed", "Tunnelled", 1)); err != nil {
		t.Fatal(err)
	}
	if l := r.list(t)[0]; l.SSH != nil || l.Info.Secrets["sshPassword"] != "" || l.Info.Secrets["password"] == "" {
		t.Fatalf("without the flag = %+v", l)
	}
	// With it the tunnel and its credentials stay.
	if _, err := r.save(t, "Second", "connection-i000000002", secrets, ssh); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, r.svc, ConnectionsUpdate, `{"workspaceId":"`+testWS+`","folder":"Second","keepTunnel":true,"connection":`+connPayload("Second Renamed", "connection-i000000002", nil, "")+`}`); err != nil {
		t.Fatal(err)
	}
	var kept connectionView
	for _, c := range r.list(t) {
		if c.Name == "Second Renamed" {
			kept = c
		}
	}
	if kept.SSH == nil || kept.SSH.Host != "bastion.example" || r.decrypt(t, kept.Info.Secrets["sshPassword"]) != testSSHPass {
		t.Fatalf("with the flag = %+v", kept)
	}
	_ = before
	r.noCleartext(t, "connection-i000000002", testPassword, testSSHPass)
}

func TestConnections_UpdateDoesNotLoseValuesThatCouldNotBeEncrypted(t *testing.T) {
	r := newConnRig(t)
	seedStored(t, r)
	r.kc.Seed("AxonOpsWorkbenchClustersSecrets", "connection-f000000001", `{"sshUsername":"tunuser-plain"}`)
	r.keys.FailWith(errors.New("no keys"))
	upd := `{"workspaceId":"` + testWS + `","folder":"Old","connection":` + connPayload("Old Renamed", "connection-f000000001", nil, "") + `}`
	if _, err := invoke(t, r.svc, ConnectionsUpdate, upd); !errors.Is(err, ErrConnectionSecrets) {
		t.Fatalf("update = %v", err)
	}
	if blob, _ := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", "connection-f000000001"); !strings.Contains(blob, "tunuser-plain") {
		t.Fatal("the stored value was replaced")
	}
	if _, err := os.Stat(r.base("Old")); err != nil {
		t.Fatal("the folder was renamed")
	}
	r.keys.FailWith(nil)
	r.list(t)
	if _, err := invoke(t, r.svc, ConnectionsUpdate, upd); err != nil {
		t.Fatal(err)
	}
	l := r.list(t)
	if len(l) != 1 || r.decrypt(t, l[0].Info.Secrets["password"]) != testPassword || r.decrypt(t, l[0].Info.Secrets["username"]) != testUser {
		t.Fatalf("after update = %+v", l)
	}
}

func TestConnections_DatacenterMarkupIsRefused(t *testing.T) {
	r := newConnRig(t)
	p := strings.Replace(connPayload("Mark", "connection-j000000001", nil, ""), `"datacenter":"dc1"`, `"datacenter":"d<c"`, 1)
	if _, err := invoke(t, r.svc, ConnectionsSave, `{"workspaceId":"`+testWS+`","connection":`+p+`}`); !errors.Is(err, ErrConnectionInvalid) {
		t.Fatalf("err = %v", err)
	}
}
