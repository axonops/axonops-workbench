package ipc

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/go/internal/services/vault"
)

const (
	vaultTok    = "s.Tk-secret-4821"
	vaultUser   = "v-token-app-17"
	vaultPass   = "Vp-never-echo-9"
	vaultLease  = "database/creds/app/lease77"
	vaultStored = "s.Stored-tok-1"
)

// vaultStandIn is a Vault server: a token it knows gets database credentials.
type vaultStandIn struct {
	*httptest.Server
	mu      sync.Mutex
	tokens  []string
	revoked []string
}

func newVaultStandIn(t *testing.T, tls bool, accept ...string) *vaultStandIn {
	t.Helper()
	s := &vaultStandIn{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("X-Vault-Token")
		s.mu.Lock()
		s.tokens = append(s.tokens, tok)
		s.mu.Unlock()
		ok := false
		for _, a := range accept {
			ok = ok || a == tok
		}
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/sys/leases/revoke":
			var b struct {
				LeaseID string `json:"lease_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			s.mu.Lock()
			s.revoked = append(s.revoked, b.LeaseID)
			s.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/database/creds/app":
			_, _ = io.WriteString(w, `{"lease_id":"`+vaultLease+`","data":{"username":"`+vaultUser+`","password":"`+vaultPass+`"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	if tls {
		s.Server = httptest.NewTLSServer(h)
	} else {
		s.Server = httptest.NewServer(h)
	}
	t.Cleanup(s.Close)
	return s
}

func (s *vaultStandIn) revokedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.revoked...)
}

func (s *vaultStandIn) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.tokens...)
}

func vaultRig(t *testing.T, src connectionSource) *cqlRig {
	t.Helper()
	r := newCQLRig(t, src)
	m := vault.NewManager(vault.WithEnv(func(string) string { return "" }))
	t.Cleanup(m.Shutdown)
	r.h.vault = m
	return r
}

func vaultSource(addr string, secrets map[string]string) fakeSource {
	return fakeSource{conn: storedConnection{
		CQLSHRC: storedRC,
		Secrets: secrets,
		Vault:   &vaultInfo{Path: "database/creds/app", Addr: addr},
	}}
}

func noLeak(t *testing.T, what string, replies []Reply, extra ...string) {
	t.Helper()
	got := asJSON(t, replies)
	for _, leak := range append([]string{vaultTok, vaultStored, vaultPass, vaultUser, vaultLease}, extra...) {
		if strings.Contains(got, leak) {
			t.Fatalf("%s carries %q: %s", what, leak, got)
		}
	}
}

func TestPtyTest_SavedConnectionReadsItsCredentialsFromVault(t *testing.T) {
	s := newVaultStandIn(t, false, vaultStored)
	r := vaultRig(t, vaultSource(s.URL, map[string]string{"vaultToken": "enc:" + vaultStored}))
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3", Datacenters: []string{"dc1"}}
	replies := r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"","port":0,"workspaceID":"ws1","connectionID":"conn1"}`)
	if got := r.cql.tests[0]; got.Username != vaultUser || got.Password != vaultPass {
		t.Fatalf("credentials %+v", got)
	}
	noLeak(t, "the answer", replies, s.URL)
	if got := s.revokedIDs(); len(got) != 1 || got[0] != vaultLease {
		t.Fatalf("revoked %v", got)
	}
}

func TestPtyTest_TypedTokenStandsInForTheStoredOne(t *testing.T) {
	s := newVaultStandIn(t, false, vaultTok)
	r := vaultRig(t, vaultSource(s.URL, map[string]string{"vaultToken": "enc:" + vaultStored}))
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	body := `{"requestID":"req1","processID":"proc1","host":"","port":0,"workspaceID":"ws1","connectionID":"conn1","credentials":{"vaultToken":"` + vaultTok + `"}}`
	replies := r.send(t, PtyTestConnection, body)
	if len(r.cql.tests) != 1 || r.cql.tests[0].Username != vaultUser {
		t.Fatalf("tests %+v: %s", r.cql.tests, asJSON(t, replies))
	}
	if seen := s.seen(); seen[0] != vaultTok {
		t.Fatalf("the server saw %v", seen)
	}
	noLeak(t, "the answer", replies)
}

func TestPtyTest_DialogSettingsAndTypedToken(t *testing.T) {
	s := newVaultStandIn(t, false, vaultTok)
	r := vaultRig(t, nil)
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	body := `{"requestID":"req1","processID":"proc1","host":"` + cqlHost + `","port":9042,"username":"","password":"",` +
		`"vault":{"path":"database/creds/app","addr":"` + s.URL + `","namespace":"","caCert":""},"credentials":{"vaultToken":"` + vaultTok + `"}}`
	replies := r.send(t, PtyTestConnection, body)
	if len(r.cql.tests) != 1 || r.cql.tests[0].Username != vaultUser || r.cql.tests[0].Password != vaultPass || r.cql.tests[0].Host != cqlHost {
		t.Fatalf("tests %+v: %s", r.cql.tests, asJSON(t, replies))
	}
	noLeak(t, "the answer", replies)
	if len(s.revokedIDs()) != 1 {
		t.Fatalf("the lease of a test was not revoked: %v", s.revokedIDs())
	}
}

func TestPtyTest_VaultFailuresAreAnsweredWithoutDetail(t *testing.T) {
	s := newVaultStandIn(t, false, vaultTok)
	for _, c := range []struct {
		name, vault, token, want string
	}{
		{"bad token", `{"path":"database/creds/app","addr":"` + s.URL + `"}`, "s.wrong-token", "[vault-denied]"},
		{"no token", `{"path":"database/creds/app","addr":"` + s.URL + `"}`, "", "[vault-token]"},
		{"missing path", `{"path":"database/creds/none","addr":"` + s.URL + `"}`, vaultTok, "[vault-not-found]"},
		{"plain http off the machine", `{"path":"database/creds/app","addr":"http://vault.example.com:8200"}`, vaultTok, "[vault-invalid]"},
		{"no path", `{"path":" ","addr":"` + s.URL + `"}`, vaultTok, "[invalid]"},
		{"unreachable", `{"path":"database/creds/app","addr":"http://127.0.0.1:1"}`, vaultTok, "[vault-connect]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := vaultRig(t, nil)
			cred := ""
			if c.token != "" {
				cred = `,"credentials":{"vaultToken":"` + c.token + `"}`
			}
			replies := r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"h","port":9042,"vault":`+c.vault+cred+`}`)
			got := asJSON(t, replies)
			if c.want != "" && !strings.Contains(got, c.want) {
				t.Fatalf("%s", got)
			}
			noLeak(t, "the answer", replies, s.URL, "s.wrong-token", "127.0.0.1")
			if len(r.cql.tests) != 0 {
				t.Fatal("the node was tried without credentials")
			}
		})
	}
}

func TestPtyTest_VaultNeedsTheManager(t *testing.T) {
	r := newCQLRig(t, nil)
	replies := r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"h","port":9042,"vault":{"path":"a/b","addr":"https://v.example.com"},"credentials":{"vaultToken":"t"}}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "not supported [unsupported]") || len(r.cql.tests) != 0 {
		t.Fatalf("%s", got)
	}
}

func TestPtyTest_RejectsAVaultBooleanAndOversizedSettings(t *testing.T) {
	r := vaultRig(t, nil)
	for _, v := range []string{`true`, `{"path":"` + strings.Repeat("a", 2000) + `","addr":"https://v.example.com"}`, `{"path":"a\u0000b","addr":"https://v.example.com"}`} {
		replies := r.send(t, PtyTestConnection, `{"requestID":"req1","processID":"proc1","host":"h","port":9042,"vault":`+v+`}`)
		if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "[invalid]") {
			t.Errorf("%s: %s", v, got)
		}
	}
}

func TestPtyCreate_VaultCredentialsAreUsedAndTheLeaseEndsWithTheSession(t *testing.T) {
	s := newVaultStandIn(t, false, vaultStored)
	r := vaultRig(t, vaultSource(s.URL, map[string]string{"vaultToken": "enc:" + vaultStored}))
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatalf("%s", got)
	}
	noLeak(t, "the answer", replies, s.URL)
	if got := r.cql.connects[0]; got.Username != vaultUser || got.Password != vaultPass {
		t.Fatalf("credentials %+v", got)
	}
	if len(s.revokedIDs()) != 0 {
		t.Fatal("the lease ended while the session was open")
	}
	r.send(t, PtyClose, `"conn1"`)
	if got := s.revokedIDs(); len(got) != 1 || got[0] != vaultLease {
		t.Fatalf("revoked %v", got)
	}
}

func TestPtyCreate_VaultLeaseEndsWhenTheConnectFails(t *testing.T) {
	s := newVaultStandIn(t, false, vaultStored)
	r := vaultRig(t, vaultSource(s.URL, map[string]string{"vaultToken": "enc:" + vaultStored}))
	r.cql.connectErr = cqlai.ErrAuth
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "authentication failed") {
		t.Fatalf("%s", got)
	}
	if got := s.revokedIDs(); len(got) != 1 {
		t.Fatalf("revoked %v", got)
	}
}

func TestPtyCreate_VaultDeniedOpensNothing(t *testing.T) {
	s := newVaultStandIn(t, false, vaultTok)
	r := vaultRig(t, vaultSource(s.URL, map[string]string{"vaultToken": "enc:" + vaultStored}))
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "[vault-denied]") || len(r.cql.connects) != 0 {
		t.Fatalf("%s", got)
	}
	noLeak(t, "the answer", replies, s.URL, vaultStored)
}

func TestPtyCreate_VaultServerCertificateIsCheckedAgainstTheSavedCA(t *testing.T) {
	s := newVaultStandIn(t, true, vaultStored)
	src := vaultSource(s.URL, map[string]string{"vaultToken": "enc:" + vaultStored})
	r := vaultRig(t, src)
	replies := r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "[vault-tls]") {
		t.Fatalf("without the CA: %s", got)
	}
	if len(s.seen()) != 0 {
		t.Fatal("the token went to a server whose certificate was not accepted")
	}
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
	src.conn.Secrets["vaultCACert"] = "enc:" + ca
	r = vaultRig(t, src)
	replies = r.send(t, PtyCreate, `{"id":"conn1","workspaceID":"ws1"}`)
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"connected":true`) {
		t.Fatalf("with the CA: %s", got)
	}
}

func TestVaultPayloadTypesNeverPrintTheToken(t *testing.T) {
	c := &typedCredentials{VaultToken: vaultTok}
	for _, got := range []string{asJSON(t, c), c.String()} {
		if strings.Contains(got, vaultTok) {
			t.Fatalf("typedCredentials prints the token: %s", got)
		}
	}
	if c.check() != nil {
		t.Fatal("a plain token was refused")
	}
	bad := &typedCredentials{VaultToken: strings.Repeat("a", maxTypedSecret+1)}
	if bad.check() == nil {
		t.Fatal("an oversized token was accepted")
	}
	_ = context.Background
}

func TestPtyTest_StoredTokenGoesOnlyToTheAddressItWasSavedWith(t *testing.T) {
	saved := newVaultStandIn(t, false, vaultStored)
	other := newVaultStandIn(t, false, vaultStored)
	r := vaultRig(t, vaultSource(saved.URL, map[string]string{"vaultToken": "enc:" + vaultStored}))
	r.cql.testRes = cqlai.TestResult{Version: "4.1.3"}
	body := func(addr string) string {
		return `{"requestID":"req1","processID":"proc1","host":"h","port":9042,"workspaceID":"ws1","connectionID":"conn1",` +
			`"vault":{"path":"database/creds/app","addr":"` + addr + `"}}`
	}
	r.send(t, PtyTestConnection, body(saved.URL+" "))
	if len(r.cql.tests) != 1 || r.cql.tests[0].Username != vaultUser {
		t.Fatalf("the saved address did not get the saved token: %+v", r.cql.tests)
	}
	replies := r.send(t, PtyTestConnection, body(other.URL))
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, "[vault-token]") {
		t.Fatalf("%s", got)
	}
	if len(other.seen()) != 0 || len(r.cql.tests) != 1 {
		t.Fatal("the stored token was sent to an address the page named")
	}
	// A token typed for this call may go anywhere the page names.
	replies = r.send(t, PtyTestConnection, strings.Replace(body(other.URL), `"vault":`, `"credentials":{"vaultToken":"`+vaultStored+`"},"vault":`, 1))
	if got := asJSON(t, replies[0].Payload); !strings.Contains(got, `"connected":true`) || len(other.seen()) == 0 {
		t.Fatalf("%s", got)
	}
}
