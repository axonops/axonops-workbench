//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/sshtunnel"
)

// expandTokens fills in the places a scenario cannot know in advance:
//
//	{{picked:NAME}}  a file in the scenario's folder of picked files, which is
//	                 outside the workbench's own folders
//	{{root:NAME}}    the folder of a files root of the workbench
//	{{placeholders:N}} the placeholder ${db_port} N times
//	{{ssh-port}}     the port of the scenario's SSH server
//	{{echo-host}}, {{echo-port}}  the destination service behind it
//
// With json set the result is safe inside a JSON string.
func (w *world) expandTokens(s string, asJSON bool) string {
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "}}")
		if j < 0 {
			return s
		}
		tok := s[i+2 : i+j]
		val := w.tokenValue(tok)
		if asJSON && strings.Contains(tok, ":") {
			b, _ := json.Marshal(val)
			val = strings.Trim(string(b), `"`)
		}
		s = s[:i] + val + s[i+j+2:]
	}
}

func (w *world) tokenValue(tok string) string {
	kind, name, _ := strings.Cut(tok, ":")
	switch kind {
	case "vault":
		if w.vt.srv == nil {
			return "{{error}}"
		}
		return w.vt.srv.URL
	case "picked":
		d, err := w.pickedFilesFolder()
		if err != nil {
			return "{{error}}"
		}
		return filepath.Join(d, name)
	case "grant":
		return w.xf.token
	case "root":
		if w.ip.fileMgr != nil {
			if dir, ok := w.ip.fileMgr.RootDir(name); ok {
				return dir
			}
		}
		return "{{no such root}}"
	case "placeholders":
		n, _ := strconv.Atoi(name)
		return strings.Repeat("${db_port}", n)
	case "ssh-port":
		if w.tun.srv != nil {
			return strconv.Itoa(w.tun.srv.port)
		}
	case "echo-host", "echo-port":
		if host, port, err := net.SplitHostPort(w.tun.echoAddr); err == nil {
			if kind == "echo-host" {
				return host
			}
			return port
		}
	}
	return "{{" + tok + "}}"
}

// managerPorts resolves a tunnel ID to its local port, as the application does.
type managerPorts struct{ m *sshtunnel.Manager }

func (t managerPorts) LocalPort(ctx context.Context, id string) (int, error) {
	st, err := t.m.Status(ctx, id)
	if err != nil {
		return 0, err
	}
	if st.State != sshtunnel.StateOpen {
		return 0, errors.New("tunnel not open")
	}
	return st.LocalPort, nil
}

func (w *world) theCQLChannelsAreServedThroughATunnelManager() error {
	w.ip.cqlOn, w.ip.cqlTunnel = true, true
	return w.startConnections(nil)
}

func (w *world) writeAt(path string, data []byte) error {
	path = w.expandTokens(path, false)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func (w *world) aFileHoldsThePrivateKeyOf(path, name string) error {
	priv, err := w.keyPair(name)
	if err != nil {
		return err
	}
	text, err := pemOf(priv, "")
	if err != nil {
		return err
	}
	return w.writeAt(path, []byte(text))
}

func tlsFileText(kind, label string) string {
	if kind == "key" {
		return "-----BEGIN PRIVATE KEY-----\n" + label + "\n-----END PRIVATE KEY-----\n"
	}
	return cqPEM(label)
}

func (w *world) aFileHoldsTheTLS(path, kind, label string) error {
	return w.writeAt(path, []byte(tlsFileText(kind, label)))
}

func (w *world) aFileHoldsTheText(path, text string) error {
	return w.writeAt(path, []byte(strings.ReplaceAll(text, `\n`, "\n")))
}

func (w *world) aFileHoldsBytesOfKeyText(path string, n int) error {
	head := "-----BEGIN PRIVATE KEY-----\n"
	return w.writeAt(path, []byte(head+strings.Repeat("A", n)+"\n-----END PRIVATE KEY-----\n"))
}

func (w *world) isASymbolicLinkTo(link, target string) error {
	link, target = w.expandTokens(link, false), w.expandTokens(target, false)
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return err
	}
	return os.Symlink(target, link)
}

func (w *world) theFileIsRemoved(path string) error {
	return os.Remove(w.expandTokens(path, false))
}

// theSavedVariablesAre keeps the variables the way Settings does: a manifest
// and the values, in the two keychain slots.
func (w *world) theSavedVariablesAre(t *godog.Table) error {
	if w.ip.conn == nil {
		return errors.New("the connections layer is not running")
	}
	type entry struct {
		Name  string   `json:"name"`
		Scope []string `json:"scope"`
		Value string   `json:"value,omitempty"`
	}
	var manifest, values []entry
	for _, r := range t.Rows[1:] {
		scope := strings.Split(r.Cells[1].Value, ",")
		manifest = append(manifest, entry{Name: r.Cells[0].Value, Scope: scope})
		values = append(values, entry{Name: r.Cells[0].Value, Scope: scope, Value: r.Cells[2].Value})
	}
	m, _ := json.Marshal(manifest)
	v, _ := json.Marshal(values)
	return w.setVariableSlots(string(m), string(v))
}

// theSavedVariablesDocumentsAreText takes JSON written with single quotes, as a
// double quote cannot be part of a step's argument.
func (w *world) theSavedVariablesDocumentsAreText(manifest, values string) error {
	q := strings.NewReplacer("'", `"`)
	return w.setVariableSlots(q.Replace(manifest), q.Replace(values))
}

func (w *world) setVariableSlots(manifest, values string) error {
	svc := keychain.NewService(w.ip.conn.secrets)
	ctx := context.Background()
	if err := svc.Set(ctx, keychain.SlotVarsManifest, "", manifest); err != nil {
		return err
	}
	return svc.Set(ctx, keychain.SlotVarsValues, "", values)
}

// theSavedConnectionHoldsTheSSHKeyPath leaves the connection as the Electron
// app did: the key is the encrypted path of its file, in the keychain entry.
func (w *world) theSavedConnectionHoldsTheSSHKeyPath(id, path string) error {
	if w.ip.conn == nil {
		return errors.New("the connections layer is not running")
	}
	ctx := context.Background()
	kc := keychain.NewService(w.ip.conn.secrets)
	cur := map[string]string{}
	if raw, err := kc.Get(ctx, keychain.SlotClusterSecrets, id); err == nil {
		if err := json.Unmarshal([]byte(raw), &cur); err != nil {
			return err
		}
	}
	ct, err := crypto.NewService(w.ip.conn.mgr).Encrypt(ctx, w.expandTokens(path, false))
	if err != nil {
		return err
	}
	cur["sshPrivatekey"] = ct
	b, _ := json.Marshal(cur)
	return kc.Set(ctx, keychain.SlotClusterSecrets, id, string(b))
}

// theCQLSHRCOfTheConnectionIs writes the file as the Electron app left it,
// with the paths of the TLS files.
func (w *world) theCQLSHRCOfTheConnectionIs(connection, workspace, text string) error {
	root, ok := w.ip.fileMgr.RootDir(files.RootWorkspaces)
	if !ok {
		return errors.New("no workspaces root")
	}
	text = strings.ReplaceAll(w.expandTokens(text, false), `\n`, "\n")
	return os.WriteFile(filepath.Join(root, workspace, connection, "config", "cqlsh.rc"), []byte(text), 0o600)
}

func (w *world) theClusterWasGivenTheClientKeyText(label string) error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if string(p.SSL.ClientKey) != tlsFileText("key", label) {
		return fmt.Errorf("the client key given to the cluster is not the file's content")
	}
	return nil
}

func (w *world) theClusterWasContactedThroughALocalTunnel() error {
	p, err := w.lastParams()
	if err != nil {
		return err
	}
	if p.Host != "127.0.0.1" || p.Port == 9042 {
		return fmt.Errorf("the cluster was contacted at %s:%d, not through a local tunnel port", p.Host, p.Port)
	}
	return nil
}

func (w *world) noFileOfTheWorkbenchHoldsTheKey() error {
	return w.noFileContains("PRIVATE KEY-----")
}

func registerIPCCQLLegacy(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer serves the cql channels over that cluster and a tunnel manager$`, w.theCQLChannelsAreServedThroughATunnelManager)
	sc.Step(`^a file "([^"]*)" holds the private key of the key pair "([^"]*)"$`, w.aFileHoldsThePrivateKeyOf)
	sc.Step(`^a file "([^"]*)" holds the TLS (certificate|key) "([^"]*)"$`, w.aFileHoldsTheTLS)
	sc.Step(`^a file "([^"]*)" holds the text "([^"]*)"$`, w.aFileHoldsTheText)
	sc.Step(`^a file "([^"]*)" holds (\d+) bytes of key text$`, w.aFileHoldsBytesOfKeyText)
	sc.Step(`^"([^"]*)" is a symbolic link to "([^"]*)"$`, w.isASymbolicLinkTo)
	sc.Step(`^the file "([^"]*)" is removed$`, w.theFileIsRemoved)
	sc.Step(`^the saved variables are:$`, w.theSavedVariablesAre)
	sc.Step(`^the saved variables manifest is the text "([^"]*)" and the values are the text "([^"]*)"$`, w.theSavedVariablesDocumentsAreText)
	sc.Step(`^the saved connection "([^"]*)" holds the SSH key path "([^"]*)"$`, w.theSavedConnectionHoldsTheSSHKeyPath)
	sc.Step(`^the cqlsh\.rc of the connection "([^"]*)" in the workspace "([^"]*)" is "([^"]*)"$`, w.theCQLSHRCOfTheConnectionIs)
	sc.Step(`^the cluster was given the client key text "([^"]*)"$`, w.theClusterWasGivenTheClientKeyText)
	sc.Step(`^the cluster was contacted through a local tunnel$`, w.theClusterWasContactedThroughALocalTunnel)
	sc.Step(`^no file of the workbench holds a private key$`, w.noFileOfTheWorkbenchHoldsTheKey)
}
