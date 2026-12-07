package keychain

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// Copy of go-keyring v0.2.8 internal/shellescape.Quote and of the command
// built in keyring_darwin.go Set, so the helper is checked against upstream's
// own formula.
var upstreamPattern = regexp.MustCompile(`[^\w@%+=:,./-]`)

func upstreamQuote(s string) string {
	if len(s) == 0 {
		return "''"
	}
	if upstreamPattern.MatchString(s) {
		return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
	}
	return s
}

func upstreamCommand(service, account, value string) string {
	pw := "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(value))
	return fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", upstreamQuote(service), upstreamQuote(account), upstreamQuote(pw))
}

func TestKeyringSetCommandLen_MatchesUpstream(t *testing.T) {
	names := []string{"", "svc", "my service", "it's", "a'b'c", "ünï", "a/b.c-d_e@f%g+h=i:j,k", "x y'z"}
	values := []string{"", "a", "ab", "abc", "abcd", "p'q", strings.Repeat("v", 100), "é\n\x00z", strings.Repeat("'", 50)}
	for _, s := range names {
		for _, a := range names {
			for _, v := range values {
				if got, want := keyringSetCommandLen(s, a, v), len(upstreamCommand(s, a, v)); got != want {
					t.Fatalf("service %q account %q value %q: got %d, want %d", s, a, v, got, want)
				}
			}
		}
	}
}

func TestKeyringSetTooBig_Boundary(t *testing.T) {
	const svc, acct = "svc", "acct"
	// Largest value whose upstream command still fits the cap.
	maxUpstream := -1
	for n := 0; n < 4096; n++ {
		l := len(upstreamCommand(svc, acct, strings.Repeat("x", n)))
		if l > keyringMaxCommand {
			break
		}
		maxUpstream = n
		if got := keyringSetCommandLen(svc, acct, strings.Repeat("x", n)); got != l {
			t.Fatalf("n=%d: got %d, want %d", n, got, l)
		}
	}
	if maxUpstream <= 0 {
		t.Fatal("no boundary found")
	}
	// Anything upstream would reject must be rejected here.
	if !keyringSetTooBig(svc, acct, strings.Repeat("x", maxUpstream+1)) {
		t.Fatal("value over the upstream cap not rejected")
	}
	// The margin: reject a little below the upstream cap, accept well below it.
	if !keyringSetTooBig(svc, acct, strings.Repeat("x", maxUpstream)) {
		t.Fatal("value at the upstream cap not rejected by the margin")
	}
	if keyringSetTooBig(svc, acct, strings.Repeat("x", maxUpstream-3*keyringMargin)) {
		t.Fatal("value well under the cap rejected")
	}
	if keyringSetTooBig(svc, acct, "small") {
		t.Fatal("small value rejected")
	}
	// A quote-heavy name grows the command and must be counted.
	if !keyringSetTooBig(strings.Repeat("'", 256), strings.Repeat("'", 256), strings.Repeat("x", 2400)) {
		t.Fatal("quote expansion not counted")
	}
}
