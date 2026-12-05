package transform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// GrantReader redeems a single-use open-file grant. files.Manager implements it.
type GrantReader interface {
	ReadGrantLimit(ctx context.Context, token string, limit int64) ([]byte, error)
}

// FileStore reads and writes files in a named root. files.Manager implements it.
type FileStore interface {
	ReadFile(ctx context.Context, root, rel string) ([]byte, error)
	WriteFile(ctx context.Context, root, rel string, data []byte) error
}

// Sealer encrypts and compresses text into a metadata blob and back.
// crypto.Manager implements it.
type Sealer interface {
	SealBlob(ctx context.Context, text string) (string, error)
	OpenBlob(ctx context.Context, blob string) (string, error)
}

// Limits bound what the calls can do. Zero fields take the defaults.
type Limits struct {
	// MaxConcurrent caps the calls running at once. Further calls wait for a
	// slot until their context is done.
	MaxConcurrent int
	// MaxTextBytes caps each text given to DetectDifferences. The Electron
	// window had no cap; the texts it compared were cqlsh metadata of a few
	// kilobytes.
	MaxTextBytes int
	// MaxLines caps the lines of each text.
	MaxLines int
	// MaxBlobBytes caps the bytes of a blob read or written. The Electron
	// window had no cap. It is also held under the files service's own cap.
	MaxBlobBytes int
	// MaxPreviewFiles caps the preview files WriteBlobPreview writes over the
	// life of the Manager. The Manager does not track or delete them, so the
	// cap is per run.
	MaxPreviewFiles int
	// MaxPreviewBytes caps the total bytes of those preview files.
	MaxPreviewBytes int64
	// Timeout bounds one call from the moment it holds a slot.
	Timeout time.Duration
}

// DefaultLimits are the caps used when a field of Limits is zero.
var DefaultLimits = Limits{
	MaxConcurrent: 4,
	MaxTextBytes:  2 << 20,
	MaxLines:      100_000,
	MaxBlobBytes:  16 << 20,

	MaxPreviewFiles: 200,
	MaxPreviewBytes: 256 << 20,
	Timeout:         30 * time.Second,
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	if l.MaxConcurrent > 0 {
		d.MaxConcurrent = l.MaxConcurrent
	}
	if l.MaxTextBytes > 0 {
		d.MaxTextBytes = l.MaxTextBytes
	}
	if l.MaxLines > 0 {
		d.MaxLines = l.MaxLines
	}
	if l.MaxBlobBytes > 0 {
		d.MaxBlobBytes = l.MaxBlobBytes
	}
	if l.MaxPreviewFiles > 0 {
		d.MaxPreviewFiles = l.MaxPreviewFiles
	}
	if l.MaxPreviewBytes > 0 {
		d.MaxPreviewBytes = l.MaxPreviewBytes
	}
	if l.Timeout > 0 {
		d.Timeout = l.Timeout
	}
	return d
}

// Option configures a Manager.
type Option func(*Manager)

// WithLimits sets the limits; zero fields keep the defaults.
func WithLimits(l Limits) Option { return func(m *Manager) { m.limits = l.withDefaults() } }

// WithGrants sets how open-file grants are redeemed (ReadBlobHex).
func WithGrants(g GrantReader) Option { return func(m *Manager) { m.grants = g } }

// WithFiles sets the file store for previews (temp root) and metadata blobs
// (internal data root).
func WithFiles(f FileStore) Option { return func(m *Manager) { m.files = f } }

// WithSealer sets the cipher for metadata blobs.
func WithSealer(s Sealer) Option { return func(m *Manager) { m.sealer = s } }

// WithRandom sets the source of random bytes for preview file names. It exists
// for tests; the default is crypto/rand.
func WithRandom(r func(p []byte) error) Option { return func(m *Manager) { m.random = r } }

// Manager runs the transforms. Its methods are for Go code; the webview gets
// Service.
type Manager struct {
	limits Limits
	grants GrantReader
	files  FileStore
	sealer Sealer
	random func(p []byte) error

	previewFiles atomic.Int64 // previews written, against MaxPreviewFiles
	previewBytes atomic.Int64 // bytes of those previews, against MaxPreviewBytes

	sem  chan struct{}
	base context.Context
	stop context.CancelFunc

	mu     sync.Mutex // guards closed and wg.Add against Shutdown
	closed bool
	wg     sync.WaitGroup
}

// NewManager returns a Manager. Calls whose dependency was not given fail with
// ErrUnavailable.
func NewManager(opts ...Option) *Manager {
	m := &Manager{limits: DefaultLimits, random: readRandom}
	for _, o := range opts {
		o(m)
	}
	m.limits = m.limits.withDefaults()
	m.sem = make(chan struct{}, m.limits.MaxConcurrent)
	m.base, m.stop = context.WithCancel(context.Background())
	return m
}

func readRandom(p []byte) error {
	_, err := rand.Read(p)
	return err
}

// Shutdown rejects new calls, cancels the running ones and waits for their
// workers to end. It is safe to call more than once.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.stop()
	m.wg.Wait()
}

// run executes f in a goroutine holding one of the Manager's slots. The slot
// is released when f returns, even if the caller gave up earlier. The result
// channel is buffered, so an abandoned worker never blocks.
func run[T any](ctx context.Context, m *Manager, f func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	select {
	case m.sem <- struct{}{}:
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-m.base.Done():
		return zero, ErrClosed
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		<-m.sem
		return zero, ErrClosed
	}
	m.wg.Add(1)
	m.mu.Unlock()

	wctx, cancel := context.WithTimeout(ctx, m.limits.Timeout)
	unlink := context.AfterFunc(m.base, cancel)
	type result struct {
		v   T
		err error
	}
	res := make(chan result, 1)
	go func() {
		defer m.wg.Done()
		defer func() { <-m.sem }()
		defer cancel()
		defer unlink()
		defer func() {
			if recover() != nil {
				res <- result{err: ErrIO}
			}
		}()
		v, err := f(wctx)
		res <- result{v, err}
	}()

	select {
	case r := <-res:
		return r.v, m.settle(ctx, r.err)
	case <-wctx.Done():
		// A worker that finished at the same moment still wins.
		select {
		case r := <-res:
			return r.v, m.settle(ctx, r.err)
		default:
		}
		return zero, m.settle(ctx, wctx.Err())
	}
}

// settle turns the worker's own timeout into ErrTimeout and keeps the
// caller's context error as it is.
func (m *Manager) settle(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case m.base.Err() != nil:
		return ErrClosed
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return ErrTimeout
	}
	return err
}

// ReadBlobHex reads the file an open-file grant stands for and returns its
// bytes as "0x" followed by lowercase hex. The Electron window did the same
// from a path and returned an empty string on any error; here an error is an
// error. An empty file is "0x". The grant is used up. maxBytes, when above
// zero and below the Manager's cap, is the caller's own limit: a larger file
// is ErrTooLarge and is not read.
func (m *Manager) ReadBlobHex(ctx context.Context, grant string, maxBytes int64) (string, error) {
	if m.grants == nil {
		return "", ErrUnavailable
	}
	if grant == "" {
		return "", ErrInvalidInput
	}
	return run(ctx, m, func(ctx context.Context) (string, error) {
		limit := int64(m.limits.MaxBlobBytes)
		if maxBytes > 0 && maxBytes < limit {
			limit = maxBytes
		}
		b, err := m.grants.ReadGrantLimit(ctx, grant, limit)
		if errors.Is(err, files.ErrTooLarge) {
			return "", ErrTooLarge
		}
		if err != nil {
			return "", err
		}
		out := make([]byte, 2, 2+hex.EncodedLen(len(b)))
		out[0], out[1] = '0', 'x'
		out = hex.AppendEncode(out, b)
		return string(out), ctx.Err()
	})
}

// TempFile names a file in a files root. It is never a path.
type TempFile struct {
	Root string `json:"root"`
	Name string `json:"name"`
}

// previewTypes are the file types a preview may have: the media the renderer
// previews (it refuses anything whose MIME type contains "application"). The
// Electron window used the type unchecked as the file extension.
//
// This list is not a protective boundary. files.Service can write any name
// into the temp root, so a file there may have any type. The future code that
// opens a preview must open only names this package created: it must re-check
// the pattern preview_item_<16 hex>.<allowlisted type> and must not trust a
// name supplied by the webview.
var previewTypes = map[string]struct{}{}

func init() {
	for _, t := range strings.Fields(`png jpg jpeg jpe gif webp bmp ico cur tif tiff heic heif avif apng jp2 jxl psd icns dds
		mp3 wav ogg oga opus flac m4a aac aif aiff mid midi amr wma weba
		mp4 m4v mov webm mkv avi mpg mpeg ogv 3gp 3g2 wmv flv`) {
		previewTypes[t] = struct{}{}
	}
}

var previewNameRe = regexp.MustCompile(`^preview_item_[0-9a-f]{16}\.([a-z0-9]{2,5})$`)

// IsPreviewName reports whether name has the shape WriteBlobPreview gives its
// files: preview_item_<16 hex>.<allowlisted type>, a bare file name. It says
// nothing about whether the file exists or was written by this run.
func IsPreviewName(name string) bool {
	m := previewNameRe.FindStringSubmatch(name)
	if m == nil {
		return false
	}
	_, ok := previewTypes[m[1]]
	return ok
}

// WriteBlobPreview decodes a hex string (an optional 0x prefix is accepted)
// and writes the bytes to preview_item_<random>.<fileType> in the temp root.
// It returns the root and the name. Opening the file is the caller's job.
//
// Past Limits.MaxPreviewFiles files or Limits.MaxPreviewBytes bytes written by
// this Manager, it returns ErrTooLarge. Files are never deleted by the Manager,
// so the caps are per run.
//
// Unlike the Electron window, which turned bad pairs into zero bytes, empty
// input, an odd number of digits and non-hex characters are ErrInvalidInput,
// and the random part of the name is made here, not by the webview.
func (m *Manager) WriteBlobPreview(ctx context.Context, hexText, fileType string) (TempFile, error) {
	if m.files == nil {
		return TempFile{}, ErrUnavailable
	}
	fileType = strings.ToLower(fileType)
	if _, ok := previewTypes[fileType]; !ok {
		return TempFile{}, ErrInvalidInput
	}
	digits := hexText
	if len(digits) >= 2 && digits[0] == '0' && (digits[1] == 'x' || digits[1] == 'X') {
		digits = digits[2:]
	}
	if len(digits) > 2*m.limits.MaxBlobBytes {
		return TempFile{}, ErrTooLarge
	}
	if digits == "" || len(digits)%2 != 0 {
		return TempFile{}, ErrInvalidInput
	}
	var id [8]byte
	if err := m.random(id[:]); err != nil {
		return TempFile{}, ErrIO
	}
	name := "preview_item_" + hex.EncodeToString(id[:]) + "." + fileType
	return run(ctx, m, func(ctx context.Context) (TempFile, error) {
		data, err := hex.DecodeString(digits)
		if err != nil {
			return TempFile{}, ErrInvalidInput
		}
		if err := ctx.Err(); err != nil {
			return TempFile{}, err
		}
		if !m.reservePreview(int64(len(data))) {
			return TempFile{}, ErrTooLarge
		}
		if err := m.files.WriteFile(ctx, files.RootTemp, name, data); err != nil {
			m.previewFiles.Add(-1)
			m.previewBytes.Add(-int64(len(data)))
			return TempFile{}, err
		}
		return TempFile{Root: files.RootTemp, Name: name}, nil
	})
}

// reservePreview counts one more preview of n bytes, or leaves the counters
// unchanged and reports false if a cap would be passed.
func (m *Manager) reservePreview(n int64) bool {
	if m.previewFiles.Add(1) > int64(m.limits.MaxPreviewFiles) {
		m.previewFiles.Add(-1)
		return false
	}
	if m.previewBytes.Add(n) > m.limits.MaxPreviewBytes {
		m.previewBytes.Add(-n)
		m.previewFiles.Add(-1)
		return false
	}
	return true
}

var (
	metadataNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	// reservedNameRe matches the Windows device names, which cannot be file
	// names there in any case.
	reservedNameRe = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])$`)
)

func metadataFile(name string) (string, error) {
	if !metadataNameRe.MatchString(name) || reservedNameRe.MatchString(name) {
		return "", ErrInvalidInput
	}
	return name + ".blob", nil
}

// SaveMetadata encrypts text with the app's RSA key, compresses it and writes
// internal_data/<name>.blob, replacing the file. name is the keychain name the
// Electron app used, such as metadata_<connection ID>. The key never leaves Go:
// the Electron window received the public key from the renderer.
func (m *Manager) SaveMetadata(ctx context.Context, name, text string) error {
	if m.sealer == nil || m.files == nil {
		return ErrUnavailable
	}
	rel, err := metadataFile(name)
	if err != nil {
		return err
	}
	_, err = run(ctx, m, func(ctx context.Context) (struct{}, error) {
		blob, err := m.sealer.SealBlob(ctx, text)
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, m.files.WriteFile(ctx, files.RootInternalData, rel, []byte(blob))
	})
	return err
}

// LoadMetadata reads internal_data/<name>.blob, decompresses (within the
// crypto package's limit) and decrypts it. The Electron window answered with
// an empty string on any failure; here a missing file is ErrNotFound and a
// damaged one ErrCrypto.
func (m *Manager) LoadMetadata(ctx context.Context, name string) (string, error) {
	if m.sealer == nil || m.files == nil {
		return "", ErrUnavailable
	}
	rel, err := metadataFile(name)
	if err != nil {
		return "", err
	}
	return run(ctx, m, func(ctx context.Context) (string, error) {
		b, err := m.files.ReadFile(ctx, files.RootInternalData, rel)
		if err != nil {
			return "", err
		}
		return m.sealer.OpenBlob(ctx, strings.TrimSpace(string(b)))
	})
}
