// Package legacyfile reads the key and certificate files that an earlier
// version of the application saved as paths.
//
// A path is read only when it is absolute and plain (no "..", no NUL, at most
// 4096 bytes), is not inside a protected folder, names a regular file that is
// not a link, is at most MaxBytes (MaxCertBytes for certificates), and holds PEM text of the expected kind. A
// private key file must also belong to the current user. Errors say what kind
// of problem it was and never include the path or the content.
package legacyfile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

// Errors a read can end with.
var (
	// ErrNotFound means the file is gone.
	ErrNotFound = errors.New("legacyfile: file not found")
	// ErrRefused means the path or the file is not one that may be read.
	ErrRefused = errors.New("legacyfile: file refused")
	// ErrTooLarge means the file is bigger than the limit.
	ErrTooLarge = errors.New("legacyfile: file too large")
	// ErrNotPEM means the file is not PEM text of the expected kind.
	ErrNotPEM = errors.New("legacyfile: not a PEM file of the expected kind")
	// ErrUnreadable means the file exists but could not be read.
	ErrUnreadable = errors.New("legacyfile: file unreadable")
)

// Kind says what a file must hold.
type Kind int

const (
	// PrivateKey is a PEM private key, plain or encrypted.
	PrivateKey Kind = iota + 1
	// Certificate is a PEM certificate or a bundle of them.
	Certificate
)

const (
	// MaxBytes is the most a private key file may hold.
	MaxBytes = 64 << 10
	// MaxCertBytes is the most a certificate file may hold: a bundle of CAs.
	MaxCertBytes = 1 << 20
	maxPath      = 4096
)

// Reader reads legacy files. The zero value is not usable; use New.
type Reader struct {
	protected func() []string
	goos      string
}

// Option configures a Reader.
type Option func(*Reader)

// WithProtected names the folders no file may be read from, such as the
// application's own data folders. The function is called on every read.
func WithProtected(f func() []string) Option { return func(r *Reader) { r.protected = f } }

// New returns a Reader.
func New(opts ...Option) *Reader {
	r := &Reader{goos: runtime.GOOS}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Read returns the text of the file at path, which must hold what kind says.
// Neither the path nor the content is part of an error.
func (r *Reader) Read(path string, kind Kind) (string, error) {
	real, err := r.check(path)
	if err != nil {
		return "", err
	}
	data, err := readRegular(real, kind)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) || !looksLike(string(data), kind) {
		return "", ErrNotPEM
	}
	return string(data), nil
}

// looksLike checks the PEM header only; whoever uses the content parses it.
func looksLike(s string, kind Kind) bool {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "-----BEGIN ") {
		return false
	}
	switch kind {
	case PrivateKey:
		return strings.Contains(s, "PRIVATE KEY-----")
	case Certificate:
		return strings.Contains(s, "-----BEGIN CERTIFICATE-----") || strings.Contains(s, "-----BEGIN TRUSTED CERTIFICATE-----")
	}
	return false
}

// check applies the rules that need the path only, and returns the path with
// the links of its folders resolved.
func (r *Reader) check(path string) (string, error) {
	if path == "" || len(path) > maxPath || !utf8.ValidString(path) || strings.ContainsRune(path, 0) {
		return "", ErrRefused
	}
	if !filepath.IsAbs(path) {
		return "", ErrRefused
	}
	for _, part := range strings.FieldsFunc(path, func(c rune) bool { return c == '/' || c == '\\' }) {
		if part == ".." {
			return "", ErrRefused
		}
	}
	clean := filepath.Clean(path)
	if r.goos != "windows" && (hasPrefixDir(clean, "/proc") || hasPrefixDir(clean, "/sys") || hasPrefixDir(clean, "/dev")) {
		return "", ErrRefused
	}
	base := filepath.Base(clean)
	dir, err := filepath.EvalSymlinks(filepath.Dir(clean))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", ErrUnreadable
	}
	real := filepath.Join(dir, base)
	if r.protected != nil {
		for _, root := range r.protected() {
			if root == "" {
				continue
			}
			if rr, err := filepath.EvalSymlinks(root); err == nil {
				root = rr
			}
			if r.inside(root, real) || r.inside(root, clean) {
				return "", ErrRefused
			}
		}
	}
	return real, nil
}

func hasPrefixDir(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// inside reports whether p is root or below it.
func (r *Reader) inside(root, p string) bool {
	root, p = filepath.Clean(root), filepath.Clean(p)
	if r.goos == "windows" || r.goos == "darwin" {
		root, p = strings.ToLower(root), strings.ToLower(p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// readRegular opens a regular file without following a link in its last
// part, and reads up to the limit of its kind. A private key file must belong
// to the current user.
func readRegular(path string, kind Kind) ([]byte, error) {
	limit := int64(MaxBytes)
	if kind == Certificate {
		limit = MaxCertBytes
	}
	before, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, ErrUnreadable
	}
	if !before.Mode().IsRegular() {
		return nil, ErrRefused
	}
	f, err := openNoFollow(path)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, ErrNotFound
		case isLinkError(err):
			return nil, ErrRefused
		}
		return nil, ErrUnreadable
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, ErrUnreadable
	}
	// What was opened is what was checked.
	if !st.Mode().IsRegular() || !os.SameFile(before, st) || kind == PrivateKey && !ownedByUser(st) {
		return nil, ErrRefused
	}
	if st.Size() > limit {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, ErrUnreadable
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}
