package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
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
