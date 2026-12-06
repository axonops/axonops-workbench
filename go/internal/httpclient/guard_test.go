package httpclient

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// banned are the ways to make an outbound HTTP client or switch off
// certificate checks other than through this package.
var banned = regexp.MustCompile(`http\.Client\{|http\.Transport\{|http\.DefaultClient|http\.DefaultTransport|http\.(Get|Post|PostForm|Head)\(|ProxyFromEnvironment|InsecureSkipVerify:\s*true|InsecureSkipVerify\s*=\s*true`)

// TestNoOutboundClientOutsideThisPackage keeps every HTTPS client behind
// NewClient or NewTransport, so the proxy and CA settings reach all of them.
func TestNoOutboundClientOutsideThisPackage(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "httpclient" || d.Name() == "node_modules" || d.Name() == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path) //nolint:gosec // G304: walking the module's own sources
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if m := banned.FindString(line); m != "" {
				t.Errorf("%s:%d: %q: build the client with httpclient.NewClient", path, i+1, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
