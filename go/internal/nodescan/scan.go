package nodescan

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Metrics are the names of the counts, in the order they are reported.
var Metrics = []string{"require", "fs_sync", "go_ipc", "webview"}

var patterns = map[string]*regexp.Regexp{
	"require": regexp.MustCompile(`\brequire\(`),
	"fs_sync": regexp.MustCompile(`\bFS\.\w+Sync\(`),
	"go_ipc":  regexp.MustCompile(`\b__goIPC\b`),
	"webview": regexp.MustCompile(`<webview\b|['"` + "`" + `]webview['"` + "`" + `]`),
}

// Roots are scanned relative to the repository root.
var Roots = []string{"renderer", "custom_modules/renderer"}

// Counts maps a file (slash-separated, relative to the repository root) to its
// count per metric. Files with no use are left out.
type Counts map[string]map[string]int

// Scan counts the uses in the renderer's own source under repo.
func Scan(repo string) (Counts, error) {
	out := Counts{}
	for _, root := range Roots {
		base := filepath.Join(repo, filepath.FromSlash(root))
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if p != base && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "external") {
					return fs.SkipDir
				}
				return nil
			}
			if filepath.Ext(name) != ".js" && filepath.Ext(name) != ".html" {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(repo, p)
			if err != nil {
				return err
			}
			counts := map[string]int{}
			for _, m := range Metrics {
				if n := len(patterns[m].FindAllIndex(b, -1)); n > 0 {
					counts[m] = n
				}
			}
			if len(counts) > 0 {
				out[filepath.ToSlash(rel)] = counts
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Totals sums a Counts per metric.
func (c Counts) Totals() map[string]int {
	t := map[string]int{}
	for _, m := range c {
		for k, n := range m {
			t[k] += n
		}
	}
	return t
}

// Excess lists every place where now is above baseline (a file that is not in
// the baseline counts from zero), sorted.
func Excess(baseline, now Counts) []string {
	var out []string
	for file, m := range now {
		for _, metric := range Metrics {
			if n := m[metric]; n > baseline[file][metric] {
				out = append(out, file+": "+metric+" "+strconv.Itoa(baseline[file][metric])+" -> "+strconv.Itoa(n))
			}
		}
	}
	sort.Strings(out)
	return out
}

// Lowered reports whether now is below baseline anywhere.
func Lowered(baseline, now Counts) bool {
	for file, m := range baseline {
		for metric, n := range m {
			if now[file][metric] < n {
				return true
			}
		}
	}
	return false
}
