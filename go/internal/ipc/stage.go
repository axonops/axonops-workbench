package ipc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// A file the user picks for a connection (an SSH private key, a TLS
// certificate or key) is used more than once: the dialog tests the connection,
// then saves it, and a grant can be redeemed only once. files:stage redeems the
// grant at once and keeps the content in memory under an opaque reference. The
// page holds the reference, never the content or a path, and hands it to
// connections:save, connections:update, pty:test-connection and pty:create,
// where Go resolves it. A reference belongs to the window that got it. It is
// dropped by files:unstage, by a successful save, and when it lapses (checked
// at each use of the stage); its bytes are cleared when it goes.
const (
	FilesStage   = "files:stage"
	FilesUnstage = "files:unstage"
)

var (
	// ErrStagedFile is returned when a picked file cannot be used for the
	// purpose it was staged for, or its reference is unknown or lapsed.
	ErrStagedFile = errors.New("ipc: file cannot be used")
	// ErrStageUnsupported is returned for a kind of file this build cannot use.
	ErrStageUnsupported = errors.New("ipc: file kind not supported")
)

// Kinds of staged file.
const (
	stageSSHKey = "sshKey"
	stageCA     = "tlsCA"
	stageCert   = "tlsCert"
	stageKey    = "tlsKey"
	// stageVaultCA is the CA certificate of the Vault or OpenBao server.
	stageVaultCA = "vaultCA"
	// stageSCB is a secure connection bundle. The CQL service cannot open
	// one, so the grant is not redeemed.
	stageSCB = "scb"
)

const (
	stageMaxBytes  = maxSecretLen
	stageTTL       = 30 * time.Minute
	stageMaxPerWin = 16
	stageMaxCall   = 4 << 10
)

// stageMarkers are what the content of each kind must contain.
var stageMarkers = map[string][]string{
	stageSSHKey:  {"PRIVATE KEY-----"},
	stageKey:     {"PRIVATE KEY-----"},
	stageCA:      {"-----BEGIN CERTIFICATE-----"},
	stageCert:    {"-----BEGIN CERTIFICATE-----"},
	stageVaultCA: {"-----BEGIN CERTIFICATE-----"},
}

// secretOfKind is the name of the credential a kind is kept as.
var secretOfKind = map[string]string{
	stageSSHKey: "sshPrivatekey", stageCA: "tlsCA", stageCert: "tlsCert", stageKey: "tlsKey", stageVaultCA: "vaultCACert",
}

type stageReader interface {
	ReadGrantBytes(ctx context.Context, token string) ([]byte, error)
}

type stagedFile struct {
	window  string
	kind    string
	data    []byte
	expires time.Time
}

type fileStage struct {
	rd  stageReader
	now func() time.Time

	mu   sync.Mutex
	refs map[string]*stagedFile
}

func newFileStage(rd stageReader) *fileStage {
	return &fileStage{rd: rd, now: time.Now, refs: map[string]*stagedFile{}}
}

func wipeBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// expire drops what lapsed. The caller holds s.mu.
func (s *fileStage) expire() {
	now := s.now()
	for r, f := range s.refs {
		if now.After(f.expires) {
			wipeBytes(f.data)
			delete(s.refs, r)
		}
	}
}

// count is how many references the window has. The caller holds s.mu.
func (s *fileStage) count(window string) int {
	n := 0
	for _, f := range s.refs {
		if f.window == window {
			n++
		}
	}
	return n
}

func validStaged(kind string, data []byte) bool {
	if len(data) == 0 || len(data) > stageMaxBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	for _, m := range stageMarkers[kind] {
		if !bytes.Contains(data, []byte(m)) {
			return false
		}
	}
	return true
}

// put redeems a grant into a staged file and returns its reference.
func (s *fileStage) put(ctx context.Context, window, kind, grant string) (string, error) {
	if kind == stageSCB {
		return "", ErrStageUnsupported
	}
	if _, ok := secretOfKind[kind]; !ok || grant == "" || len(grant) > 128 {
		return "", ErrBadPayload
	}
	if s == nil || s.rd == nil {
		return "", ErrStagedFile
	}
	s.mu.Lock()
	s.expire()
	full := s.count(window) >= stageMaxPerWin
	s.mu.Unlock()
	if full {
		return "", ErrStagedFile
	}
	data, err := s.rd.ReadGrantBytes(ctx, grant)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", cerr
		}
		if errors.Is(err, files.ErrGrant) {
			return "", ErrWorkspaceGrant
		}
		return "", ErrStagedFile
	}
	if !validStaged(kind, data) {
		wipeBytes(data)
		return "", ErrStagedFile
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		wipeBytes(data)
		return "", ErrStagedFile
	}
	ref := hex.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	if s.count(window) >= stageMaxPerWin {
		wipeBytes(data)
		return "", ErrStagedFile
	}
	s.refs[ref] = &stagedFile{window: window, kind: kind, data: data, expires: s.now().Add(stageTTL)}
	return ref, nil
}

// get returns the content of a staged file of the window and kind. The file
// stays staged, so the test and the save can both use it.
func (s *fileStage) get(window, kind, ref string) (string, error) {
	if s == nil || !isHandle(ref) {
		return "", ErrStagedFile
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire()
	f, ok := s.refs[ref]
	if !ok || f.window != window || f.kind != kind {
		return "", ErrStagedFile
	}
	return string(f.data), nil
}

func (s *fileStage) drop(window string, refs ...string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ref := range refs {
		if f, ok := s.refs[ref]; ok && f.window == window {
			wipeBytes(f.data)
			delete(s.refs, ref)
		}
	}
}

// stagedRefs are the references a call carries.
type stagedRefs struct {
	SSHKey  string `json:"sshKey,omitempty"`
	TLSCA   string `json:"tlsCA,omitempty"`
	TLSCert string `json:"tlsCert,omitempty"`
	TLSKey  string `json:"tlsKey,omitempty"`
	VaultCA string `json:"vaultCA,omitempty"`
}

func (r *stagedRefs) each(fn func(kind, ref string)) {
	if r == nil {
		return
	}
	for _, p := range [][2]string{{stageSSHKey, r.SSHKey}, {stageCA, r.TLSCA}, {stageCert, r.TLSCert}, {stageKey, r.TLSKey}, {stageVaultCA, r.VaultCA}} {
		if p[1] != "" {
			fn(p[0], p[1])
		}
	}
}

// stagedContent is what the references of a call stand for. It prints and
// encodes as a fixed text.
type stagedContent struct {
	byKind map[string]string
}

const redactedStaged = "stagedContent{redacted}"

func (stagedContent) String() string               { return redactedStaged }
func (stagedContent) GoString() string             { return redactedStaged }
func (stagedContent) MarshalJSON() ([]byte, error) { return []byte(`"[redacted]"`), nil }
func (stagedContent) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }

func (c stagedContent) of(kind string) string { return c.byKind[kind] }

// resolve returns the content behind every reference. One that is unknown,
// lapsed, of another window or of another kind fails the whole call.
func (s *fileStage) resolve(window string, r *stagedRefs) (stagedContent, error) {
	out := stagedContent{byKind: map[string]string{}}
	var err error
	r.each(func(kind, ref string) {
		if err != nil {
			return
		}
		var v string
		if v, err = s.get(window, kind, ref); err == nil {
			out.byKind[kind] = v
		}
	})
	if err != nil {
		return stagedContent{}, err
	}
	return out, nil
}

// dropRefs drops every reference a call carried.
func (s *fileStage) dropRefs(window string, r *stagedRefs) {
	r.each(func(_, ref string) { s.drop(window, ref) })
}

type stagePayload struct {
	Grant string `json:"grant"`
	Kind  string `json:"kind"`
}

type unstagePayload struct {
	Ref string `json:"ref"`
}

type stagedRef struct {
	Ref string `json:"ref"`
}

func init() { RegisterGroup("stage", stageGroup) }

func stageGroup(d *Deps) []Entry { return stageEntries(d.fileStage()) }

func stageEntries(st *fileStage) []Entry {
	stageSpec := Spec{
		Channel: FilesStage, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: stageMaxCall,
		Timeout: grantWriteTimeout, Targets: []string{"files.Service.ReadGrantBytes"},
		Note: "keeps a picked key or certificate file in memory under a reference; the page never gets its content or " +
			"path. Kinds: sshKey, tlsCA, tlsCert, tlsKey, vaultCA. A secure connection bundle (scb) is refused",
	}
	unstageSpec := Spec{
		Channel: FilesUnstage, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: stageMaxCall,
		Targets: []string{HostTarget + "stage"},
		Note:    "drops a staged file of the calling window",
	}
	return []Entry{
		Handle(stageSpec, func(ctx context.Context, c Call, p stagePayload) (Result, error) {
			ref, err := st.put(ctx, c.Window, p.Kind, p.Grant)
			if err != nil {
				return Result{}, err
			}
			return Result{Value: stagedRef{Ref: ref}}, nil
		}),
		Handle(unstageSpec, func(_ context.Context, c Call, p unstagePayload) (Result, error) {
			if isHandle(p.Ref) {
				st.drop(c.Window, p.Ref)
			}
			return Result{Value: true}, nil
		}),
	}
}

// fileStage returns the one stage of this registry's deps.
func (d *Deps) fileStage() *fileStage {
	d.stageMu.Lock()
	defer d.stageMu.Unlock()
	if d.stage == nil {
		var rd stageReader
		if d.Files != nil {
			rd = d.Files
		}
		d.stage = newFileStage(rd)
	}
	return d.stage
}
