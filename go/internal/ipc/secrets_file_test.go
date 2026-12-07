package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
)

func TestSave_FileSecretsAreKeptInTheFolderNotTheKeychain(t *testing.T) {
	r := newConnRig(t)
	ca, crt, key := r.stageFile(t, stageCA, pickedCA), r.stageFile(t, stageCert, pickedCert), r.stageFile(t, stageKey, pickedTLSK)
	extra := `,"files":{"tlsCA":"` + ca + `","tlsCert":"` + crt + `","tlsKey":"` + key + `"}`
	if _, err := r.save(t, "Prod", "conn-tls-0002", map[string]string{"username": "cassandra", "password": "pw-77ab"}, extra); err != nil {
		t.Fatal(err)
	}

	blob, err := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", "conn-tls-0002")
	if err != nil {
		t.Fatal(err)
	}
	var inKeychain map[string]string
	if err := json.Unmarshal([]byte(blob), &inKeychain); err != nil {
		t.Fatal(err)
	}
	for k := range inKeychain {
		if fileSecrets[k] {
			t.Errorf("%s is in the keychain", k)
		}
	}
	if inKeychain["username"] == "" || inKeychain["password"] == "" {
		t.Errorf("the credentials left the keychain: %v", inKeychain)
	}

	l := r.list(t)
	if len(l) != 1 {
		t.Fatalf("list: %d connections", len(l))
	}
	b, err := os.ReadFile(r.base(l[0].Folder, connSecretsFile))
	if err != nil {
		t.Fatal(err)
	}
	var inFile map[string]string
	if err := json.Unmarshal(b, &inFile); err != nil {
		t.Fatal(err)
	}
	if len(inFile) != 3 {
		t.Errorf("secrets file holds %d values, want 3", len(inFile))
	}
	for k, v := range inFile {
		if !fileSecrets[k] || !crypto.LooksEncrypted(v) {
			t.Errorf("secrets file: %s is not a ciphertext of a file kind", k)
		}
	}
	s := l[0].Info.Secrets
	if r.decrypt(t, s["tlsCA"]) != pickedCA || r.decrypt(t, s["tlsCert"]) != pickedCert || r.decrypt(t, s["tlsKey"]) != pickedTLSK {
		t.Fatal("the list does not answer the files")
	}
	r.noCleartext(t, "conn-tls-0002", "ca-body-3f9a", "cert-body-8b21", "tlskey-body-62e0", "pw-77ab")
}

func TestUpdate_ClearingTheFilesRemovesTheSecretsFile(t *testing.T) {
	r := newConnRig(t)
	ca := r.stageFile(t, stageCA, pickedCA)
	if _, err := r.save(t, "Prod", "conn-tls-0003", nil, `,"files":{"tlsCA":"`+ca+`"}`); err != nil {
		t.Fatal(err)
	}
	folder := r.list(t)[0].Folder
	if _, err := os.Stat(r.base(folder, connSecretsFile)); err != nil {
		t.Fatalf("no secrets file after save: %v", err)
	}
	body := `{"workspaceId":"` + testWS + `","folder":"` + folder + `","connection":` +
		connPayload("Prod", "conn-tls-0003", nil, `,"clearFiles":["tlsCA"]`) + `}`
	if _, err := invoke(t, r.svc, ConnectionsUpdate, body); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.base(folder, connSecretsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("secrets file still there: %v", err)
	}
	if _, has := r.list(t)[0].Info.Secrets["tlsCA"]; has {
		t.Error("the cleared file is still answered")
	}
}

func TestList_FileSecretsStillInTheKeychainAreRead(t *testing.T) {
	r := newConnRig(t)
	if _, err := r.save(t, "Prod", "conn-tls-0004", map[string]string{"username": "cassandra", "password": "pw-1"}, ""); err != nil {
		t.Fatal(err)
	}
	ct, err := r.mgr.Encrypt(context.Background(), pickedCA)
	if err != nil {
		t.Fatal(err)
	}
	blob, _ := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", "conn-tls-0004")
	var m map[string]string
	if err := json.Unmarshal([]byte(blob), &m); err != nil {
		t.Fatal(err)
	}
	m["tlsCA"] = ct
	b, _ := json.Marshal(m)
	if err := r.kc.Set(context.Background(), "AxonOpsWorkbenchClustersSecrets", "conn-tls-0004", string(b)); err != nil {
		t.Fatal(err)
	}
	if r.decrypt(t, r.list(t)[0].Info.Secrets["tlsCA"]) != pickedCA {
		t.Fatal("a file kept in the keychain before the move is not read")
	}
}

func TestPutSecrets_RemovesTheKeychainEntryEvenWhenTheFolderIsGone(t *testing.T) {
	r := newConnRig(t)
	ca := r.stageFile(t, stageCA, pickedCA)
	if _, err := r.save(t, "Prod", "conn-tls-0005", map[string]string{"username": "u", "password": "p"}, `,"files":{"tlsCA":"`+ca+`"}`); err != nil {
		t.Fatal(err)
	}
	folder := r.list(t)[0].Folder
	if _, err := invoke(t, r.svc, ConnectionsDelete, `{"workspaceId":"`+testWS+`","folder":"`+folder+`"}`); err != nil {
		t.Fatal(err)
	}
	if blob, err := r.kc.Get(context.Background(), "AxonOpsWorkbenchClustersSecrets", "conn-tls-0005"); err == nil {
		t.Errorf("keychain entry left after delete: %d bytes", len(blob))
	}
}

func TestSave_VaultSettingsTokenAndCAAreKeptAndReadBack(t *testing.T) {
	r := newConnRig(t)
	ca := r.stageFile(t, stageVaultCA, pickedCA)
	body := strings.Replace(connPayload("Prod", "conn-vlt-0001", map[string]string{"vaultToken": "s.tok-7731"}, `,"files":{"vaultCA":"`+ca+`"}`),
		`"datacenter":"dc1"`, `"datacenter":"dc1","vault":{"path":"database/creds/app","addr":"https://vault.example.com:8200","namespace":"team","caCert":"ca.pem"}`, 1)
	if _, err := invoke(t, r.svc, ConnectionsSave, `{"workspaceId":"`+testWS+`","connection":`+body+`}`); err != nil {
		t.Fatal(err)
	}
	l := r.list(t)
	if len(l) != 1 || l[0].Info.Vault == nil || l[0].Info.Vault.Path != "database/creds/app" || l[0].Info.Vault.Addr != "https://vault.example.com:8200" {
		t.Fatalf("list: %+v", l)
	}
	s := l[0].Info.Secrets
	if r.decrypt(t, s["vaultCACert"]) != pickedCA || r.decrypt(t, s["vaultToken"]) != "s.tok-7731" {
		t.Fatalf("secrets: %v", s)
	}
	if _, has := s["username"]; has {
		t.Error("a username is kept next to Vault")
	}
	b, err := os.ReadFile(r.base(l[0].Folder, connSecretsFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "vaultCACert") || strings.Contains(string(b), "vaultToken") {
		t.Errorf("the CA belongs in the folder and the token in the keychain: %s", b)
	}
	r.noCleartext(t, "conn-vlt-0001", "ca-body-3f9a", "s.tok-7731")

	if v := l[0].Info.vaultSource(); v == nil || v.Namespace != "team" {
		t.Fatalf("vaultSource: %+v", v)
	}
	if (infoView{Vault: &vaultInfo{Path: "  "}}).vaultSource() != nil || (infoView{}).vaultSource() != nil {
		t.Error("a connection without a secret path reads from Vault")
	}
}

func TestUpdate_VaultTokenAndCAAreKeptUntilTheSourceChanges(t *testing.T) {
	r := newConnRig(t)
	ca := r.stageFile(t, stageVaultCA, pickedCA)
	vaultInfoJSON := `"datacenter":"dc1","vault":{"path":"database/creds/app","addr":"https://vault.example.com:8200","namespace":"","caCert":"ca.pem"}`
	body := strings.Replace(connPayload("Prod", "conn-vlt-0002", map[string]string{"vaultToken": "s.tok-9902"}, `,"files":{"vaultCA":"`+ca+`"}`), `"datacenter":"dc1"`, vaultInfoJSON, 1)
	if _, err := invoke(t, r.svc, ConnectionsSave, `{"workspaceId":"`+testWS+`","connection":`+body+`}`); err != nil {
		t.Fatal(err)
	}
	folder := r.list(t)[0].Folder
	update := func(conn string) {
		t.Helper()
		if _, err := invoke(t, r.svc, ConnectionsUpdate, `{"workspaceId":"`+testWS+`","folder":"`+folder+`","connection":`+conn+`}`); err != nil {
			t.Fatal(err)
		}
	}

	// Edited without retyping the token or picking the CA again.
	update(strings.Replace(connPayload("Prod", "conn-vlt-0002", nil, ""), `"datacenter":"dc1"`, vaultInfoJSON, 1))
	s := r.list(t)[0].Info.Secrets
	if r.decrypt(t, s["vaultToken"]) != "s.tok-9902" || r.decrypt(t, s["vaultCACert"]) != pickedCA {
		t.Fatalf("an edit dropped the token or the CA: %v", s)
	}

	// Switched to a username and password.
	update(connPayload("Prod", "conn-vlt-0002", map[string]string{"username": "u", "password": "p"}, ""))
	l := r.list(t)[0]
	if l.Info.Vault != nil {
		t.Errorf("the Vault settings stayed: %+v", l.Info.Vault)
	}
	for _, k := range []string{"vaultToken", "vaultCACert"} {
		if _, has := l.Info.Secrets[k]; has {
			t.Errorf("%s stayed after the switch to a password", k)
		}
	}
	if r.decrypt(t, l.Info.Secrets["username"]) != "u" {
		t.Error("the username was lost")
	}
}
