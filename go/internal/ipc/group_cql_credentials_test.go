package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
)

const (
	typedUser = "typed-user-41"
	typedPass = "Typed-Pw-90210!"
	typedSSHU = "typed-tunnel-user"
	typedSSHP = "Typed-Tunnel-Pw-5528!"
	typedPhr  = "Typed-Passphrase-77"
)

func typedBody(user, pass string) string {
	return `"credentials":{"username":"` + user + `","password":"` + pass + `"}`
}

// A connection saved without credentials: its card asks for them.
func unsavedSource() fakeSource {
	return fakeSource{conn: storedConnection{CQLSHRC: storedRC, SSH: &sshFile{Host: "bastion.example", Port: "22"}, Secrets: map[string]string{}}}
}

func TestTypedCredentials_CreateUsesThemForTheSessionAndTheTunnel(t *testing.T) {
	r := newCQLRig(t, unsavedSource())
	body := `{"id":"conn1","workspaceID":"ws1","credentials":{"username":"` + typedUser + `","password":"` + typedPass +
		`","sshUsername":"` + typedSSHU + `","sshPassword":"` + typedSSHP + `","sshPassphrase":"` + typedPhr + `"}}`
	replies := r.send(t, PtyCreate, body)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatalf("%s", got)
	}
	if c := r.cql.connects[0]; c.Username != typedUser || c.Password != typedPass {
		t.Fatalf("connect request %+v", c)
	}
	if o := r.tun.reqs[0]; o.Username != typedSSHU || o.Password != typedSSHP || o.Passphrase != typedPhr {
		t.Fatalf("tunnel request %+v", o)
	}
	for _, rp := range replies {
		if s := asJSON(t, rp.Payload); strings.Contains(s, typedPass) || strings.Contains(s, typedUser) || strings.Contains(s, typedSSHP) {
			t.Fatalf("the answer echoes a typed secret: %s", s)
		}
	}
}

func TestTypedCredentials_TestUsesThemForASavedConnection(t *testing.T) {
	r := newCQLRig(t, unsavedSource())
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1",`+typedBody(typedUser, typedPass)+`}`)
	if c := r.cql.tests[0]; c.Host != cqlHost || c.Username != typedUser || c.Password != typedPass {
		t.Fatalf("test request %+v", c)
	}
	// The same through the explicit-host form with the saved ID beside it.
	r = newCQLRig(t, unsavedSource())
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"h","port":9042,"workspaceID":"ws1","connectionID":"conn1",`+typedBody(typedUser, typedPass)+`}`)
	if c := r.cql.tests[0]; c.Username != typedUser || c.Password != typedPass {
		t.Fatalf("test request %+v", c)
	}
}

func TestTypedCredentials_AValueLeftEmptyFallsBackToTheStoredSecret(t *testing.T) {
	src := fakeSource{conn: storedConnection{
		CQLSHRC: storedRC, SSH: &sshFile{Host: "bastion.example", Port: "22"},
		Secrets: map[string]string{"username": "enc:saved-user", "password": "enc:saved-pass", "sshUsername": "enc:saved-tun"},
	}}
	r := newCQLRig(t, src)
	// Only the tunnel's password was asked for and typed.
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","credentials":{"sshPassword":"`+typedSSHP+`"}}`)
	if c := r.cql.connects[0]; c.Username != "saved-user" || c.Password != "saved-pass" {
		t.Fatalf("database secrets %+v", c)
	}
	if o := r.tun.reqs[0]; o.Username != "saved-tun" || o.Password != typedSSHP {
		t.Fatalf("tunnel %+v", o)
	}
}

func TestTypedCredentials_AreNeverStored(t *testing.T) {
	src := unsavedSource()
	r := newCQLRig(t, src)
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1",`+typedBody(typedUser, typedPass)+`}`)
	if len(src.conn.Secrets) != 0 {
		t.Fatalf("the stored connection gained secrets: %v", src.conn.Secrets)
	}
	// A second session of the same connection, without typing again, has none.
	r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if c := r.cql.connects[1]; c.Username != "" || c.Password != "" {
		t.Fatalf("the typed secrets outlived their call: %+v", c)
	}
}

func TestTypedCredentials_RefusedValues(t *testing.T) {
	tests := map[string]string{
		"unknown field": `{"username":"u","token":"t"}`,
		"not text":      `{"username":5}`,
		"too long":      `{"password":"` + strings.Repeat("a", maxTypedSecret+1) + `"}`,
		"NUL character": `{"password":"a\u0000b"}`,
		"not an object": `"secret"`,
	}
	for name, creds := range tests {
		t.Run(name, func(t *testing.T) {
			r := newCQLRig(t, unsavedSource())
			create := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","credentials":`+creds+`}`)
			if got := asJSON(t, create[0].Payload); !strings.Contains(got, "[invalid]") || len(r.cql.connects) != 0 {
				t.Fatalf("create: %s, %d connects", got, len(r.cql.connects))
			}
			test := r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","workspaceID":"ws1","connectionID":"conn1","credentials":`+creds+`}`)
			if got := asJSON(t, test[0].Payload); !strings.Contains(got, "[invalid]") || len(r.cql.tests) != 0 {
				t.Fatalf("test: %s, %d tests", got, len(r.cql.tests))
			}
			for _, rp := range append(create, test...) {
				if s := asJSON(t, rp.Payload); strings.Contains(s, "secret") || strings.Contains(s, strings.Repeat("a", 64)) {
					t.Fatalf("the answer repeats the payload: %s", s)
				}
			}
		})
	}
}

func TestTypedCredentials_NeverPrintOrEncodeTheirValues(t *testing.T) {
	c := &typedCredentials{Username: typedUser, Password: typedPass, SSHUsername: typedSSHU, SSHPassword: typedSSHP, SSHPassphrase: typedPhr}
	out := []string{
		fmt.Sprint(c), fmt.Sprintf("%v %+v %#v %s %q", c, *c, *c, c, c),
	}
	b, err := json.Marshal(struct{ C *typedCredentials }{c})
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, string(b))
	p := testPayload{Host: "h", Credentials: c}
	out = append(out, fmt.Sprintf("%v %+v %#v", p, p, p))
	pb, _ := json.Marshal(p)
	out = append(out, string(pb))
	for _, s := range out {
		for _, secret := range []string{typedUser, typedPass, typedSSHU, typedSSHP, typedPhr} {
			if strings.Contains(s, secret) {
				t.Errorf("%q appears in %q", secret, s)
			}
		}
	}
	// Decoding still reads the real values.
	var back typedCredentials
	if err := decodeStrict(json.RawMessage(`{"username":"`+typedUser+`"}`), &back); err != nil || back.Username != typedUser {
		t.Fatalf("decode: %v %+v", back, err)
	}
}

func TestTypedCredentials_AFailedConnectIsAFixedTextAndClosesTheTunnel(t *testing.T) {
	r := newCQLRig(t, unsavedSource())
	r.cql.connectErr = errors.New("auth failed for " + typedUser + " with " + typedPass)
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1","credentials":{"username":"`+typedUser+`","password":"`+typedPass+`","sshPassword":"`+typedSSHP+`"}}`)
	got := asJSON(t, replies[0].Payload)
	for _, s := range []string{typedUser, typedPass, typedSSHP} {
		if strings.Contains(got, s) {
			t.Fatalf("the failure carries %q: %s", s, got)
		}
	}
	if len(r.tun.closed) != 1 {
		t.Fatalf("tunnel left open: %v", r.tun.closed)
	}
}
