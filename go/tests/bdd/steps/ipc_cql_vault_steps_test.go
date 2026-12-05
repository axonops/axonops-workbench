//go:build bdd

package bdd_test

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/cucumber/godog"
)

// vaultState is the Vault or OpenBao stand-in of a scenario. A request counts
// as seen once the server has read its token header, whatever it answers.
type vaultState struct {
	srv     *httptest.Server
	handler http.Handler

	mu       sync.Mutex
	user     string
	pass     string
	path     string
	token    string
	redirect bool
	huge     bool
	tokens   []string // token of each request, in order
	revoked  []string
}

func (w *world) vaultServer(user, pass, path, token string) error {
	v := &w.vt
	v.user, v.pass, v.path, v.token = user, pass, path, token
	v.handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		v.mu.Lock()
		v.tokens = append(v.tokens, r.Header.Get("X-Vault-Token"))
		redirect, huge := v.redirect, v.huge
		v.mu.Unlock()
		switch {
		case redirect:
			http.Redirect(rw, r, "http://127.0.0.1:1/v1/"+v.path, http.StatusTemporaryRedirect)
		case r.Header.Get("X-Vault-Token") != v.token:
			rw.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodPut && r.URL.Path == "/v1/sys/leases/revoke":
			var b struct {
				LeaseID string `json:"lease_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			v.mu.Lock()
			v.revoked = append(v.revoked, b.LeaseID)
			v.mu.Unlock()
			rw.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/"+v.path && huge:
			_, _ = io.WriteString(rw, `{"data":{"username":"`+v.user+`","password":"`+v.pass+`","pad":"`+strings.Repeat("x", 1<<20)+`"}}`)
		case r.URL.Path == "/v1/"+v.path:
			_, _ = io.WriteString(rw, `{"lease_id":"`+v.path+`/lease-1","data":{"username":"`+v.user+`","password":"`+v.pass+`"}}`)
		default:
			rw.WriteHeader(http.StatusNotFound)
		}
	})
	v.srv = httptest.NewServer(v.handler)
	w.onCleanup(func() { v.srv.Close() })
	return nil
}

// vaultPrivateCertificate serves the same secrets over TLS with a certificate
// no root vouches for. The server is made apart from the cql layer, so the
// address a payload names is all that changes.
func (w *world) vaultPrivateCertificate() error {
	v := &w.vt
	if v.srv == nil {
		return errors.New("no Vault server in this scenario")
	}
	v.srv.Close()
	v.srv = httptest.NewTLSServer(v.handler)
	return nil
}

func (w *world) vaultRedirects() error {
	w.vt.mu.Lock()
	defer w.vt.mu.Unlock()
	w.vt.redirect = true
	return nil
}

func (w *world) vaultAnswersTooMuch() error {
	w.vt.mu.Lock()
	defer w.vt.mu.Unlock()
	w.vt.huge = true
	return nil
}

func (w *world) vaultCAFile(path string) error {
	if w.vt.srv == nil || w.vt.srv.Certificate() == nil {
		return errors.New("no Vault server with a certificate")
	}
	text := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: w.vt.srv.Certificate().Raw})
	return w.writeAt(path, text)
}

func (w *world) vaultSawToken(token string) error {
	w.vt.mu.Lock()
	defer w.vt.mu.Unlock()
	for _, t := range w.vt.tokens {
		if t == token {
			return nil
		}
	}
	return fmt.Errorf("the Vault server did not see the token; it saw %d requests", len(w.vt.tokens))
}

func (w *world) vaultSawNoRequest() error {
	w.vt.mu.Lock()
	defer w.vt.mu.Unlock()
	if len(w.vt.tokens) != 0 {
		return fmt.Errorf("the Vault server saw %d requests", len(w.vt.tokens))
	}
	return nil
}

func (w *world) vaultRevoked(n int) error {
	w.vt.mu.Lock()
	defer w.vt.mu.Unlock()
	if len(w.vt.revoked) != n {
		return fmt.Errorf("the Vault server revoked %d leases, want %d", len(w.vt.revoked), n)
	}
	return nil
}

func registerVault(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a Vault server that gives the username "([^"]*)" and the password "([^"]*)" at the path "([^"]*)" to the token "([^"]*)"$`, w.vaultServer)
	sc.Step(`^the Vault server uses a private certificate$`, w.vaultPrivateCertificate)
	sc.Step(`^the Vault server redirects every request$`, w.vaultRedirects)
	sc.Step(`^the Vault server answers with more than 1 MiB$`, w.vaultAnswersTooMuch)
	sc.Step(`^a file "([^"]*)" holds the certificate of the Vault server$`, func(p string) error { return w.vaultCAFile(w.expandTokens(p, false)) })
	sc.Step(`^the Vault server saw the token "([^"]*)"$`, w.vaultSawToken)
	sc.Step(`^the Vault server saw no request$`, w.vaultSawNoRequest)
	sc.Step(`^the Vault server revoked (\d+) leases?$`, w.vaultRevoked)
}
