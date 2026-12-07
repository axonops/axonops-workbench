package sshtunnel

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// HostKeyStore remembers the host keys servers presented. addr is
// "host:port", host lower-cased.
type HostKeyStore interface {
	// Known returns the stored keys of addr; none if it was never seen. It
	// fails when the store cannot say for sure, so a damaged record for addr
	// refuses the connection instead of making the host look new.
	Known(addr string) ([]ssh.PublicKey, error)
	// Trust stores key for addr.
	Trust(addr string, key ssh.PublicKey) error
}

// Caps on the known-hosts file.
const (
	maxKnownEntries = 4096
	maxKnownBytes   = 4 << 20
)

// MemoryHostKeys is a HostKeyStore that lives as long as the process.
type MemoryHostKeys struct {
	mu sync.Mutex
	m  map[string][]ssh.PublicKey
}

// NewMemoryHostKeys returns an empty in-memory store.
func NewMemoryHostKeys() *MemoryHostKeys {
	return &MemoryHostKeys{m: make(map[string][]ssh.PublicKey)}
}

// Known implements HostKeyStore.
func (s *MemoryHostKeys) Known(addr string) ([]ssh.PublicKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ssh.PublicKey(nil), s.m[addr]...), nil
}

// Trust implements HostKeyStore.
func (s *MemoryHostKeys) Trust(addr string, key ssh.PublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[addr] = append(s.m[addr], key)
	return nil
}

// FileHostKeys keeps trusted keys in a text file, one "addr type base64" line
// per key. A line that cannot be parsed is never trusted and never dropped:
// connecting to the host it names fails with ErrHostKeyStore until the line is
// fixed or removed by hand. The file is created 0600 in a 0700 folder and replaced atomically.
// It must live outside every files root.
type FileHostKeys struct {
	path string
	mu   sync.Mutex
}

// NewFileHostKeys returns a store backed by the file at path.
func NewFileHostKeys(path string) *FileHostKeys { return &FileHostKeys{path: path} }

// errKnownFull marks a Trust refused by the entry cap. It is joined to
// ErrHostKeyStore so callers keep one sentinel but can log the cause.
var errKnownFull = errors.New("sshtunnel: known hosts file is full")

// knownLine is one record of the file. A damaged line whose first field is a
// host pattern is kept as a tombstone (key nil): it still blocks that host
// and is written back as it was.
type knownLine struct {
	pattern string
	key     ssh.PublicKey
	raw     string
}

func (l knownLine) damaged() bool { return l.key == nil }

// names reports whether the line is about addr. A damaged line may be a
// comma-separated host list.
func (l knownLine) names(addr string) bool {
	if l.pattern == addr {
		return true
	}
	if !l.damaged() || !strings.Contains(l.pattern, ",") {
		return false
	}
	for _, p := range strings.Split(l.pattern, ",") {
		if p == addr {
			return true
		}
	}
	return false
}

func parseKnown(line string) (ssh.PublicKey, bool) {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return nil, false
	}
	blob, err := base64.StdEncoding.DecodeString(fields[2])
	if err != nil {
		return nil, false
	}
	key, err := ssh.ParsePublicKey(blob)
	if err != nil || key.Type() != fields[1] {
		return nil, false
	}
	return key, true
}

func (s *FileHostKeys) load() ([]knownLine, error) {
	f, err := os.Open(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxKnownBytes {
		return nil, errors.New("sshtunnel: unusable known hosts file")
	}
	var out []knownLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 64*1024)
	for sc.Scan() {
		raw := sc.Text()
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pattern := strings.Fields(line)[0]
		if key, ok := parseKnown(line); ok {
			out = append(out, knownLine{pattern: pattern, key: key, raw: line})
			continue
		}
		out = append(out, knownLine{pattern: pattern, raw: raw}) // tombstone
	}
	return out, sc.Err()
}

// Known implements HostKeyStore.
func (s *FileHostKeys) Known(addr string) ([]ssh.PublicKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines, err := s.load()
	if err != nil {
		return nil, err
	}
	var keys []ssh.PublicKey
	for _, l := range lines {
		if !l.names(addr) {
			continue
		}
		if l.damaged() {
			return nil, ErrHostKeyStore // fail closed, never re-pin over it
		}
		keys = append(keys, l.key)
	}
	return keys, nil
}

// Trust implements HostKeyStore.
func (s *FileHostKeys) Trust(addr string, key ssh.PublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	lines, err := s.load()
	if err != nil {
		return err
	}
	for _, l := range lines {
		if l.damaged() && l.names(addr) {
			return ErrHostKeyStore
		}
	}
	if len(lines) >= maxKnownEntries {
		return fmt.Errorf("%w: %w", ErrHostKeyStore, errKnownFull)
	}
	var buf bytes.Buffer
	for _, l := range lines {
		buf.WriteString(l.raw + "\n")
	}
	fmt.Fprintf(&buf, "%s %s %s\n", addr, key.Type(), base64.StdEncoding.EncodeToString(key.Marshal()))
	return writeAtomic(s.path, buf.Bytes())
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".known-hosts-*")
	if err != nil {
		return err
	}
	name := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(name)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// algorithmsFor lists the host key algorithms to offer when keys are already
// stored, so a server with several host keys presents the one we know instead
// of one we have never seen.
func algorithmsFor(keys []ssh.PublicKey) []string {
	var algs []string
	seen := map[string]bool{}
	add := func(a ...string) {
		for _, x := range a {
			if !seen[x] {
				seen[x] = true
				algs = append(algs, x)
			}
		}
	}
	for _, k := range keys {
		switch k.Type() {
		case ssh.KeyAlgoRSA:
			// ssh-rsa with SHA-1 is not offered; servers need rsa-sha2-*.
			add(ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
		default:
			add(k.Type())
		}
	}
	return algs
}
