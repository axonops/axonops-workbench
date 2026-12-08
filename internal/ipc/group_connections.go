package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/files"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
)

// The renderer kept the connections of a workspace with Node's fs: the
// workspace's connections.json lists them, and each has a folder with an
// info.json, a config/cqlsh.rc and a config/ssh-tunnel.json. These channels
// are what its connections module calls instead. They work through the
// sandboxed files service and the workspace's folder, which is found from the
// workspace's ID, so no path comes from the renderer.
//
// Credentials are never kept in a file. They are encrypted here with the
// app's key and the ciphertexts are kept in the keychain slot for the
// connection, as before. A value found in a file or in the keychain that is
// not a ciphertext is encrypted and moved when the connection is listed. A
// list answer holds only ciphertexts.
const (
	ConnectionsList       = "connections:list"
	ConnectionsSave       = "connections:save"
	ConnectionsUpdate     = "connections:update"
	ConnectionsDelete     = "connections:delete"
	ConnectionsAccessible = "connections:accessible"
)

// Errors of the connection channels. They carry nothing from the store.
var (
	// ErrConnectionInvalid is returned when a field is out of its range.
	ErrConnectionInvalid = errors.New("ipc: invalid connection")
	// ErrConnectionNotFound is returned when the workspace has no such connection.
	ErrConnectionNotFound = errors.New("ipc: connection not found")
	// ErrConnectionDuplicate is returned when the name or ID is already taken.
	ErrConnectionDuplicate = errors.New("ipc: connection already exists")
	// ErrConnectionStore is returned when the connections cannot be read or
	// written. A damaged list is never replaced.
	ErrConnectionStore = errors.New("ipc: connection store unavailable")
	// ErrConnectionSecrets is returned when the credentials cannot be
	// encrypted or kept.
	ErrConnectionSecrets = errors.New("ipc: connection secrets unavailable")
)

const (
	connInfoFile       = "info.json"
	connCQLSHRCFile    = "config/cqlsh.rc"
	connSSHFile        = "config/ssh-tunnel.json"
	connSecretsFile    = "secrets.json"
	maxConnections     = 500
	maxCQLSHRC         = 64 << 10
	maxConnectionFile  = 128 << 10
	maxConnectionsFile = 1 << 20
	maxSecretLen       = 16 << 10
	maxConnPayload     = 256 << 10
	maxFieldLen        = 255
)

var (
	connectionIDRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	secretNameRe    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,31}$`)
	portRe          = regexp.MustCompile(`^[0-9]{1,5}$`)
	cqlshrcSecretRe = regexp.MustCompile(`(?im)^[ \t]*(username|password|credentials)[ \t]*[=:]`)
)

// secretNames are the credentials a connection may have. Every one is
// encrypted.
var secretNames = map[string]bool{
	"username": true, "password": true, "vaultToken": true,
	"sshUsername": true, "sshPassword": true, "sshPassphrase": true, "sshPrivatekey": true,
	"tlsCA": true, "tlsCert": true, "tlsKey": true, "vaultCACert": true,
}

// fileSecrets are kept as ciphertexts in the connection's folder, not in the
// keychain: macOS holds at most about 4 KB in one keychain item, less than a
// certificate chain and key once encrypted.
var fileSecrets = map[string]bool{"tlsCA": true, "tlsCert": true, "tlsKey": true, "sshPrivatekey": true, "vaultCACert": true}

// authSecrets and sshSecrets are dropped when the user chooses to be asked
// for that credential next time. The SSH private key is not one of them: the
// prompt has no field for it, and 1.2.6 kept it. It goes with the tunnel.
var (
	authSecrets = []string{"username", "password", "vaultToken"}
	sshSecrets  = []string{"sshUsername", "sshPassword", "sshPassphrase"}
)

// tunnelFileKeys maps the names a tunnel file may use for a credential to the
// credential's name.
var tunnelFileKeys = map[string]string{
	"username": "sshUsername", "password": "sshPassword",
	"passphrase": "sshPassphrase", "privatekey": "sshPrivatekey",
}

func init() { RegisterGroup("connections", connectionsGroup) }

// secretEncrypter is the part of crypto.Service the channels use.
type secretEncrypter interface {
	Encrypt(ctx context.Context, text string) (string, error)
}

type connectionStore struct {
	fs    workspaceFiles
	ws    *workspaceStore
	kc    keychainAPI
	enc   secretEncrypter
	stage *fileStage
}

func connectionsGroup(d *Deps) []Entry {
	return connectionEntries(d.Files, d.Keychain, d.Crypto, d.fileStage())
}

func connectionEntries(f workspaceFiles, kc keychainAPI, enc secretEncrypter, stage ...*fileStage) []Entry {
	st := &connectionStore{fs: f, ws: newWorkspaceStore(f), kc: kc, enc: enc}
	if len(stage) > 0 {
		st.stage = stage[0]
	}
	spec := func(channel string, max int, targets ...string) Spec {
		return Spec{
			Channel: channel, Kind: KindInvoke, Windows: []string{WindowMain},
			MaxPayload: max, Targets: targets,
		}
	}
	const (
		read   = "files.Service.ReadText"
		write  = "files.Service.WriteText"
		exists = "files.Service.Exists"
		mkdir  = "files.Service.Mkdir"
		rmTree = "files.Service.RemoveTree"
		rename = "files.Service.Rename"
		kget   = "keychain.Service.Get"
		kset   = "keychain.Service.Set"
		kdel   = "keychain.Service.Delete"
		encr   = "crypto.Service.Encrypt"
	)
	saveSpec := spec(ConnectionsSave, maxConnPayload, read, exists, mkdir, write, rmTree, encr, kset, kdel)
	updateSpec := spec(ConnectionsUpdate, maxConnPayload, read, exists, rename, write, rmTree, encr, kget, kset, kdel)
	saveSpec.Timeout, updateSpec.Timeout = time.Minute, time.Minute

	return []Entry{
		Handle(spec(ConnectionsList, 4<<10, read, write, rmTree, kget, kset, kdel, encr),
			func(ctx context.Context, _ Call, p listConnections) (Result, error) {
				v, err := st.list(ctx, p)
				return Result{Value: v}, err
			}),
		Handle(saveSpec, func(ctx context.Context, c Call, p saveConnection) (Result, error) {
			v, err := st.save(ctx, c.Window, p)
			return Result{Value: v}, err
		}),
		Handle(updateSpec, func(ctx context.Context, c Call, p updateConnection) (Result, error) {
			v, err := st.update(ctx, c.Window, p)
			return Result{Value: v}, err
		}),
		Handle(spec(ConnectionsDelete, 4<<10, read, write, rmTree, kdel),
			func(ctx context.Context, _ Call, p deleteConnection) (Result, error) {
				v, err := st.remove(ctx, p)
				return Result{Value: v}, err
			}),
		Handle(spec(ConnectionsAccessible, 4<<10, read, exists),
			func(ctx context.Context, _ Call, p connectionRef) (Result, error) {
				v, err := st.accessible(ctx, p)
				return Result{Value: v}, err
			}),
	}
}

// ---- payloads ----

type listConnections struct {
	WorkspaceID string `json:"workspaceId"`
}

type connectionRef struct {
	WorkspaceID string `json:"workspaceId"`
	Folder      string `json:"folder"`
}

type deleteConnection struct {
	WorkspaceID string `json:"workspaceId"`
	Folder      string `json:"folder"`
	KeepFiles   bool   `json:"keepFiles"`
}

type saveConnection struct {
	WorkspaceID string       `json:"workspaceId"`
	Connection  connectionIn `json:"connection"`
}

type updateConnection struct {
	WorkspaceID string `json:"workspaceId"`
	Folder      string `json:"folder"`
	// KeepTunnel leaves the stored tunnel and its credentials as they are
	// when the connection comes without one.
	KeepTunnel bool         `json:"keepTunnel,omitempty"`
	Connection connectionIn `json:"connection"`
}

type connectionIn struct {
	Name    string `json:"name"`
	CQLSHRC string `json:"cqlshrc"`
	Info    infoIn `json:"info"`
	SSH     *sshIn `json:"ssh,omitempty"`
	// Files are references from files:stage, resolved here. ClearFiles names
	// kinds of file to forget on an update.
	Files      *stagedRefs `json:"files,omitempty"`
	ClearFiles []string    `json:"clearFiles,omitempty"`
}

type infoIn struct {
	ID                 string            `json:"id"`
	Datacenter         string            `json:"datacenter"`
	AxonOpsIntegration *axonOpsInfo      `json:"axonOpsIntegration,omitempty"`
	Vault              *vaultInfo        `json:"vault,omitempty"`
	Credentials        *credentialsInfo  `json:"credentials,omitempty"`
	Secrets            map[string]string `json:"secrets,omitempty"`
}

type axonOpsInfo struct {
	Organization string `json:"organization"`
	ClusterName  string `json:"clusterName"`
	URL          string `json:"url"`
}

type vaultInfo struct {
	Path      string `json:"path"`
	Addr      string `json:"addr"`
	Namespace string `json:"namespace"`
	CACert    string `json:"caCert"`
}

type credentialsInfo struct {
	Auth bool `json:"auth,omitempty"`
	SSH  bool `json:"ssh,omitempty"`
}

// flexText takes a JSON string or number, as the page sends a port either way.
type flexText string

func (f *flexText) UnmarshalJSON(b []byte) error {
	var n json.Number
	if err := json.Unmarshal(b, &n); err == nil && !bytes.HasPrefix(bytes.TrimSpace(b), []byte(`"`)) {
		*f = flexText(n.String())
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New("text or number expected")
	}
	*f = flexText(s)
	return nil
}

// sshIn is the tunnel of a connection. Privatekey is a credential: it is
// kept like the others and never written to the tunnel's file.
type sshIn struct {
	Host       flexText `json:"host"`
	Port       flexText `json:"port"`
	DstAddr    flexText `json:"dstAddr"`
	DstPort    flexText `json:"dstPort"`
	Privatekey string   `json:"privatekey,omitempty"`
	Passphrase string   `json:"passphrase,omitempty"`
}

// sshFile is what ssh-tunnel.json holds.
type sshFile struct {
	Host    string `json:"host"`
	Port    string `json:"port"`
	DstAddr string `json:"dstAddr"`
	DstPort string `json:"dstPort"`
}

// ---- answers ----

type connectionView struct {
	Name    string   `json:"name"`
	Folder  string   `json:"folder"`
	SCB     bool     `json:"scb,omitempty"`
	Info    infoView `json:"info"`
	CQLSHRC string   `json:"cqlshrc"`
	SSH     *sshFile `json:"ssh,omitempty"`
}

type infoView struct {
	ID                         string            `json:"id"`
	Datacenter                 string            `json:"datacenter"`
	SecureConnectionBundlePath string            `json:"secureConnectionBundlePath,omitempty"`
	AxonOpsIntegration         *axonOpsInfo      `json:"axonOpsIntegration,omitempty"`
	Vault                      *vaultInfo        `json:"vault,omitempty"`
	Credentials                *credentialsInfo  `json:"credentials,omitempty"`
	Secrets                    map[string]string `json:"secrets,omitempty"`
}

// savedConnection is the answer of save and update: the ciphertexts the page
// may keep on the connection's element.
type savedConnection struct {
	Secrets map[string]string `json:"secrets"`
}

// ---- validation ----

func badConn(why string) error { return fmt.Errorf("%w: %s", ErrConnectionInvalid, why) }

// plainText is what a person can type into a text box and the page can put
// into its markup: no control characters, angle brackets or double quotes.
func plainText(s string, max int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || strings.ContainsRune(`<>"`, r) {
			return false
		}
	}
	return true
}

func checkConnFolder(folder string) error {
	if err := checkFolder(folder); err != nil || strings.EqualFold(folder, connectionsFile) {
		return badConn("folder")
	}
	return nil
}

func (a *axonOpsInfo) valid() bool {
	return plainText(a.Organization, maxFieldLen) && plainText(a.ClusterName, maxFieldLen) && plainText(a.URL, 1024)
}

// vaultSource is the connection's Vault settings when it reads its credentials
// from there, and nil otherwise: without a secret path there is no Vault.
func (c infoView) vaultSource() *vaultInfo {
	if c.Vault == nil || strings.TrimSpace(c.Vault.Path) == "" {
		return nil
	}
	v := *c.Vault
	return &v
}

func (v *vaultInfo) valid() bool {
	for _, s := range []string{v.Path, v.Addr, v.Namespace, v.CACert} {
		if !plainText(s, 1024) {
			return false
		}
	}
	return true
}

func hostText(s string) bool { return s != "" && plainText(s, 253) && !strings.ContainsAny(s, " \t") }

func (s *sshIn) check() (sshFile, error) {
	f := sshFile{Host: string(s.Host), Port: string(s.Port), DstAddr: string(s.DstAddr), DstPort: string(s.DstPort)}
	if f.Port == "" {
		f.Port = "22"
	}
	for _, p := range []string{f.Port, f.DstPort} {
		if n, err := strconv.Atoi(p); !portRe.MatchString(p) || err != nil || n < 1 || n > 65535 {
			return f, badConn("ssh port")
		}
	}
	if !hostText(f.Host) || !hostText(f.DstAddr) {
		return f, badConn("ssh host")
	}
	return f, nil
}

// checkSecret accepts a credential as typed: text without NUL, not empty.
func checkSecret(v string) bool {
	return v != "" && len(v) <= maxSecretLen && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
}

// checkIn validates a connection to be written and returns the folder its name
// gives, the tunnel's file and the credentials to encrypt.
func checkIn(c *connectionIn) (folder string, ssh *sshFile, plain map[string]string, err error) {
	if folder, err = checkName(c.Name); err != nil {
		return "", nil, nil, badConn("name")
	}
	if err = checkConnFolder(folder); err != nil {
		return "", nil, nil, err
	}
	if len(c.CQLSHRC) > maxCQLSHRC || !utf8.ValidString(c.CQLSHRC) || strings.ContainsRune(c.CQLSHRC, 0) ||
		cqlshrcSecretRe.MatchString(c.CQLSHRC) {
		return "", nil, nil, badConn("cqlshrc")
	}
	in := &c.Info
	if !connectionIDRe.MatchString(in.ID) || !plainText(in.Datacenter, maxFieldLen) {
		return "", nil, nil, badConn("info")
	}
	if (in.AxonOpsIntegration != nil && !in.AxonOpsIntegration.valid()) || (in.Vault != nil && !in.Vault.valid()) {
		return "", nil, nil, badConn("info")
	}
	plain = map[string]string{}
	for k, v := range in.Secrets {
		if !secretNames[k] || !checkSecret(v) {
			return "", nil, nil, badConn("secret")
		}
		plain[k] = v
	}
	if c.SSH != nil {
		f, err := c.SSH.check()
		if err != nil {
			return "", nil, nil, err
		}
		ssh = &f
		if c.SSH.Privatekey != "" {
			if !checkSecret(c.SSH.Privatekey) {
				return "", nil, nil, badConn("secret")
			}
			plain["sshPrivatekey"] = c.SSH.Privatekey
		}
	}
	// A key is kept as its content, never as the path of a file.
	if k := plain["sshPrivatekey"]; k != "" && !strings.Contains(k, "-----BEGIN ") {
		return "", nil, nil, badConn("secret")
	}
	return folder, ssh, plain, nil
}

// addStaged resolves the references of a connection into credentials to
// encrypt. A key needs a tunnel to belong to, and is not accepted next to a key
// typed as text.
func (s *connectionStore) addStaged(window string, c *connectionIn, hasTunnel bool, plain map[string]string) error {
	if c.Files == nil {
		return nil
	}
	if s.stage == nil {
		return ErrStagedFile
	}
	content, err := s.stage.resolve(window, c.Files)
	if err != nil {
		return err
	}
	for kind, v := range content.byKind {
		name := secretOfKind[kind]
		if kind == stageSSHKey && (!hasTunnel || plain[name] != "") {
			return badConn("ssh")
		}
		plain[name] = v
	}
	return nil
}

// clearedSecrets maps kinds of file to forget to the credentials' names.
func clearedSecrets(kinds []string) ([]string, error) {
	if len(kinds) > len(secretOfKind) {
		return nil, badConn("files")
	}
	out := make([]string, 0, len(kinds))
	for _, k := range kinds {
		name, ok := secretOfKind[k]
		if !ok {
			return nil, badConn("files")
		}
		out = append(out, name)
	}
	return out, nil
}

// tlsComplete says whether the TLS credentials are a CA alone or a client
// certificate with its key.
func tlsComplete(m map[string]string) bool {
	return (m["tlsCert"] != "") == (m["tlsKey"] != "")
}

// ---- storage ----

// entries of a workspace's connections.json are kept as they are on disk, so
// that what this layer does not know survives.
func (s *connectionStore) loadEntries(ctx context.Context, loc wsLoc) ([]entry, error) {
	txt, err := s.fs.ReadText(ctx, loc.root, loc.join(connectionsFile))
	if errors.Is(err, files.ErrNotFound) {
		return nil, nil
	}
	if err != nil || len(txt) > maxConnectionsFile {
		return nil, ErrConnectionStore
	}
	if strings.TrimSpace(txt) == "" {
		return nil, nil
	}
	var list []entry
	if err := json.Unmarshal([]byte(txt), &list); err != nil {
		return nil, ErrConnectionStore
	}
	for _, e := range list {
		if e == nil {
			return nil, ErrConnectionStore
		}
	}
	return list, nil
}

func (s *connectionStore) saveEntries(ctx context.Context, loc wsLoc, list []entry) error {
	if list == nil {
		list = []entry{}
	}
	return s.writeJSON(ctx, loc, connectionsFile, list)
}

func (s *connectionStore) writeJSON(ctx context.Context, loc wsLoc, rel string, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "    ")
	if err := enc.Encode(v); err != nil {
		return ErrConnectionStore
	}
	if err := s.fs.WriteText(ctx, loc.root, loc.join(rel), buf.String()); err != nil {
		return ErrConnectionStore
	}
	return nil
}

// workspaceLoc finds where a workspace's folder is: in the default location
// or in the root of a folder the user chose.
func (s *connectionStore) workspaceLoc(ctx context.Context, id string) (wsLoc, error) {
	if err := checkID(id); err != nil {
		return wsLoc{}, badConn("workspace")
	}
	list, err := s.ws.load(ctx)
	if err != nil {
		return wsLoc{}, ErrConnectionStore
	}
	i := find(list, id)
	if i < 0 {
		return wsLoc{}, ErrWorkspaceNotFound
	}
	loc, err := list[i].locate()
	if err != nil {
		return wsLoc{}, ErrConnectionStore
	}
	return loc, nil
}

func findEntry(list []entry, folder string) int {
	for i, e := range list {
		if same(e.str("folder"), folder) {
			return i
		}
	}
	return -1
}

// readObject reads a JSON object file into a map that keeps what is in it.
func (s *connectionStore) readObject(ctx context.Context, loc wsLoc, rel string) (map[string]json.RawMessage, error) {
	txt, err := s.fs.ReadText(ctx, loc.root, loc.join(rel))
	if err != nil || len(txt) > maxConnectionFile {
		return nil, ErrConnectionStore
	}
	m := map[string]json.RawMessage{}
	if strings.TrimSpace(txt) == "" {
		return m, nil
	}
	if err := json.Unmarshal([]byte(txt), &m); err != nil || m == nil {
		return nil, ErrConnectionStore
	}
	return m, nil
}

func rawString(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// takeCredentials removes every credential from m and returns it. keys maps the
// names of this file to credentials; a "secrets" object is taken whole.
func takeCredentials(m map[string]json.RawMessage, keys map[string]string) (found map[string]string, changed bool) {
	found = map[string]string{}
	take := func(name string, raw json.RawMessage) {
		if v, ok := rawString(raw); ok && v != "" && secretNameRe.MatchString(name) {
			found[name] = v
		}
	}
	for k, raw := range m {
		switch {
		case k == "secrets":
			var nested map[string]json.RawMessage
			if json.Unmarshal(raw, &nested) == nil {
				for nk, nv := range nested {
					take(nk, nv)
				}
			}
		case keys[k] != "":
			take(keys[k], raw)
		case secretNames[k]:
			take(k, raw)
		default:
			continue
		}
		delete(m, k)
		changed = true
	}
	return found, changed
}

var entryKeys = map[string]string{"token": "vaultToken"}

// ---- secrets ----

func (s *connectionStore) encrypt(ctx context.Context, v string) (string, error) {
	out, err := s.enc.Encrypt(ctx, v)
	switch {
	case err == nil && crypto.LooksEncrypted(out):
		return out, nil
	case errors.Is(err, crypto.ErrTooLarge):
		return "", badConn("secret")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "", err
	}
	return "", ErrConnectionSecrets
}

// encryptAll encrypts credentials as typed. Whatever their shape, they are
// taken as plain: the page never sends a ciphertext.
func (s *connectionStore) encryptAll(ctx context.Context, plain map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(plain))
	for k, v := range plain {
		c, err := s.encrypt(ctx, v)
		if err != nil {
			return nil, err
		}
		out[k] = c
	}
	return out, nil
}

// storedSecrets returns the credentials kept for a connection: those in the
// keychain and those in the secrets file of its folder. ok is false when
// either is there but cannot be read as a set of credentials: nothing is then
// touched.
func (s *connectionStore) storedSecrets(ctx context.Context, base wsLoc, id string) (m map[string]string, ok bool) {
	m = map[string]string{}
	raw, err := s.kc.Get(ctx, keychain.SlotClusterSecrets, id)
	switch {
	case errors.Is(err, keychain.ErrNotFound):
	case err != nil:
		return map[string]string{}, false
	default:
		if !secretsInto(m, raw, nil) {
			return map[string]string{}, false
		}
	}
	txt, err := s.fs.ReadText(ctx, base.root, base.join(connSecretsFile))
	switch {
	case errors.Is(err, files.ErrNotFound):
	case err != nil || len(txt) > maxConnectionFile:
		return map[string]string{}, false
	default:
		// The file holds ciphertexts of the file kinds only. A copy of the same
		// name in the keychain, from before they moved out of it, is replaced.
		if !secretsInto(m, txt, func(k, v string) bool { return fileSecrets[k] && crypto.LooksEncrypted(v) }) {
			return map[string]string{}, false
		}
	}
	return m, true
}

// secretsInto adds the credentials of a JSON object to m; keep, when given,
// says which ones count.
func secretsInto(m map[string]string, raw string, keep func(k, v string) bool) bool {
	var all map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &all) != nil {
		return false
	}
	for k, v := range all {
		if s, isStr := rawString(v); isStr && s != "" && secretNameRe.MatchString(k) && (keep == nil || keep(k, s)) {
			m[k] = s
		}
	}
	return true
}

// putSecrets keeps a connection's credentials: the file kinds in its folder,
// the others in the keychain. An empty side is removed.
func (s *connectionStore) putSecrets(ctx context.Context, base wsLoc, id string, m map[string]string) error {
	inFile, inKeychain := map[string]string{}, map[string]string{}
	for k, v := range m {
		if fileSecrets[k] {
			inFile[k] = v
		} else {
			inKeychain[k] = v
		}
	}
	if len(inKeychain) == 0 {
		if err := s.kc.Delete(ctx, keychain.SlotClusterSecrets, id); err != nil && !errors.Is(err, keychain.ErrNotFound) {
			return ErrConnectionSecrets
		}
	} else {
		b, err := json.Marshal(inKeychain)
		if err != nil {
			return ErrConnectionSecrets
		}
		if err := s.kc.Set(ctx, keychain.SlotClusterSecrets, id, string(b)); err != nil {
			if errors.Is(err, keychain.ErrTooLarge) {
				return badConn("secret")
			}
			return ErrConnectionSecrets
		}
	}
	if len(inFile) > 0 {
		if err := s.writeJSON(ctx, base, connSecretsFile, inFile); err != nil {
			return ErrConnectionSecrets
		}
	} else if err := s.fs.RemoveTree(ctx, base.root, base.join(connSecretsFile)); err != nil && !errors.Is(err, files.ErrNotFound) {
		return ErrConnectionSecrets
	}
	return nil
}

// reconcile returns the ciphertexts of a connection. Credentials found in
// files and values in the keychain that are not ciphertexts are
// encrypted and stored. persisted is false when that could not be done; the
// caller then leaves the files as they are. A value that could not be
// encrypted is not in the answer.
func (s *connectionStore) reconcile(ctx context.Context, base wsLoc, id string, stray map[string]string) (view map[string]string, persisted bool) {
	stored, ok := s.storedSecrets(ctx, base, id)
	view = map[string]string{}
	for k, v := range stored {
		if crypto.LooksEncrypted(v) {
			view[k] = v
		}
	}
	if !ok {
		return view, false
	}
	merged := map[string]string{}
	changed := false
	for k, v := range stored {
		if crypto.LooksEncrypted(v) {
			merged[k] = v
			continue
		}
		c, err := s.encrypt(ctx, v)
		if err != nil {
			return view, false // the value stays where it is
		}
		merged[k] = c
		changed = true
	}
	// A credential already kept wins over one found in a file.
	for k, v := range stray {
		if _, has := merged[k]; has {
			continue
		}
		c := v
		if !crypto.LooksEncrypted(v) {
			var err error
			if c, err = s.encrypt(ctx, v); err != nil {
				return view, false
			}
		}
		merged[k] = c
		changed = true
	}
	if changed {
		if err := s.putSecrets(ctx, base, id, merged); err != nil {
			return view, false
		}
	}
	return merged, true
}

// ---- list ----

func (s *connectionStore) list(ctx context.Context, p listConnections) ([]connectionView, error) {
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := s.workspaceLoc(ctx, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	entries, err := s.loadEntries(ctx, loc)
	if err != nil {
		// Electron took a connections file it could not parse as empty.
		return []connectionView{}, nil
	}
	out := make([]connectionView, 0, len(entries))
	listChanged := false
	for i, e := range entries {
		if len(out) >= maxConnections {
			break
		}
		v, entryCleaned, ok := s.view(ctx, loc, e)
		if !ok {
			continue
		}
		if entryCleaned {
			entries[i] = e
			listChanged = true
		}
		out = append(out, v)
	}
	if listChanged {
		_ = s.saveEntries(ctx, loc, entries) // the cleaned entries are written once; a failure leaves the file as it was
	}
	return out, nil
}

// view builds the answer for one connection and reconciles its credentials.
// cleaned is true when the entry (a map shared with the caller) lost a
// credential. ok is false for a connection that cannot be shown.
func (s *connectionStore) view(ctx context.Context, loc wsLoc, e entry) (v connectionView, cleaned, ok bool) {
	folder, name := e.str("folder"), e.str("name")
	if checkConnFolder(folder) != nil || !plainText(name, maxWorkspaceName) || strings.TrimSpace(name) == "" {
		return v, false, false
	}
	base := loc.sub(folder)
	info, err := s.readObject(ctx, base, connInfoFile)
	if err != nil {
		return v, false, false
	}
	var id string
	if raw, has := info["id"]; has {
		id, _ = rawString(raw)
	}
	if !connectionIDRe.MatchString(id) {
		return v, false, false
	}
	var scb bool
	if raw, has := e["scb"]; has {
		_ = json.Unmarshal(raw, &scb)
	}
	v = connectionView{Name: name, Folder: folder, SCB: scb}

	// Credentials found in the files, taken out in memory first.
	stray := map[string]string{}
	merge := func(m map[string]string) {
		for k, val := range m {
			if _, has := stray[k]; !has {
				stray[k] = val
			}
		}
	}
	ec := make(map[string]json.RawMessage, len(e))
	for k, raw := range e {
		ec[k] = raw
	}
	f1, entryDirty := takeCredentials(ec, entryKeys)
	merge(f1)
	f2, infoDirty := takeCredentials(info, nil)
	merge(f2)

	var sshObj map[string]json.RawMessage
	sshDirty := false
	if !scb {
		if txt, err := s.fs.ReadText(ctx, base.root, base.join(connSSHFile)); err == nil && len(txt) <= maxConnectionFile {
			if json.Unmarshal([]byte(txt), &sshObj) == nil && sshObj != nil {
				var f3 map[string]string
				f3, sshDirty = takeCredentials(sshObj, tunnelFileKeys)
				merge(f3)
			}
		}
		if txt, err := s.fs.ReadText(ctx, base.root, base.join(connCQLSHRCFile)); err == nil && len(txt) <= maxCQLSHRC {
			v.CQLSHRC = txt
		}
	}

	secrets, persisted := s.reconcile(ctx, base, id, stray)
	if persisted {
		if infoDirty && s.writeJSON(ctx, base, connInfoFile, info) != nil {
			persisted = false
		}
		if sshDirty && s.writeJSON(ctx, base, connSSHFile, sshObj) != nil {
			persisted = false
		}
	}
	if entryDirty && persisted {
		for k := range e { // the caller writes the list once, with the entries cleaned
			if _, keep := ec[k]; !keep {
				delete(e, k)
			}
		}
		cleaned = true
	}
	if len(secrets) > 0 {
		v.Info.Secrets = secrets
	}
	v.Info.ID = id
	s.fillInfo(&v, info)
	if sshObj != nil && !scb {
		v.SSH = sshView(sshObj)
	}
	return v, cleaned, true
}

// fillInfo copies the fields of info.json the page uses, dropping any that
// would not be safe in its markup.
func (s *connectionStore) fillInfo(v *connectionView, info map[string]json.RawMessage) {
	if raw, ok := info["datacenter"]; ok {
		if dc, ok := rawString(raw); ok && plainText(dc, maxFieldLen) {
			v.Info.Datacenter = dc
		}
	}
	if raw, ok := info["secureConnectionBundlePath"]; ok {
		if p, ok := rawString(raw); ok && plainText(p, 4096) {
			// Only the file's name goes to the page.
			v.Info.SecureConnectionBundlePath = baseName(p)
		}
	}
	var ax axonOpsInfo
	if raw, ok := info["axonOpsIntegration"]; ok && json.Unmarshal(raw, &ax) == nil && ax.valid() {
		v.Info.AxonOpsIntegration = &ax
	}
	var vl vaultInfo
	if raw, ok := info["vault"]; ok && json.Unmarshal(raw, &vl) == nil && vl.valid() {
		v.Info.Vault = &vl
	}
	var cr credentialsInfo
	if raw, ok := info["credentials"]; ok && json.Unmarshal(raw, &cr) == nil && (cr.Auth || cr.SSH) {
		v.Info.Credentials = &cr
	}
}

// sshView keeps the four fields the page uses, as text.
func sshView(m map[string]json.RawMessage) *sshFile {
	var f sshFile
	for k, dst := range map[string]*string{"host": &f.Host, "port": &f.Port, "dstAddr": &f.DstAddr, "dstPort": &f.DstPort} {
		raw, ok := m[k]
		if !ok {
			continue
		}
		var t flexText
		if t.UnmarshalJSON(raw) != nil {
			continue
		}
		*dst = string(t)
	}
	if !hostText(f.Host) || !hostText(f.DstAddr) || !portRe.MatchString(f.Port) || !portRe.MatchString(f.DstPort) {
		return nil
	}
	return &f
}

// ---- save ----

func infoJSON(in *infoIn) map[string]any {
	m := map[string]any{"id": in.ID, "datacenter": in.Datacenter}
	if in.AxonOpsIntegration != nil {
		m["axonOpsIntegration"] = in.AxonOpsIntegration
	}
	if in.Vault != nil {
		m["vault"] = in.Vault
	}
	if in.Credentials != nil && (in.Credentials.Auth || in.Credentials.SSH) {
		m["credentials"] = in.Credentials
	}
	return m
}

func (s *connectionStore) writeFiles(ctx context.Context, base wsLoc, c *connectionIn, ssh *sshFile, keptTunnel *string) error {
	if err := s.fs.WriteText(ctx, base.root, base.join(connCQLSHRCFile), c.CQLSHRC); err != nil {
		return ErrConnectionStore
	}
	sshText := ""
	if keptTunnel != nil {
		sshText = *keptTunnel
	} else if ssh != nil {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "    ")
		if enc.Encode(ssh) != nil {
			return ErrConnectionStore
		}
		sshText = buf.String()
	}
	if err := s.fs.WriteText(ctx, base.root, base.join(connSSHFile), sshText); err != nil {
		return ErrConnectionStore
	}
	return s.writeJSON(ctx, base, connInfoFile, infoJSON(&c.Info))
}

func (s *connectionStore) save(ctx context.Context, window string, p saveConnection) (savedConnection, error) {
	c := p.Connection
	folder, ssh, plain, err := checkIn(&c)
	if err != nil {
		return savedConnection{}, err
	}
	if _, err := clearedSecrets(c.ClearFiles); err != nil {
		return savedConnection{}, err
	}
	if err := s.addStaged(window, &c, ssh != nil, plain); err != nil {
		return savedConnection{}, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := s.workspaceLoc(ctx, p.WorkspaceID)
	if err != nil {
		return savedConnection{}, err
	}
	list, err := s.loadEntries(ctx, loc)
	if err != nil {
		return savedConnection{}, err
	}
	if len(list) >= maxConnections {
		return savedConnection{}, badConn("too many connections")
	}
	if findEntry(list, folder) >= 0 {
		return savedConnection{}, ErrConnectionDuplicate
	}
	if taken, err := s.idTaken(ctx, loc, list, c.Info.ID, ""); err != nil {
		return savedConnection{}, err
	} else if taken {
		return savedConnection{}, ErrConnectionDuplicate
	}
	base := loc.sub(folder)
	if exists, err := s.fs.Exists(ctx, base.root, base.dir); err != nil {
		return savedConnection{}, ErrConnectionStore
	} else if exists {
		return savedConnection{}, ErrConnectionDuplicate
	}

	// Credentials are encrypted before anything is written.
	secrets, err := s.encryptAll(ctx, plain)
	if err != nil {
		return savedConnection{}, err
	}
	dropSecrets(secrets, c.Info.Credentials, c.Info.Vault != nil, ssh != nil)
	if !tlsComplete(secrets) {
		return savedConnection{}, badConn("tls")
	}

	for _, sub := range []string{"", "/logs", "/config", "/snapshots"} {
		if err := s.fs.Mkdir(ctx, base.root, base.dir+sub); err != nil {
			s.undoFolder(ctx, base)
			return savedConnection{}, ErrConnectionStore
		}
	}
	if err := s.writeFiles(ctx, base, &c, ssh, nil); err != nil {
		s.undoFolder(ctx, base)
		return savedConnection{}, err
	}
	if len(secrets) > 0 {
		if err := s.putSecrets(ctx, base, c.Info.ID, secrets); err != nil {
			s.undoFolder(ctx, base)
			return savedConnection{}, err
		}
	}
	e := entry{}
	e.setStr("name", c.Name)
	e.setStr("folder", folder)
	if err := s.saveEntries(ctx, loc, append(list, e)); err != nil {
		s.undoFolder(ctx, base)
		_ = s.putSecrets(context.WithoutCancel(ctx), base, c.Info.ID, nil)
		return savedConnection{}, err
	}
	s.stage.dropRefs(window, c.Files)
	return savedConnection{Secrets: secrets}, nil
}

func (s *connectionStore) undoFolder(ctx context.Context, base wsLoc) {
	_ = s.fs.RemoveTree(context.WithoutCancel(ctx), base.root, base.dir)
}

// dropSecrets removes the credentials the user chose to be asked for next
// time, and those of the credentials source that is not in use.
func dropSecrets(m map[string]string, cr *credentialsInfo, vault, tunnel bool) {
	if cr != nil && cr.Auth {
		for _, k := range authSecrets {
			delete(m, k)
		}
	}
	if (cr != nil && cr.SSH) || !tunnel {
		for _, k := range sshSecrets {
			delete(m, k)
		}
	}
	if !tunnel {
		delete(m, "sshPrivatekey")
	}
	if vault {
		delete(m, "username")
		delete(m, "password")
	} else {
		delete(m, "vaultToken")
		delete(m, "vaultCACert")
	}
}

// idTaken says whether another connection of the workspace has the ID.
func (s *connectionStore) idTaken(ctx context.Context, loc wsLoc, list []entry, id, exceptFolder string) (bool, error) {
	for _, e := range list {
		f := e.str("folder")
		if exceptFolder != "" && same(f, exceptFolder) {
			continue
		}
		if checkConnFolder(f) != nil {
			continue
		}
		info, err := s.readObject(ctx, loc.sub(f), connInfoFile)
		if err != nil {
			continue
		}
		if raw, ok := info["id"]; ok {
			if other, _ := rawString(raw); other == id {
				return true, nil
			}
		}
	}
	return false, nil
}

// ---- update ----

func (s *connectionStore) update(ctx context.Context, window string, p updateConnection) (savedConnection, error) {
	c := p.Connection
	if err := checkConnFolder(p.Folder); err != nil {
		return savedConnection{}, err
	}
	folder, ssh, plain, err := checkIn(&c)
	if err != nil {
		return savedConnection{}, err
	}
	if err := s.addStaged(window, &c, ssh != nil || p.KeepTunnel, plain); err != nil {
		return savedConnection{}, err
	}
	cleared, err := clearedSecrets(c.ClearFiles)
	if err != nil {
		return savedConnection{}, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := s.workspaceLoc(ctx, p.WorkspaceID)
	if err != nil {
		return savedConnection{}, err
	}
	list, err := s.loadEntries(ctx, loc)
	if err != nil {
		return savedConnection{}, err
	}
	var keptTunnel *string
	i := findEntry(list, p.Folder)
	if i < 0 {
		return savedConnection{}, ErrConnectionNotFound
	}
	old := list[i].str("folder")
	if checkConnFolder(old) != nil {
		return savedConnection{}, ErrConnectionStore
	}
	info, err := s.readObject(ctx, loc.sub(old), connInfoFile)
	if err != nil {
		return savedConnection{}, ErrConnectionStore
	}
	if cur, _ := rawString(info["id"]); cur != c.Info.ID {
		return savedConnection{}, badConn("id")
	}
	if old != folder {
		for j, e := range list {
			if j != i && same(e.str("folder"), folder) {
				return savedConnection{}, ErrConnectionDuplicate
			}
		}
	}

	// Credentials: the ones sent replace those of the same name, the others
	// stay, and the ones the user chose not to keep are dropped. What is kept
	// is first brought to ciphertexts, and nothing is changed if that fails.
	newSecrets, err := s.encryptAll(ctx, plain)
	if err != nil {
		return savedConnection{}, err
	}
	merged, persisted := s.reconcile(ctx, loc.sub(old), c.Info.ID, nil)
	if !persisted {
		return savedConnection{}, ErrConnectionSecrets
	}
	for _, name := range cleared {
		if _, replaced := newSecrets[name]; !replaced {
			delete(merged, name)
		}
	}
	for k, v := range newSecrets {
		merged[k] = v
	}
	// A page that could not read the tunnel back sends none; the tunnel stays.
	keepTunnel := ssh == nil && p.KeepTunnel
	if keepTunnel {
		txt, err := s.fs.ReadText(ctx, loc.root, loc.sub(old).join(connSSHFile))
		if err != nil || len(txt) > maxConnectionFile {
			return savedConnection{}, ErrConnectionStore
		}
		keptTunnel = &txt
	}
	dropSecrets(merged, c.Info.Credentials, c.Info.Vault != nil, ssh != nil || keepTunnel)
	if !tlsComplete(merged) {
		return savedConnection{}, badConn("tls")
	}

	if old != folder {
		if err := s.fs.Rename(ctx, loc.root, loc.dir+"/"+old, loc.dir+"/"+folder); err != nil {
			if errors.Is(err, files.ErrExists) {
				return savedConnection{}, ErrConnectionDuplicate
			}
			return savedConnection{}, ErrConnectionStore
		}
	}
	undoRename := func() {
		if old != folder {
			_ = s.fs.Rename(context.WithoutCancel(ctx), loc.root, loc.dir+"/"+folder, loc.dir+"/"+old)
		}
	}
	base := loc.sub(folder)
	if err := s.writeFiles(ctx, base, &c, ssh, keptTunnel); err != nil {
		undoRename()
		return savedConnection{}, err
	}
	if err := s.putSecrets(ctx, base, c.Info.ID, merged); err != nil {
		undoRename()
		return savedConnection{}, err
	}
	list[i].setStr("name", c.Name)
	list[i].setStr("folder", folder)
	if err := s.saveEntries(ctx, loc, list); err != nil {
		undoRename()
		return savedConnection{}, err
	}
	s.stage.dropRefs(window, c.Files)
	return savedConnection{Secrets: merged}, nil
}

// ---- delete and accessible ----

func (s *connectionStore) remove(ctx context.Context, p deleteConnection) (bool, error) {
	if err := checkConnFolder(p.Folder); err != nil {
		return false, err
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := s.workspaceLoc(ctx, p.WorkspaceID)
	if err != nil {
		return false, err
	}
	list, err := s.loadEntries(ctx, loc)
	if err != nil {
		return false, err
	}
	i := findEntry(list, p.Folder)
	if i < 0 {
		return false, ErrConnectionNotFound
	}
	folder := list[i].str("folder")
	if checkConnFolder(folder) != nil {
		return false, ErrConnectionStore
	}
	var id string
	if info, err := s.readObject(ctx, loc.sub(folder), connInfoFile); err == nil {
		id, _ = rawString(info["id"])
	}
	if !p.KeepFiles {
		if err := s.fs.RemoveTree(ctx, loc.root, loc.dir+"/"+folder); err != nil && !errors.Is(err, files.ErrNotFound) {
			return false, ErrConnectionStore
		}
	}
	rest := append(append([]entry{}, list[:i]...), list[i+1:]...)
	if err := s.saveEntries(ctx, loc, rest); err != nil {
		return false, err
	}
	if connectionIDRe.MatchString(id) {
		_ = s.putSecrets(ctx, loc.sub(folder), id, nil)
	}
	return true, nil
}

// accessible says whether the connection's folder can still be read. The page
// asks every few seconds to mark a connection whose folder has gone away.
func (s *connectionStore) accessible(ctx context.Context, p connectionRef) (bool, error) {
	if checkConnFolder(p.Folder) != nil {
		return false, badConn("folder")
	}
	dataMu.Lock()
	defer dataMu.Unlock()
	loc, err := s.workspaceLoc(ctx, p.WorkspaceID)
	if err != nil {
		return false, nil
	}
	list, err := s.loadEntries(ctx, loc)
	if err != nil {
		return false, nil
	}
	i := findEntry(list, p.Folder)
	if i < 0 {
		return false, nil
	}
	ok, err := s.fs.Exists(ctx, loc.root, loc.dir+"/"+list[i].str("folder"))
	return err == nil && ok, nil
}

// baseName is the last component of a path written with / or \.
func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}
