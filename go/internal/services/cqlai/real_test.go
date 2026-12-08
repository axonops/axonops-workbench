//go:build cqlai_public

package cqlai

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/axonops/cqlai/pkg/db"
)

// reqErr satisfies gocql.RequestError, the server's answer to a request.
type reqErr struct {
	code int
	msg  string
}

func (e reqErr) Code() int       { return e.code }
func (e reqErr) Message() string { return e.msg }
func (e reqErr) Error() string   { return fmt.Sprintf("host 10.1.2.3: %s", e.msg) }

// cleanAmbient points HOME at an empty folder and clears every variable
// cqlai reads credentials from.
func cleanAmbient(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{
		"CASSANDRA_USERNAME", "CASSANDRA_PASSWORD", "CQLAI_USERNAME", "CQLAI_PASSWORD",
		"CQLSH_RC", "CASSANDRA_HOST", "CQLAI_HOST", "CQLAI_VAULT_PATH",
	} {
		t.Setenv(k, "")
	}
	return home
}

func TestAmbientAuth(t *testing.T) {
	home := cleanAmbient(t)
	if ambientAuth() {
		t.Fatal("clean environment reported ambient credentials")
	}

	for _, k := range []string{"CASSANDRA_USERNAME", "CASSANDRA_PASSWORD", "CQLAI_USERNAME", "CQLAI_PASSWORD"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, "x")
			if !ambientAuth() {
				t.Fatal("not detected")
			}
		})
	}

	rc := filepath.Join(home, ".cqlshrc")
	if err := os.WriteFile(rc, []byte("[connection]\nhostname = h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ambientAuth() {
		t.Fatal("a cqlshrc without credentials counted")
	}
	for _, body := range []string{"[authentication]\nUSERNAME = u\n", "[authentication]\npassword = p\n", "[authentication]\ncredentials = ~/.cassandra/creds\n"} {
		if err := os.WriteFile(rc, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if !ambientAuth() {
			t.Fatalf("not detected in %q", body)
		}
	}
	// CQLSH_RC replaces the default places.
	other := filepath.Join(t.TempDir(), "rc")
	if err := os.WriteFile(other, []byte("[connection]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CQLSH_RC", other)
	if ambientAuth() {
		t.Fatal("CQLSH_RC must replace the default files")
	}
}

func TestConnectError_MapsToSentinels(t *testing.T) {
	tests := map[string]error{
		"failed to connect to Cassandra with any supported protocol version: Provided username cassandra and/or password are incorrect": ErrAuth,
		"failed to connect: bad credentials": ErrAuth,
		"failed to create TLS configuration: failed to read CA certificate: open /x/ca.pem: no such file":                         ErrTLS,
		"tls: failed to verify certificate: x509: certificate signed by unknown authority":                                        ErrTLS,
		"failed to connect to Cassandra with any supported protocol version: dial tcp 10.0.0.1:9042: connect: connection refused": ErrConnect,
		"i/o timeout": ErrConnect,
	}
	for in, want := range tests {
		got := connectError(errors.New(in))
		if !errors.Is(got, want) {
			t.Errorf("connectError(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestConnectError_TLSCauses(t *testing.T) {
	tests := map[string]string{
		"failed to create TLS configuration: failed to read CA certificate: open /x/ca.pem: no such file":           "the CA certificate could not be read",
		"failed to create TLS configuration: failed to load client certificate: tls: failed to find any PEM data":   "the client certificate or key could not be loaded",
		"tls: failed to verify certificate: x509: certificate signed by unknown authority":                          "the server certificate is not trusted; add the cluster's CA certificate to the connection",
		"tls: failed to verify certificate: x509: certificate is valid for a.example.com, not 10.0.0.1":             "the server certificate does not match the host name",
		"x509: cannot validate certificate for 10.0.0.1 because it doesn't contain any IP SANs":                     "the server certificate does not match the host name",
		"certificate CN \"a\" doesn't match expected hostname \"b\"":                                                "the server certificate does not match the host name",
		"tls: failed to verify certificate: x509: certificate has expired or is not yet valid":                      "the server certificate has expired or is not yet valid",
		"tls: first record does not look like a TLS handshake":                                                      "the node did not answer with TLS",
		"remote error: tls: certificate required":                                                                   "the node refused the client certificate",
		"tls: failed to verify certificate: x509: “node1” certificate is not trusted":                               "the server certificate is not trusted; add the cluster's CA certificate to the connection",
		"tls: failed to verify certificate: x509: certificate relies on legacy Common Name field, use SANs instead": "the server certificate names the host only in its common name; allow legacy common names or use a certificate with SANs",
		"tls: failed to verify certificate: x509: “node1” certificate is not standards compliant":                   "the server certificate is not accepted by the system (macOS requires SANs and a validity under 825 days)",
		"tls: server selected unsupported protocol version 302":                                                     "the node offers only a TLS version older than 1.2",
		"remote error: tls: protocol version not supported":                                                         "the node offers only a TLS version older than 1.2",
		"remote error: tls: handshake failure":                                                                      "the node ended the handshake; it may need a client certificate or other TLS settings",
		"tls: handshake failure":                                                                                    "the TLS handshake failed",
	}
	for in, want := range tests {
		got := connectError(errors.New(in))
		if !errors.Is(got, ErrTLS) || Cause(got) != want {
			t.Errorf("connectError(%q) = %v (cause %q), want cause %q", in, got, Cause(got), want)
		}
		if strings.Contains(got.Error(), "/x/") || strings.Contains(got.Error(), "10.0.0.1") {
			t.Errorf("driver text leaked: %v", got)
		}
	}
}

func TestExecError(t *testing.T) {
	if execError(nil) != nil {
		t.Fatal("nil")
	}
	var se *StatementError
	err := execError(fmt.Errorf("wrapped: %w", reqErr{code: 0x2200, msg: "Invalid query"}))
	if !errors.As(err, &se) || se.Code != 0x2200 || se.Message != "Invalid query" {
		t.Fatalf("err = %#v", err)
	}
	if strings.Contains(err.Error(), "10.1.2.3") {
		t.Fatal("host in the error text")
	}
	if got := execError(context.Canceled); got != ErrCanceled {
		t.Fatalf("canceled -> %v", got)
	}
	if got := execError(context.DeadlineExceeded); got != ErrTimeout {
		t.Fatalf("deadline -> %v", got)
	}
	// A context error that carries the driver's text is still mapped.
	if got := execError(fmt.Errorf("dial 10.1.2.3: %w", context.Canceled)); got != ErrCanceled {
		t.Fatalf("wrapped canceled -> %v", got)
	}
	if got := execError(errors.New("gocql: no hosts available in the pool 10.1.2.3")); got != ErrExecute {
		t.Fatalf("other -> %v", got)
	}
}

func TestNewDriver_PrivateFiles(t *testing.T) {
	d, err := NewDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(d.configFile)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(d.configFile)
	if string(b) != "{}\n" {
		t.Fatalf("config = %q", b)
	}
	if fi.Mode().Perm()&0o077 != 0 && !isWindows() {
		t.Fatalf("config mode = %v", fi.Mode())
	}
	ca, cert, key, cleanup, err := d.writePEM(SSLParams{CACert: []byte("a"), ClientCert: []byte("b"), ClientKey: []byte("c")})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{ca, cert, key} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm()&0o077 != 0 && !isWindows() {
			t.Fatalf("%s mode = %v", p, st.Mode())
		}
	}
	cleanup()
	if _, err := os.Stat(ca); !os.IsNotExist(err) {
		t.Fatal("PEM files left behind")
	}
	if _, _, k, c2, err := d.writePEM(SSLParams{CACert: []byte("a")}); err != nil || k != "" {
		t.Fatalf("absent client material must give empty paths: %q, %v", k, err)
	} else {
		c2()
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.dir); !os.IsNotExist(err) {
		t.Fatal("driver folder left behind")
	}
}

func isWindows() bool { return os.PathSeparator == '\\' }

func TestOpen_RefusesAmbientCredentials(t *testing.T) {
	home := cleanAmbient(t)
	if err := os.WriteFile(filepath.Join(home, ".cqlshrc"), []byte("[authentication]\nusername = u\npassword = ambient-pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := NewDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for name, p := range map[string]ConnectParams{
		"none":          {Host: "127.0.0.1", Port: 1},
		"user only":     {Host: "127.0.0.1", Port: 1, Username: "u"},
		"password only": {Host: "127.0.0.1", Port: 1, Password: "p"},
	} {
		if _, err := d.Open(context.Background(), p); err != ErrAmbientConfig {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// These two call the real cqlai constructor; they need no server because the
// connection is refused (or the TLS material rejected) before any session
// exists.
func TestOpen_RealDriver_RefusedConnection(t *testing.T) {
	cleanAmbient(t)
	wd := t.TempDir()
	t.Chdir(wd)
	d, err := NewDriver(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	start := time.Now()
	_, err = d.Open(context.Background(), ConnectParams{
		Host: "127.0.0.1", Port: 1, Username: "u", Password: "p",
		Consistency: "LOCAL_ONE", ConnectTimeout: time.Second, RequestTimeout: time.Second,
	})
	if err != ErrConnect {
		t.Fatalf("err = %v, want the bare ErrConnect", err)
	}
	if time.Since(start) > 30*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
	if _, err := os.Stat(filepath.Join(wd, "cqlai_debug.log")); !os.IsNotExist(err) {
		t.Fatal("cqlai wrote its debug log")
	}
}

func TestOpen_RealDriver_BadTLSMaterial(t *testing.T) {
	cleanAmbient(t)
	dir := t.TempDir()
	d, err := NewDriver(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = d.Open(context.Background(), ConnectParams{
		Host: "127.0.0.1", Port: 1, Username: "u", Password: "p", Consistency: "LOCAL_ONE",
		ConnectTimeout: time.Second, RequestTimeout: time.Second,
		SSL: SSLParams{Enabled: true, CACert: []byte("-----BEGIN CERTIFICATE-----\nnot a certificate\n-----END CERTIFICATE-----\n")},
	})
	if !errors.Is(err, ErrTLS) || Cause(err) != "the CA certificate could not be read" {
		t.Fatalf("err = %v, want ErrTLS", err)
	}
	entries, _ := filepath.Glob(filepath.Join(d.dir, "tls-*"))
	if len(entries) != 0 {
		t.Fatalf("PEM folders left behind: %v", entries)
	}
}

func TestLastTraceIDFieldsExist(t *testing.T) {
	// lastTraceID reads these two unexported fields of cqlai's session; when
	// a newer cqlai renames them this fails instead of the trace button going
	// silently dead.
	if got := lastTraceID(&db.Session{}); got != "" {
		t.Fatalf("empty session: %q", got)
	}
	typ := reflect.TypeOf(db.Session{})
	ids, ok1 := typ.FieldByName("traceIDs")
	mu, ok2 := typ.FieldByName("traceMu")
	if !ok1 || !ok2 || ids.Type != reflect.TypeOf([][]byte(nil)) || mu.Type != reflect.TypeOf(sync.Mutex{}) {
		t.Fatal("cqlai no longer keeps traceIDs and traceMu as lastTraceID reads them")
	}
	s := &db.Session{}
	v := reflect.ValueOf(s).Elem().FieldByName("traceIDs")
	u := gocql.MustRandomUUID()
	*(*[][]byte)(unsafe.Pointer(v.UnsafeAddr())) = [][]byte{{1}, u[:]}
	if got := lastTraceID(s); got != u.String() {
		t.Fatalf("lastTraceID = %q, want %q", got, u.String())
	}
}
