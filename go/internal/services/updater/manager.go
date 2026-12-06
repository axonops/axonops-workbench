// Package updater asks GitHub whether the project has a newer release. The
// Electron renderer did this from the page with Axios; the Go build's policy
// lets a page connect to the app's own origin only, so the request is made
// here, to one fixed address, and the page gets the version, the release link,
// plain-text notes and the asset links back.
//
// Manager does the work for Go code. The address is a constant: the only way
// to change it is the Go-only WithEndpoint option, which tests use to point
// at a local server. Service is what a channel reaches: Check takes the
// current version, a semantic version string, and nothing else.
package updater

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/httpclient"
)

const (
	// Repository is the project the check asks about.
	Repository = "axonops/axonops-workbench"

	releaseAPI  = "https://api.github.com/repos/" + Repository + "/releases/latest"
	releasePage = "https://github.com/" + Repository + "/releases/tag/"
	// downloadBase is the only place an asset link can point to.
	downloadBase = "https://github.com/" + Repository + "/releases/download/"
	userAgent    = "axonops-workbench-update-check"

	maxRedirects = 3
)

// Limits bound what one check can do. Zero fields take the defaults.
type Limits struct {
	// MaxBytes caps the answer body.
	MaxBytes int64
	// Timeout bounds one check, connect and read included.
	Timeout time.Duration
	// MinInterval is the shortest time between two requests to the service.
	// Inside it, the answer of the last successful check is returned for the
	// same version, and ErrRateLimited otherwise.
	MinInterval time.Duration
}

// DefaultLimits are used when a field of Limits is zero. A release document
// is a few KB plus its notes and asset list; 1 MiB is far above it.
var DefaultLimits = Limits{
	MaxBytes:    1 << 20,
	Timeout:     10 * time.Second,
	MinInterval: 15 * time.Second,
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits
	if l.MaxBytes > 0 {
		d.MaxBytes = l.MaxBytes
	}
	if l.Timeout > 0 {
		d.Timeout = l.Timeout
	}
	if l.MinInterval > 0 {
		d.MinInterval = l.MinInterval
	}
	return d
}

// Result is what a check found. Version, URL, Notes and Assets are empty when
// Available is false. The version is a validated semantic version without the
// "v"; the URL is built here from it, never taken from the answer. Notes is
// plain text (see sanitiseNotes) and each asset link is built here from the
// tag and a validated file name (see cleanAssets).
type Result struct {
	Available bool    `json:"available"`
	Version   string  `json:"version"`
	URL       string  `json:"url"`
	Notes     string  `json:"notes"`
	Assets    []Asset `json:"assets"`
}

// Asset is one downloadable file of a release. URL always starts with the
// project's release download address.
type Asset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

// Option customises a Manager.
type Option func(*Manager)

// WithLimits replaces the default caps.
func WithLimits(l Limits) Option { return func(m *Manager) { m.limits = l.withDefaults() } }

// WithEndpoint replaces the address asked, for tests. The release page URL
// stays the project's.
func WithEndpoint(u string) Option { return func(m *Manager) { m.endpoint = u } }

// WithClock replaces the clock the rate limit reads, for tests.
func WithClock(now func() time.Time) Option { return func(m *Manager) { m.now = now } }

// WithHTTPClient replaces the transport, for tests. Its redirect policy is
// still set by the Manager.
func WithHTTPClient(c *http.Client) Option { return func(m *Manager) { m.client = c } }

// Manager runs the check. It must not be registered as a webview service; use
// Service.
type Manager struct {
	endpoint string
	limits   Limits
	client   *http.Client
	now      func() time.Time
	// initErr is why the default transport could not be made; every check
	// then fails with it.
	initErr error

	mu       sync.Mutex
	last     time.Time
	lastFor  string
	lastRes  Result
	haveLast bool
	inflight bool
}

// New returns a Manager that asks the project's release API.
func New(opts ...Option) *Manager {
	m := &Manager{endpoint: releaseAPI, limits: DefaultLimits, now: time.Now}
	for _, o := range opts {
		o(m)
	}
	redirect := func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects || req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host {
			return ErrRedirect
		}
		return nil
	}
	if m.client != nil {
		c := *m.client
		c.Timeout, c.CheckRedirect = m.limits.Timeout, redirect
		m.client = &c
		return m
	}
	c, err := httpclient.NewClient(httpclient.Options{KeepAlives: true, Timeout: m.limits.Timeout, CheckRedirect: redirect})
	if err != nil {
		m.initErr = ErrCABundle
		c = new(http.Client) // never used: every check fails with initErr
	}
	m.client = c
	return m
}

// begin takes the right to make a request, or returns a cached answer, or
// refuses.
func (m *Manager) begin(current string) (cached Result, ok bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inflight {
		return Result{}, false, ErrRateLimited
	}
	if !m.last.IsZero() && m.now().Sub(m.last) < m.limits.MinInterval {
		if m.haveLast && m.lastFor == current {
			return m.lastRes, true, nil
		}
		return Result{}, false, ErrRateLimited
	}
	m.inflight = true
	m.last = m.now()
	m.haveLast = false
	return Result{}, false, nil
}

func (m *Manager) end(current string, r Result, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inflight = false
	if err == nil {
		m.lastFor, m.lastRes, m.haveLast = current, r, true
	}
}

type release struct {
	TagName string         `json:"tag_name"`
	Body    string         `json:"body"`
	Assets  []releaseAsset `json:"assets"`
}

type releaseAsset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Check asks the release service for the latest release and compares it with
// current. Errors are this package's sentinels or a context error.
func (m *Manager) Check(ctx context.Context, current string) (Result, error) {
	cur, ok := parseVersion(current)
	if !ok {
		return Result{}, ErrInvalidVersion
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	cached, hit, err := m.begin(current)
	if err != nil {
		return Result{}, err
	}
	if hit {
		return cached, nil
	}
	res, err := m.fetch(ctx, cur)
	m.end(current, res, err)
	return res, err
}

func (m *Manager) fetch(ctx context.Context, cur semver) (Result, error) {
	if m.initErr != nil {
		return Result{}, m.initErr
	}
	ctx, cancel := context.WithTimeout(ctx, m.limits.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.endpoint, nil)
	if err != nil {
		return Result{}, ErrUnavailable
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := m.client.Do(req)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return Result{}, cerr
		}
		var ue *url.Error
		if errors.As(err, &ue) && errors.Is(ue.Err, ErrRedirect) {
			return Result{}, ErrRedirect
		}
		return Result{}, ErrUnavailable
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden:
		return Result{}, ErrRateLimited
	case resp.StatusCode != http.StatusOK:
		return Result{}, ErrUnavailable
	}
	if resp.ContentLength > m.limits.MaxBytes {
		return Result{}, ErrTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, m.limits.MaxBytes+1))
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return Result{}, cerr
		}
		return Result{}, ErrUnavailable
	}
	if int64(len(body)) > m.limits.MaxBytes {
		return Result{}, ErrTooLarge
	}
	var rel release
	if json.Unmarshal(body, &rel) != nil {
		return Result{}, ErrBadResponse
	}
	latest, ok := parseVersion(rel.TagName)
	if !ok {
		return Result{}, ErrBadResponse
	}
	if compare(latest, cur) <= 0 {
		return Result{}, nil
	}
	// The page opens this link, so it is built from the checked tag, which has
	// the characters of a version only; the answer's own URL is not used.
	return Result{
		Available: true,
		Version:   strings.TrimPrefix(rel.TagName, "v"),
		URL:       releasePage + rel.TagName,
		Notes:     sanitiseNotes(rel.Body),
		Assets:    cleanAssets(rel.TagName, rel.Assets),
	}, nil
}
