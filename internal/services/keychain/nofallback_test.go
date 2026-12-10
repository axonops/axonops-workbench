package keychain

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The keychain package has no plaintext fallback: when the platform keychain
// fails, the caller gets an error and nothing is stored. This guards the
// source against a file, an environment variable or a config write being
// added as a "fallback".
func TestPackageHasNoPlaintextFallback(t *testing.T) {
	forbidden := regexp.MustCompile(`os\.(WriteFile|Create|OpenFile|Rename|MkdirAll|Setenv)|ioutil\.|"io/ioutil"|os\.UserHomeDir|os\.UserConfigDir|os\.Getenv`)
	srcs, err := filepath.Glob("*.go")
	if err != nil || len(srcs) == 0 {
		t.Fatal("no sources", err)
	}
	for _, f := range srcs {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := forbidden.Find(b); m != nil {
			t.Errorf("%s uses %s: the keychain must not fall back to a file or the environment", f, m)
		}
	}
}
