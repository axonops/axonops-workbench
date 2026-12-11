package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// entry is one component and the licence texts found for it.
type entry struct {
	name    string
	version string
	note    string // shown when there is no text, e.g. the licence field
	texts   []text
}

type text struct {
	file string
	body string
}

type module struct{ path, version string }

// readModules returns the dependencies listed by `go version -m`, with
// replacements applied. The main module is not a third party.
func readModules(file string) ([]module, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var mods []module
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Split(strings.TrimLeft(sc.Text(), " \t"), "\t")
		for len(fields) < 3 {
			fields = append(fields, "")
		}
		switch fields[0] {
		case "dep":
			mods = append(mods, module{fields[1], fields[2]})
		case "=>":
			if len(mods) == 0 {
				return nil, fmt.Errorf("%s: replacement without a dependency", file)
			}
			if fields[2] == "" || strings.HasPrefix(fields[1], ".") || filepath.IsAbs(fields[1]) {
				return nil, fmt.Errorf("%s: %s is replaced by a local folder", file, mods[len(mods)-1].path)
			}
			mods[len(mods)-1] = module{fields[1], fields[2]}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(mods) == 0 {
		return nil, fmt.Errorf("%s lists no dependencies", file)
	}
	return mods, nil
}

// goNotices finds each module's folder with `go list -m -json all`, run in
// the main module's folder. It reads the folders the build extracted into the
// module cache and does not download, so it never needs the network.
func goNotices(goCmd, moduleRoot string, mods []module) ([]entry, error) {
	cmd := exec.Command(goCmd, "list", "-m", "-json", "all")
	cmd.Dir = moduleRoot
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -m all (needs the module cache the build filled): %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	dirs := map[string]string{}
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var m struct {
			Path, Version, Dir string
			Replace            *struct{ Path, Version, Dir string }
		}
		if err := dec.Decode(&m); err != nil {
			return nil, fmt.Errorf("go list -m all: %v", err)
		}
		if m.Replace != nil {
			dirs[m.Replace.Path+"@"+m.Replace.Version] = m.Replace.Dir
			continue
		}
		dirs[m.Path+"@"+m.Version] = m.Dir
	}
	var entries []entry
	var missing []string
	for _, m := range mods {
		dir := dirs[m.path+"@"+m.version]
		if dir == "" {
			return nil, fmt.Errorf("%s@%s is not in the build list or not in the module cache: build first", m.path, m.version)
		}
		texts, err := licenceFiles(dir)
		if err != nil {
			return nil, err
		}
		if len(texts) == 0 {
			missing = append(missing, m.path+"@"+m.version)
			continue
		}
		entries = append(entries, entry{name: m.path, version: m.version, texts: texts})
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no licence file in Go module(s): %s", strings.Join(missing, ", "))
	}
	sortEntries(entries)
	return entries, nil
}

// licenceName matches LICENSE, LICENSE.md, LICENSE.BSD, LICENSE-MIT,
// COPYING.txt and the like; codeExt keeps out source files such as license.go.
var (
	licenceName = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|unlicense)([-.][a-z0-9.-]+)?$`)
	codeExt     = regexp.MustCompile(`(?i)\.(go|js|mjs|cjs|ts|tsx|jsx|json|py|rb|c|h|cc|cpp|java|rs|sh|ya?ml|html?|css)$`)
)

// licenceFiles returns the licence and notice files at the top of dir, or,
// when there are none, those in a top-level LICENSES folder (REUSE layout).
func licenceFiles(dir string) ([]text, error) {
	texts, err := licenceFilesIn(dir, "", true)
	if err != nil || len(texts) > 0 {
		return texts, err
	}
	for _, sub := range []string{"LICENSES", "licenses"} {
		if st, err := os.Stat(filepath.Join(dir, sub)); err == nil && st.IsDir() {
			return licenceFilesIn(filepath.Join(dir, sub), sub+"/", false)
		}
	}
	return nil, nil
}

func licenceFilesIn(dir, prefix string, byName bool) ([]text, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var texts []text
	for _, de := range des {
		if !de.Type().IsRegular() || (byName && (!licenceName.MatchString(de.Name()) || codeExt.MatchString(de.Name()))) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, de.Name()))
		if err != nil {
			return nil, err
		}
		texts = append(texts, text{file: prefix + de.Name(), body: normalise(string(b))})
	}
	return texts, nil
}

// npmFolders merges the bundled package folders (relative to root) with the
// packages staged under node_modules. A staged copy holds only the parts the
// renderer loads, without package.json or licence files (stage.mjs), so its
// package is read from nodeModules by name.
func npmFolders(list, root, staged, nodeModules string) ([]string, error) {
	seen := map[string]bool{}
	var dirs []string
	add := func(d string) {
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	if list != "" {
		b, err := os.ReadFile(list)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(b), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				add(filepath.Join(root, filepath.FromSlash(line)))
			}
		}
	}
	if staged != "" {
		des, err := os.ReadDir(staged)
		if err != nil {
			return nil, err
		}
		for _, de := range des {
			if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
				continue
			}
			if !strings.HasPrefix(de.Name(), "@") {
				add(filepath.Join(nodeModules, de.Name()))
				continue
			}
			sub, err := os.ReadDir(filepath.Join(staged, de.Name()))
			if err != nil {
				return nil, err
			}
			for _, s := range sub {
				if s.IsDir() {
					add(filepath.Join(nodeModules, de.Name(), s.Name()))
				}
			}
		}
	}
	return dirs, nil
}

// npmNotices reads each package's name, version and licence.
func npmNotices(dirs []string) ([]entry, error) {
	byKey := map[string]entry{}
	var missing []string
	for _, dir := range dirs {
		var pkg struct {
			Name     string          `json:"name"`
			Version  string          `json:"version"`
			License  json.RawMessage `json:"license"`
			Licenses json.RawMessage `json:"licenses"`
		}
		if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err != nil {
			return nil, fmt.Errorf("npm package %s is not installed: %v", dir, err)
		} else if err := json.Unmarshal(b, &pkg); err != nil {
			return nil, fmt.Errorf("%s/package.json: %v", dir, err)
		}
		if pkg.Name == "" {
			return nil, fmt.Errorf("%s/package.json has no name", dir)
		}
		key := pkg.Name + "@" + pkg.Version
		if _, ok := byKey[key]; ok {
			continue
		}
		texts, err := licenceFiles(dir)
		if err != nil {
			return nil, err
		}
		if len(texts) == 0 {
			if t, err := readmeLicence(dir); err != nil {
				return nil, err
			} else if t != nil {
				texts = append(texts, *t)
			}
		}
		e := entry{name: pkg.Name, version: pkg.Version, texts: texts}
		if field := licenceField(pkg.License, pkg.Licenses); field != "" {
			e.note = "License: " + field
		}
		if len(texts) == 0 && e.note == "" {
			missing = append(missing, key)
			continue
		}
		if len(texts) == 0 {
			e.note += " (the package has no licence file)"
		}
		byKey[key] = e
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("no licence in npm package(s): %s", strings.Join(missing, ", "))
	}
	entries := make([]entry, 0, len(byKey))
	for _, e := range byKey {
		entries = append(entries, e)
	}
	sortEntries(entries)
	return entries, nil
}

var (
	readmeName  = regexp.MustCompile(`(?i)^readme(\.(md|markdown|txt))?$`)
	licenceHead = regexp.MustCompile(`(?im)^(#+[ \t]*licen[cs]e[ \t]*#*|licen[cs]e[ \t]*\n[-=]{3,})[ \t]*$`)
	nextHeading = regexp.MustCompile(`(?m)^(#+[ \t]+\S|\S[^\n]*\n[-=]{3,}[ \t]*$)`)
)

// readmeLicence returns the License section of a package's README, for the
// packages that keep their licence only there.
func readmeLicence(dir string) (*text, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, de := range des {
		if !de.Type().IsRegular() || !readmeName.MatchString(de.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, de.Name()))
		if err != nil {
			return nil, err
		}
		doc := strings.ReplaceAll(string(b), "\r\n", "\n")
		loc := licenceHead.FindStringIndex(doc)
		if loc == nil {
			continue
		}
		body := doc[loc[1]:]
		if next := nextHeading.FindStringIndex(body); next != nil {
			body = body[:next[0]]
		}
		if strings.TrimSpace(body) == "" {
			continue
		}
		return &text{file: de.Name() + " (License section)", body: normalise(body)}, nil
	}
	return nil, nil
}

// licenceField reads "license": "MIT", {"type": "MIT"}, or the old
// "licenses": [{"type": ...}].
func licenceField(license, licenses json.RawMessage) string {
	var s string
	if json.Unmarshal(license, &s) == nil && s != "" {
		return s
	}
	var o struct{ Type string }
	if json.Unmarshal(license, &o) == nil && o.Type != "" {
		return o.Type
	}
	var list []struct{ Type string }
	if json.Unmarshal(licenses, &list) == nil {
		var types []string
		for _, l := range list {
			if l.Type != "" {
				types = append(types, l.Type)
			}
		}
		return strings.Join(types, " OR ")
	}
	return ""
}

var (
	blockComment = regexp.MustCompile(`(?s)^\s*(/\*.*?\*/)`)
	lineComments = regexp.MustCompile(`^\s*((?://[^\n]*\n)+)`)
	mentions     = regexp.MustCompile(`(?i)licen[cs]e|copyright|\(c\)|©`)
)

// vendoredNotices returns the leading comment of every vendored script that
// names a licence or a copyright holder, and the recorded licence of the
// others (known: path -> name, licence, source). A script with neither fails.
func vendoredNotices(dir string, known map[string][3]string) ([]entry, error) {
	dir = filepath.Clean(dir)
	var entries []entry
	var unknown []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(p) != ".js" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		b = bytes.ReplaceAll(bytes.TrimPrefix(b, []byte("\ufeff")), []byte("\r\n"), []byte("\n"))
		head := ""
		if m := blockComment.FindSubmatch(b); m != nil {
			head = string(m[1])
		} else if m := lineComments.FindSubmatch(b); m != nil {
			head = string(m[1])
		}
		rel, err := filepath.Rel(filepath.Dir(dir), p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if head != "" && mentions.MatchString(head) {
			entries = append(entries, entry{name: rel, texts: []text{{body: normalise(head)}}})
			return nil
		}
		k, ok := known[rel]
		if !ok {
			unknown = append(unknown, rel)
			return nil
		}
		entries = append(entries, entry{name: rel, note: fmt.Sprintf("%s\nLicense: %s\nSource: %s\n", k[0], k[1], k[2])})
		return nil
	})
	if err == nil && len(unknown) > 0 {
		err = fmt.Errorf("vendored script(s) with no licence header and not in the vendored list: %s", strings.Join(unknown, ", "))
	}
	sortEntries(entries)
	return entries, err
}

// readKnown reads the vendored list (see vendored.txt).
func readKnown(file string) (map[string][3]string, error) {
	known := map[string][3]string{}
	if file == "" {
		return known, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	for i, line := range strings.Split(string(b), "\n") {
		if line = strings.TrimRight(line, "\r"); line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			return nil, fmt.Errorf("%s:%d: want 4 tab-separated fields", file, i+1)
		}
		known[f[0]] = [3]string{f[1], f[2], f[3]}
	}
	return known, nil
}

func sortEntries(es []entry) {
	sort.Slice(es, func(i, j int) bool {
		if es[i].name != es[j].name {
			return es[i].name < es[j].name
		}
		return es[i].version < es[j].version
	})
}

func normalise(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimPrefix(s, "\ufeff")
	return strings.TrimSpace(s) + "\n"
}

const rule = "--------------------------------------------------------------------------------\n"

func render(goEntries, npmEntries, vendorEntries []entry) []byte {
	var b bytes.Buffer
	b.WriteString("AxonOps Workbench: third-party notices\n\n")
	b.WriteString("AxonOps Workbench includes the software listed below. Each part is\n")
	b.WriteString("distributed under its own licence, reproduced here as found in it.\n\n")
	section := func(title string, es []entry) {
		if len(es) == 0 {
			return
		}
		fmt.Fprintf(&b, "%s\n%s (%d)\n%s\n", strings.Repeat("=", 80), title, len(es), strings.Repeat("=", 80))
		for _, e := range es {
			b.WriteString("\n" + rule)
			b.WriteString(strings.TrimSpace(e.name + " " + e.version))
			b.WriteString("\n" + rule)
			if e.note != "" {
				b.WriteString(strings.TrimRight(e.note, "\n") + "\n")
			}
			for _, t := range e.texts {
				if t.file != "" {
					fmt.Fprintf(&b, "\n%s:\n\n", t.file)
				}
				b.WriteString(t.body)
			}
		}
		b.WriteString("\n")
	}
	section("Go modules", goEntries)
	section("npm packages", npmEntries)
	section("Vendored scripts", vendorEntries)
	return b.Bytes()
}
