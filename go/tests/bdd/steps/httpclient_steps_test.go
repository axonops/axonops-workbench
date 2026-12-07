//go:build bdd

package bdd_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/httpclient"
	"github.com/axonops/axonops-workbench/go/internal/httpclient/httpclienttest"
)

type httpclientState struct {
	ca, other httpclienttest.CA
	server    *httptest.Server
	dir       string

	bundle, bundleDir string
	settingName       string
	settingValue      string

	proxy *httptest.Server
	mu    sync.Mutex
	seen  []string // "METHOD host-or-url" per request the proxy got

	client *http.Client
	mkErr  error
	callOK bool
}

func (w *world) hcDir() (string, error) {
	if w.hc.dir == "" {
		d, err := os.MkdirTemp("", "workbench-httpclient-*")
		if err != nil {
			return "", err
		}
		w.onCleanup(func() { _ = os.RemoveAll(d) })
		w.hc.dir = d
	}
	return w.hc.dir, nil
}

func (w *world) aPrivateAuthorityAndServer() error {
	ca, err := httpclienttest.NewCA()
	if err != nil {
		return err
	}
	w.hc.ca = ca
	w.hc.server = ca.Server()
	w.onCleanup(w.hc.server.Close)
	return nil
}

func (w *world) theAuthorityIsWrittenToABundleFile() error {
	d, err := w.hcDir()
	if err != nil {
		return err
	}
	w.hc.bundle = filepath.Join(d, "bundle.pem")
	return os.WriteFile(w.hc.bundle, w.hc.ca.PEM, 0o600)
}

func (w *world) aSecondAuthorityIsWrittenToABundleFile() error {
	other, err := httpclienttest.NewCA()
	if err != nil {
		return err
	}
	w.hc.other = other
	d, err := w.hcDir()
	if err != nil {
		return err
	}
	w.hc.bundle = filepath.Join(d, "other.pem")
	return os.WriteFile(w.hc.bundle, other.PEM, 0o600)
}

func (w *world) theAuthorityIsWrittenToABundleFolder() error {
	d, err := w.hcDir()
	if err != nil {
		return err
	}
	w.hc.bundleDir = filepath.Join(d, "certs")
	if err := os.MkdirAll(w.hc.bundleDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.hc.bundleDir, "notes.txt"), []byte("not a certificate"), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(w.hc.bundleDir, "ca.pem"), w.hc.ca.PEM, 0o600)
}

func (w *world) theBundleSettingPointsAt(setting, what string) error {
	d, err := w.hcDir()
	if err != nil {
		return err
	}
	var path string
	switch what {
	case "a file that does not exist":
		path = filepath.Join(d, "gone", "missing-bundle.pem")
	case "a file with no certificate":
		path = filepath.Join(d, "empty-bundle.pem")
		err = os.WriteFile(path, []byte("nothing to see"), 0o600)
	case "a folder with no certificate":
		path = filepath.Join(d, "emptydir")
		err = os.MkdirAll(path, 0o700)
	case "a folder that does not exist":
		path = filepath.Join(d, "gone", "missing-dir")
	default:
		return fmt.Errorf("unknown bundle case %q", what)
	}
	if err != nil {
		return err
	}
	w.hc.settingName, w.hc.settingValue = setting, path
	return nil
}

func (w *world) aLocalProxy() error {
	w.hc.proxy = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.hc.mu.Lock()
		target := r.Host
		if r.Method != http.MethodConnect {
			target = r.URL.String()
		}
		w.hc.seen = append(w.hc.seen, r.Method+" "+target)
		w.hc.mu.Unlock()
		http.Error(rw, "refused by the test proxy", http.StatusBadGateway)
	}))
	w.onCleanup(w.hc.proxy.Close)
	return nil
}

func (w *world) expand(v string) string {
	r := strings.NewReplacer("{{bundle}}", w.hc.bundle, "{{bundle-dir}}", w.hc.bundleDir)
	v = r.Replace(v)
	if w.hc.proxy != nil {
		v = strings.ReplaceAll(v, "{{proxy}}", w.hc.proxy.URL)
	}
	return v
}

func (w *world) aClientIsMadeWithTheEnvironment(t *godog.Table) error {
	env := map[string]string{}
	for _, row := range t.Rows[1:] {
		env[row.Cells[0].Value] = w.expand(row.Cells[1].Value)
	}
	return w.makeClient(env)
}

func (w *world) aClientIsMadeWithTheEnvironmentOfThatSetting() error {
	return w.makeClient(map[string]string{w.hc.settingName: w.hc.settingValue})
}

func (w *world) makeClient(env map[string]string) error {
	w.hc.client, w.hc.mkErr = httpclient.NewClient(httpclient.Options{
		Getenv:  func(k string) string { return env[k] },
		Timeout: 3 * time.Second,
	})
	return nil
}

func (w *world) theClientCallsTheTLSServer() error {
	return w.call(w.hc.server.URL)
}

func (w *world) theClientCallsURL(url string) error { return w.call(url) }

func (w *world) call(url string) error {
	if w.hc.client == nil {
		return fmt.Errorf("no client was made: %v", w.hc.mkErr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := w.hc.client.Do(req)
	w.hc.callOK = err == nil && res.StatusCode == http.StatusOK
	if err == nil {
		_ = res.Body.Close()
	}
	return nil
}

func (w *world) theOutboundCallSucceeds() error {
	if !w.hc.callOK {
		return errors.New("the call failed")
	}
	return nil
}

func (w *world) theOutboundCallFails() error {
	if w.hc.callOK {
		return errors.New("the call succeeded")
	}
	return nil
}

func (w *world) makingTheClientFailsWithAFixedAnswer() error {
	if !errors.Is(w.hc.mkErr, httpclient.ErrCABundle) {
		return fmt.Errorf("making the client gave %v", w.hc.mkErr)
	}
	return nil
}

func (w *world) theAnswerDoesNotContainThePath() error {
	if w.hc.mkErr == nil {
		return errors.New("no answer")
	}
	for _, part := range []string{w.hc.settingValue, filepath.Base(w.hc.settingValue), w.hc.dir} {
		if strings.Contains(w.hc.mkErr.Error(), part) {
			return fmt.Errorf("the answer %q contains %q", w.hc.mkErr, part)
		}
	}
	return nil
}

func (w *world) theProxySaw(want string) error {
	w.hc.mu.Lock()
	defer w.hc.mu.Unlock()
	for _, s := range w.hc.seen {
		if s == want {
			return nil
		}
	}
	return fmt.Errorf("the proxy saw %v, want %q", w.hc.seen, want)
}

func (w *world) theProxyWasNotUsed() error {
	w.hc.mu.Lock()
	defer w.hc.mu.Unlock()
	if len(w.hc.seen) != 0 {
		return fmt.Errorf("the proxy saw %v", w.hc.seen)
	}
	return nil
}

func registerHTTPClient(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a private certificate authority and a server it signed$`, w.aPrivateAuthorityAndServer)
	sc.Step(`^the authority is written to a bundle file$`, w.theAuthorityIsWrittenToABundleFile)
	sc.Step(`^a second authority is written to a bundle file$`, w.aSecondAuthorityIsWrittenToABundleFile)
	sc.Step(`^the authority is written to a bundle folder with a file that is not a certificate$`, w.theAuthorityIsWrittenToABundleFolder)
	sc.Step(`^the bundle setting (SSL_CERT_FILE|SSL_CERT_DIR) points at (.+)$`, w.theBundleSettingPointsAt)
	sc.Step(`^a local proxy$`, w.aLocalProxy)
	sc.Step(`^a client is made with the environment:$`, w.aClientIsMadeWithTheEnvironment)
	sc.Step(`^a client is made with the environment of that setting$`, w.aClientIsMadeWithTheEnvironmentOfThatSetting)
	sc.Step(`^the client calls the server$`, w.theClientCallsTheTLSServer)
	sc.Step(`^the client calls "([^"]*)"$`, w.theClientCallsURL)
	sc.Step(`^the outbound call succeeds$`, w.theOutboundCallSucceeds)
	sc.Step(`^the outbound call fails$`, w.theOutboundCallFails)
	sc.Step(`^making the client fails with a fixed answer$`, w.makingTheClientFailsWithAFixedAnswer)
	sc.Step(`^the answer does not contain the bundle's path$`, w.theAnswerDoesNotContainThePath)
	sc.Step(`^the proxy was asked for "([^"]*)"$`, func(u string) error { return w.theProxySaw("GET " + u) })
	sc.Step(`^the proxy was asked to connect to "([^"]*)"$`, func(h string) error { return w.theProxySaw("CONNECT " + h) })
	sc.Step(`^the proxy was not used$`, w.theProxyWasNotUsed)
}
