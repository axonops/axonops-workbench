//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/internal/ipc"
	"github.com/axonops/axonops-workbench/internal/services/biometric"
	"github.com/axonops/axonops-workbench/internal/services/config"
	"github.com/axonops/axonops-workbench/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/files"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
	"github.com/axonops/axonops-workbench/internal/services/keychain/keychaintest"
	"github.com/axonops/axonops-workbench/internal/services/legacyfile"
	"github.com/axonops/axonops-workbench/internal/services/sshtunnel"
	"github.com/axonops/axonops-workbench/internal/services/transform"
	"github.com/axonops/axonops-workbench/internal/services/vault"
)

const connSlotService = "AxonOpsWorkbenchClustersSecrets"

// connWorld is what outlives an app restart in a connections scenario: the
// keychain entries of the connections and the app's key pair.
type connWorld struct {
	secrets *keychaintest.Store
	keys    *keychaintest.Store
	mgr     *crypto.Manager
}

func (w *world) startConnections(keys *keychaintest.Store) error {
	if w.dir == "" {
		return errors.New("an empty workbench folder is needed first")
	}
	c := w.ip.conn
	if c == nil {
		c = &connWorld{secrets: keychaintest.New()}
		w.ip.conn = c
	}
	if keys == nil {
		keys = keychaintest.New()
	}
	c.keys = keys
	c.mgr = crypto.NewManager(keys, nil, crypto.WithKeyBits(1024))

	specs := files.DefaultRoots("linux", true, "", w.dir, "", filepath.Join(w.dir, "temp"))
	mgr, err := files.NewManager(specs, files.WithDialogs(&w.cu.pick))
	if err != nil {
		return err
	}
	var host ipc.Host = quietHost{}
	if w.ip.xferOn {
		host = &recordingHost{p: &w.ip.pushes}
	}
	deps := &ipc.Deps{
		Host:     host,
		Config:   config.NewService(w.store()),
		Files:    files.NewService(mgr),
		Crypto:   crypto.NewService(c.mgr),
		Keychain: keychain.NewService(c.secrets),
		// The fixed machine ID of the machine-id scenarios
		MachineID: w.machineIDService(),
		Roots:     mgr,
		Transform: transform.NewService(transform.NewManager(transform.WithSealer(c.mgr), transform.WithFiles(mgr), transform.WithGrants(mgr))),
		Launcher:  &w.ip.launch,
		Webviews:  &w.ip.webviews,
		// The files an earlier version saved as paths are read from outside the
		// folders the app keeps its own data in.
		LegacyFiles: legacyfile.New(legacyfile.WithProtected(mgr.RootDirs)),
	}
	// Touch ID is wired into every ipc layer, off until a scenario turns it
	// on, with its switch in a keychain of its own so the secrets keychain sees
	// no extra call.
	if w.ip.bio == nil {
		w.ip.bio = &bddTouchID{available: true}
	}
	bioMgr := biometric.NewManager(keychaintest.New(), w.ip.bio)
	deps.Biometric, deps.CredentialGate = biometric.NewService(bioMgr), bioMgr
	if w.ip.cqlTunnel {
		tm := sshtunnel.NewManager(nil)
		w.onCleanup(tm.Shutdown)
		deps.SSHTunnel, deps.TunnelLabels = sshtunnel.NewService(tm), tm
		w.cq.tunnelSrc = managerPorts{tm}
	}
	if w.ip.cqlOn {
		deps.CQL = w.cqService()
		if w.ip.xferOn {
			deps.CQLTransfer = cqlai.NewTransfer(w.cq.mgr, mgr, w.xf.limits)
		}
	}
	if w.vt.srv != nil {
		vm := vault.NewManager(vault.WithEnv(func(string) string { return "" }))
		w.onCleanup(vm.Shutdown)
		deps.Vault = vm
	}
	reg, err := ipc.NewRegistry(deps)
	if err != nil {
		return err
	}
	s := &w.ip
	s.fileMgr = mgr
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	return nil
}

func (w *world) connectionsLayer() error { return w.startConnections(nil) }

func (w *world) connectionsRestart(how string) error {
	if w.ip.conn == nil {
		return errors.New("no connections layer in this scenario")
	}
	if how == "with a new key pair" {
		return w.startConnections(keychaintest.New())
	}
	return w.startConnections(w.ip.conn.keys)
}

func (w *world) connectionsKeysFail() error {
	if w.ip.conn == nil {
		return errors.New("no connections layer in this scenario")
	}
	w.ip.conn.keys.FailWith(errors.New("key store unavailable"))
	return nil
}

func (w *world) connectionsKeysRecover() error {
	w.ip.conn.keys.FailWith(nil)
	return nil
}

func (w *world) aWorkspaceExists(name, id string) error {
	payload := fmt.Sprintf(`{"id":%q,"name":%q,"color":"#0e8cc4"}`, id, name)
	w.ip.window = ipc.WindowMain
	_, err := w.ip.svc.Invoke(context.Background(), "workspaces:create", json.RawMessage(payload))
	return err
}

func (w *world) listedConnections() ([]map[string]any, error) {
	if err := w.theCallSucceeds(); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(w.ip.value)
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("the answer is not a list of connections: %w", err)
	}
	return list, nil
}

func (w *world) listedConnection(name string) (map[string]any, error) {
	list, err := w.listedConnections()
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if c["name"] == name {
			return c, nil
		}
	}
	return nil, fmt.Errorf("connection %q is not listed", name)
}

func (w *world) connectionsListed(n int) error {
	list, err := w.listedConnections()
	if err != nil {
		return err
	}
	if len(list) != n {
		return fmt.Errorf("%d connections are listed, want %d", len(list), n)
	}
	return nil
}

func (w *world) secretOf(name, field string) (string, error) {
	c, err := w.listedConnection(name)
	if err != nil {
		return "", err
	}
	info, _ := c["info"].(map[string]any)
	secrets, _ := info["secrets"].(map[string]any)
	v, ok := secrets[field].(string)
	if !ok {
		return "", fmt.Errorf("connection %q lists no %s secret", name, field)
	}
	return v, nil
}

func (w *world) listedSecretIsEncrypted(name, field string) error {
	v, err := w.secretOf(name, field)
	if err != nil {
		return err
	}
	if !crypto.LooksEncrypted(v) {
		return fmt.Errorf("the %s of %q is not a ciphertext", field, name)
	}
	return nil
}

func (w *world) listedSecretOpensTo(name, field, want string) error {
	v, err := w.secretOf(name, field)
	if err != nil {
		return err
	}
	got, err := w.ip.conn.mgr.Decrypt(context.Background(), v)
	if err != nil {
		return fmt.Errorf("the %s of %q does not open: %w", field, name, err)
	}
	if got != want {
		return fmt.Errorf("the %s of %q opens to something else", field, name)
	}
	return nil
}

func (w *world) listedConnectionHasNoSecrets(name string) error {
	c, err := w.listedConnection(name)
	if err != nil {
		return err
	}
	info, _ := c["info"].(map[string]any)
	if s, _ := info["secrets"].(map[string]any); len(s) != 0 {
		return fmt.Errorf("connection %q lists %d secrets", name, len(s))
	}
	return nil
}

func (w *world) theAnswerDoesNotContain(text string) error {
	b, _ := json.Marshal(w.ip.value)
	if strings.Contains(string(b), text) {
		return errors.New("the answer holds a cleartext secret")
	}
	return nil
}

func (w *world) noFileContains(text string) error {
	var hits []string
	err := filepath.WalkDir(w.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr == nil && strings.Contains(string(b), text) {
			hits = append(hits, strings.TrimPrefix(p, w.dir))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(hits) > 0 {
		return fmt.Errorf("%d file(s) hold the text: %v", len(hits), hits)
	}
	return nil
}

func (w *world) fileContains(rel, text string) error {
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	if !strings.Contains(string(b), text) {
		return fmt.Errorf("%s does not hold %q", rel, text)
	}
	return nil
}

func (w *world) keychainHoldsOnlyCiphertexts(id string) error {
	blob, err := w.ip.conn.secrets.Get(context.Background(), connSlotService, id)
	if err != nil {
		return fmt.Errorf("no keychain entry for %q", id)
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(blob), &m); err != nil || len(m) == 0 {
		return errors.New("the keychain entry is not a set of values")
	}
	for k, v := range m {
		if !crypto.LooksEncrypted(v) {
			return fmt.Errorf("%s is kept as it was typed", k)
		}
	}
	return nil
}

func (w *world) keychainIsEmptyFor(id string) error {
	if _, err := w.ip.conn.secrets.Get(context.Background(), connSlotService, id); err == nil {
		return fmt.Errorf("the keychain still holds an entry for %q", id)
	}
	return nil
}

func (w *world) keychainHoldsPlain(field, id, value string) error {
	w.ip.conn.secrets.Seed(connSlotService, id, fmt.Sprintf(`{%q:%q}`, field, value))
	return nil
}

// aConnectionWithStoredValues writes a connection whose list entry holds a
// password and whose tunnel file holds a passphrase, neither a ciphertext.
func (w *world) aConnectionWithStoredValues(name, workspaceFolder, password, passphrase string) error {
	dir, err := w.workspacesRoot()
	if err != nil {
		return err
	}
	base := filepath.Join(dir, workspaceFolder)
	write := func(rel, text string) error {
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(text), 0o600)
	}
	id := "connection-stored0001"
	if err := write("connections.json", fmt.Sprintf(`[{"name":%q,"folder":%q,"password":%q}]`, name, name, password)); err != nil {
		return err
	}
	if err := write(name+"/info.json", fmt.Sprintf(`{"id":%q,"datacenter":"dc1"}`, id)); err != nil {
		return err
	}
	if err := write(name+"/config/cqlsh.rc", "[connection]\nhostname = 10.0.0.9\n"); err != nil {
		return err
	}
	return write(name+"/config/ssh-tunnel.json", fmt.Sprintf(`{"host":"bastion","port":"22","dstAddr":"10.0.0.9","dstPort":"9042","passphrase":%q}`, passphrase))
}

func (w *world) snapshotConnectionFiles() (string, error) {
	dir, err := w.workspacesRoot()
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			sb.WriteString(p + "\x00" + string(b) + "\x00")
		}
		return nil
	})
	return sb.String(), nil
}

func (w *world) connectionFilesRemembered() error {
	snap, err := w.snapshotConnectionFiles()
	w.ip.manifestSeed = snap
	return err
}

func (w *world) connectionFilesUnchanged() error {
	snap, err := w.snapshotConnectionFiles()
	if err != nil {
		return err
	}
	if snap != w.ip.manifestSeed {
		return errors.New("a file was rewritten")
	}
	return nil
}

func registerIPCConnections(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over the real files, crypto and keychain services$`, w.connectionsLayer)
	sc.Step(`^the app is restarted (keeping its keys|with a new key pair)$`, func(how string) error {
		return w.connectionsRestart(strings.Replace(how, "keeping its keys", "", 1))
	})
	sc.Step(`^the app's key store is unavailable$`, w.connectionsKeysFail)
	sc.Step(`^the app's key store is available again$`, w.connectionsKeysRecover)
	sc.Step(`^a workspace "([^"]*)" exists with the ID "([^"]*)"$`, w.aWorkspaceExists)
	sc.Step(`^(\d+) connections? (?:is|are) listed$`, w.connectionsListed)
	sc.Step(`^the listed connection "([^"]*)" has its "([^"]*)" secret as a ciphertext$`, w.listedSecretIsEncrypted)
	sc.Step(`^the "([^"]*)" secret of the listed connection "([^"]*)" opens to "([^"]*)"$`, func(field, name, want string) error {
		return w.listedSecretOpensTo(name, field, want)
	})
	sc.Step(`^the listed connection "([^"]*)" has no secrets$`, w.listedConnectionHasNoSecrets)
	sc.Step(`^the answer does not contain "([^"]*)"$`, w.theAnswerDoesNotContain)
	sc.Step(`^no file in the workbench folder contains "([^"]*)"$`, w.noFileContains)
	sc.Step(`^the file "([^"]*)" in the workspaces root contains "([^"]*)"$`, w.fileContains)
	sc.Step(`^the keychain entry of the connection "([^"]*)" holds only ciphertexts$`, w.keychainHoldsOnlyCiphertexts)
	sc.Step(`^the keychain holds nothing for the connection "([^"]*)"$`, w.keychainIsEmptyFor)
	sc.Step(`^the keychain holds the value "([^"]*)" as the "([^"]*)" of the connection "([^"]*)"$`, func(value, field, id string) error {
		return w.keychainHoldsPlain(field, id, value)
	})
	sc.Step(`^the connection "([^"]*)" in the workspace folder "([^"]*)" whose list entry holds the password "([^"]*)" and whose tunnel file holds the passphrase "([^"]*)"$`, w.aConnectionWithStoredValues)
	sc.Step(`^the connection files are noted$`, w.connectionFilesRemembered)
	sc.Step(`^the connection files are as they were noted$`, w.connectionFilesUnchanged)
}
