package files

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

type grantKind int

const (
	grantOpenFile grantKind = iota + 1
	grantSaveFile
	grantFolder
)

func (k grantKind) String() string {
	switch k {
	case grantOpenFile:
		return "openFile"
	case grantSaveFile:
		return "saveFile"
	case grantFolder:
		return "folder"
	}
	return ""
}

// grant is what a token stands for. dir is an absolute, symlink-resolved
// folder; name is the file name inside it for file grants and empty for a
// folder grant.
type grant struct {
	kind grantKind
	dir  string
	name string
	// existedAtPick is set for save-file grants whose picked path already
	// existed when the dialog returned: the user was shown it and chose it.
	existedAtPick bool
	expires       time.Time
}

const tokenBytes = 32

// grantTable holds the outstanding grants. Tokens are 256 random bits, so
// they cannot be guessed or derived from a path; a token is removed the first
// time it is presented, whatever the outcome.
type grantTable struct {
	mu  sync.Mutex
	m   map[string]grant
	max int
	ttl time.Duration
	now func() time.Time
}

func newGrantTable(max int, ttl time.Duration, now func() time.Time) *grantTable {
	return &grantTable{m: make(map[string]grant), max: max, ttl: ttl, now: now}
}

// mint stores g and returns its token. Expired grants are dropped first; at
// the cap it fails with ErrTooMany.
func (t *grantTable) mint(g grant) (string, error) {
	var b [tokenBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ErrIO
	}
	token := hex.EncodeToString(b[:])
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for k, v := range t.m {
		if !now.Before(v.expires) {
			delete(t.m, k)
		}
	}
	if len(t.m) >= t.max {
		return "", ErrTooMany
	}
	g.expires = now.Add(t.ttl)
	t.m[token] = g
	return token, nil
}

// take redeems a token: it is deleted before anything is checked, so a
// second use, a use of the wrong kind or a use after expiry all fail the
// same way and cannot be retried.
func (t *grantTable) take(token string, want grantKind) (grant, error) {
	if len(token) != 2*tokenBytes {
		return grant{}, ErrGrant
	}
	t.mu.Lock()
	g, ok := t.m[token]
	delete(t.m, token)
	now := t.now()
	t.mu.Unlock()
	if !ok || g.kind != want || !now.Before(g.expires) {
		return grant{}, ErrGrant
	}
	return g, nil
}

// peek returns what a token stands for without using it up. An unknown or
// expired token, or one of another kind, fails as in take.
func (t *grantTable) peek(token string, want grantKind) (grant, error) {
	if len(token) != 2*tokenBytes {
		return grant{}, ErrGrant
	}
	t.mu.Lock()
	g, ok := t.m[token]
	now := t.now()
	t.mu.Unlock()
	if !ok || g.kind != want || !now.Before(g.expires) {
		return grant{}, ErrGrant
	}
	return g, nil
}

// outstanding returns the number of live grants, for tests.
func (t *grantTable) outstanding() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.m)
}
