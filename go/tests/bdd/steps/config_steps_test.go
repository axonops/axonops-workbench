//go:build bdd

package bdd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
)

// malformedFiles gives each named defect a concrete file body.
var malformedFiles = map[string]string{
	"a key before any section": "theme=dark\n[ui]\n",
	"a line with no separator": "[ui]\njustwords\n",
	"a whitespace-only line":   "[ui]\ntheme=dark\n   \nzoom=1\n",
}

// lineBreaks names the characters a value must not contain.
var lineBreaks = map[string]string{
	"line feed":       "\n",
	"carriage return": "\r",
	"next line":       "\u0085",
	"line separator":  " ",
	"paragraph break": " ",
}

// store is the Go-internal view of the config file. It is created lazily so a
// scenario can choose to wire a logger first.
func (w *world) store() *config.Store {
	if w.cfg == nil {
		if w.cfgLogged {
			w.cfg = config.NewStore(w.cfgPath, w.sessionLogger())
		} else {
			w.cfg = config.NewStore(w.cfgPath, nil)
		}
	}
	return w.cfg
}

// service is what the webview can call.
func (w *world) service() *config.Service { return config.NewService(w.store()) }

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// writeConfig writes the live file and remembers its bytes so "unchanged" can
// be asserted later.
func (w *world) writeConfig(data string) error {
	if err := writeFile(w.cfgPath, []byte(data)); err != nil {
		return err
	}
	w.snapshot, w.hasSnap = []byte(data), true
	return nil
}

func (w *world) aConfigFileContaining(doc *godog.DocString) error {
	return w.writeConfig(doc.Content + "\n")
}

func (w *world) aConfigFileWithWindowsLineEndings(doc *godog.DocString) error {
	return w.writeConfig(strings.ReplaceAll(doc.Content, "\n", "\r\n") + "\r\n")
}

func (w *world) aMalformedConfigFile(defect string) error {
	body, ok := malformedFiles[defect]
	if !ok {
		return fmt.Errorf("unknown defect %q", defect)
	}
	return w.writeConfig(body)
}

func (w *world) noConfigFileExists() error {
	if err := os.Remove(w.cfgPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	w.hasSnap = false
	return nil
}

func (w *world) aNewReleaseConfigFileContaining(doc *godog.DocString) error {
	return writeFile(w.newPath, []byte(doc.Content+"\n"))
}

func (w *world) noNewReleaseConfigFileExists() error {
	if err := os.Remove(w.newPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (w *world) iRead(key, section string) error {
	w.value, w.found, w.err = w.service().Get(context.Background(), section, key)
	w.opRan = true
	return nil
}

func (w *world) iReadTheWholeConfiguration() error {
	w.all, w.err = w.service().GetAll(context.Background())
	w.opRan = true
	return nil
}

func (w *world) iLoad() error {
	_, err := w.store().Load(context.Background())
	return w.record(err)
}

func (w *world) iLoadAfterCancel() error {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := w.store().Load(ctx)
	return w.record(err)
}

func (w *world) iLoadAndSaveAgain() error {
	ctx := context.Background()
	f, err := w.store().Load(ctx)
	if err != nil {
		return w.record(err)
	}
	return w.record(w.store().Save(ctx, f))
}

func (w *world) iSaveAnEmptyDocument() error {
	return w.record(w.store().Save(context.Background(), nil))
}

func (w *world) iSet(key, section, value string) error {
	return w.record(w.service().Set(context.Background(), section, key, value))
}

func (w *world) iSetToValueContaining(key, section, name string) error {
	br, ok := lineBreaks[name]
	if !ok {
		return fmt.Errorf("unknown line break %q", name)
	}
	return w.record(w.service().Set(context.Background(), section, key, "before"+br+"after"))
}

// iSetQuotedKey takes the key still wrapped in quotes so that keys with
// leading spaces or empty keys can be written in an Examples table.
func (w *world) iSetQuotedKey(quoted, section, value string) error {
	key, err := strconv.Unquote(quoted)
	if err != nil {
		return fmt.Errorf("key %s is not a quoted string: %w", quoted, err)
	}
	return w.iSet(key, section, value)
}

// settingsFromTable reads a table with a header row of section, key, value.
func settingsFromTable(t *godog.Table) ([]config.Setting, error) {
	if t == nil || len(t.Rows) == 0 {
		return nil, fmt.Errorf("the table needs a header row")
	}
	var out []config.Setting
	for _, r := range t.Rows[1:] {
		if len(r.Cells) != 3 {
			return nil, fmt.Errorf("each row needs section, key and value")
		}
		out = append(out, config.Setting{Section: r.Cells[0].Value, Key: r.Cells[1].Value, Value: r.Cells[2].Value})
	}
	return out, nil
}

func (w *world) iSetTogether(t *godog.Table) error {
	settings, err := settingsFromTable(t)
	if err != nil {
		return err
	}
	return w.record(w.service().SetMany(context.Background(), settings))
}

func (w *world) iSetTogetherAfterCancel(t *godog.Table) error {
	settings, err := settingsFromTable(t)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return w.record(w.service().SetMany(ctx, settings))
}

func (w *world) iMerge() error {
	return w.record(w.store().Merge(context.Background(), w.newPath))
}

func (w *world) theValueIs(key, section, want string) error {
	got, found, err := w.store().Get(context.Background(), section, key)
	if err != nil {
		return fmt.Errorf("reading %q in %q: %w", key, section, err)
	}
	if !found {
		return fmt.Errorf("%q in section %q does not exist, want %q", key, section, want)
	}
	if got != want {
		return fmt.Errorf("%q in section %q is %q, want %q", key, section, got, want)
	}
	return nil
}

func (w *world) theKeyDoesNotExist(key, section string) error {
	got, found, err := w.store().Get(context.Background(), section, key)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("%q in section %q exists with value %q, want it absent", key, section, got)
	}
	return nil
}

func (w *world) noValueIsFound() error {
	if w.found {
		return fmt.Errorf("a value %q was found, want none", w.value)
	}
	return nil
}

func (w *world) theKeyIsReportedAsPresent() error {
	if !w.found {
		return fmt.Errorf("the key was reported as missing, want present")
	}
	return nil
}

func (w *world) sectionHolds(section, key, want string) error {
	got, ok := w.all[section][key]
	if !ok {
		return fmt.Errorf("section %q has no key %q (have %v)", section, key, w.all)
	}
	if got != want {
		return fmt.Errorf("section %q key %q is %q, want %q", section, key, got, want)
	}
	return nil
}

func (w *world) theConfigFileIsUnchanged() error {
	if !w.hasSnap {
		return fmt.Errorf("scenario never wrote a config file to compare with")
	}
	got, err := os.ReadFile(w.cfgPath)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, w.snapshot) {
		return fmt.Errorf("config file changed:\n--- before\n%s\n--- after\n%s", w.snapshot, got)
	}
	return nil
}

func (w *world) theConfigFileContainsNoComments() error {
	data, err := os.ReadFile(w.cfgPath)
	if err != nil {
		return err
	}
	for _, l := range lines(string(data)) {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, ";") || strings.HasPrefix(t, "#") {
			return fmt.Errorf("comment survived in the saved file: %q", l)
		}
	}
	return nil
}

func (w *world) noConfigFileNowExists() error {
	if _, err := os.Stat(w.cfgPath); err == nil {
		return fmt.Errorf("config file %s exists, want none", w.cfgPath)
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (w *world) theConfigLocationIsResolved(goos, build string) error {
	w.resolved = filepath.ToSlash(config.ResolvePath(goos, build == "packaged", "/home/testuser", "/opt/workbench"))
	return nil
}

func (w *world) theConfigLocationIs(want string) error {
	if w.resolved != want {
		return fmt.Errorf("location is %q, want %q", w.resolved, want)
	}
	return nil
}

// extraPathCases turn a consumer-language phrase into a value for the
// "extra paths" setting of a container tool.
func (w *world) extraPath(kind string) (string, error) {
	good := filepath.Join(w.dir, "tools")
	if err := os.MkdirAll(good, 0o755); err != nil {
		return "", err
	}
	switch kind {
	case "a folder that exists":
		return good, nil
	case "two folders that exist":
		return good + "|" + good, nil
	case "a folder that does not exist":
		return filepath.Join(w.dir, "absent"), nil
	case "a relative folder":
		return "tools", nil
	case "a folder name containing a quote":
		return good + `"; touch x; "`, nil
	case "a folder name using a variable":
		return "$HOME/bin", nil
	case "a long list of folders":
		return strings.Repeat(good+"|", 17), nil
	}
	return "", fmt.Errorf("unknown path case %q", kind)
}

func (w *world) iSetExtraPaths(tool, kind string) error {
	v, err := w.extraPath(kind)
	if err != nil {
		return err
	}
	return w.iSet(tool, "containersManagementToolsPaths", v)
}

func (w *world) iSetToValueOfLength(key, section string, n int) error {
	return w.iSet(key, section, strings.Repeat("a", n))
}

// anExponentialConfig writes keys k1..kN where each repeats the previous one
// twice, so expanding the last one would need 2^N substitutions.
func (w *world) anExponentialConfig(levels int) error {
	var b strings.Builder
	b.WriteString("[a]\nk0=x\n")
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&b, "k%d=%%(k%d)s%%(k%d)s\n", i, i-1, i-1)
	}
	return w.writeConfig(b.String())
}

func (w *world) aLongReferencedValue(key string, n int) error {
	return w.writeConfig(fmt.Sprintf("[a]\nlong=%s\n%s=%%(long)s\n", strings.Repeat("y", n), key))
}

func (w *world) aConfigFileWithMode(mode string, doc *godog.DocString) error {
	if err := w.writeConfig(doc.Content + "\n"); err != nil {
		return err
	}
	m, err := strconv.ParseUint(mode, 8, 32)
	if err != nil {
		return err
	}
	return os.Chmod(w.cfgPath, fs.FileMode(m))
}

func (w *world) theConfigFileModeIs(mode string) error {
	if runtime.GOOS == "windows" {
		return nil // permission bits are not meaningful there
	}
	st, err := os.Stat(w.cfgPath)
	if err != nil {
		return err
	}
	if got := fmt.Sprintf("%04o", st.Mode().Perm()); got != mode {
		return fmt.Errorf("config file mode is %s, want %s", got, mode)
	}
	return nil
}

// aConfigFileBehindASymlink stores the content in a separate folder and makes
// the usual config location a link to it.
func (w *world) aConfigFileBehindASymlink(doc *godog.DocString) error {
	real := filepath.Join(w.dir, "dotfiles", "app-config.cfg")
	if err := writeFile(real, []byte(doc.Content+"\n")); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(w.cfgPath), 0o755); err != nil {
		return err
	}
	return os.Symlink(real, w.cfgPath)
}

func (w *world) theConfigFileIsStillASymlinkHolding(key, section, want string) error {
	st, err := os.Lstat(w.cfgPath)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("the config file is no longer a symlink")
	}
	data, err := os.ReadFile(filepath.Join(w.dir, "dotfiles", "app-config.cfg"))
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), key+"="+want+"\n") {
		return fmt.Errorf("the link target does not hold %s=%s:\n%s", key, want, data)
	}
	return nil
}

func (w *world) leftoverTemp(age string) error {
	name := filepath.Join(filepath.Dir(w.cfgPath), "app-config.cfg."+strings.ReplaceAll(age, " ", "")+".tmp")
	if err := writeFile(name, []byte("[half")); err != nil {
		return err
	}
	if age == "stale" {
		old := time.Now().Add(-time.Hour)
		return os.Chtimes(name, old, old)
	}
	return nil
}

func (w *world) theWorkbenchStartsUp() error {
	_, err := w.store().SweepStaleTemp()
	return w.record(err)
}

func (w *world) tempFileExists(age string, want bool) error {
	name := filepath.Join(filepath.Dir(w.cfgPath), "app-config.cfg."+age+".tmp")
	_, err := os.Stat(name)
	if (err == nil) != want {
		return fmt.Errorf("%s temporary file present = %v, want %v", age, err == nil, want)
	}
	return nil
}

func (w *world) theErrorDoesNotContain(text string) error {
	if w.err == nil {
		return fmt.Errorf("there was no error")
	}
	if strings.Contains(w.err.Error(), text) {
		return fmt.Errorf("error message %q contains %q", w.err, text)
	}
	return nil
}

func (w *world) theErrorDoesNotMentionTheFolder() error {
	if w.err == nil {
		return fmt.Errorf("there was no error")
	}
	if strings.Contains(w.err.Error(), w.dir) {
		return fmt.Errorf("error message %q contains the workbench folder", w.err)
	}
	return nil
}

func (w *world) theRendererIsLimited() error {
	const list = "Get, GetAll, Set, SetMany" // read a value, read everything, set one or several values
	typ := reflect.TypeOf(w.service())
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	want := strings.Split(list, ", ")
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		return fmt.Errorf("the renderer-facing configuration API offers %v, want %v", got, want)
	}
	return nil
}

func (w *world) theRendererConfigAnswerDoesNotShowThePath() error {
	all, err := w.service().GetAll(context.Background())
	if err != nil {
		return err
	}
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if strings.Contains(string(b), w.dir) {
		return fmt.Errorf("the answer contains the workbench folder")
	}
	return nil
}

func (w *world) theConfigServiceReportsToTheLog() error {
	w.cfgLogged = true
	return nil
}

func registerConfig(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^a config file containing:$`, w.aConfigFileContaining)
	sc.Step(`^a previous config file containing:$`, w.aConfigFileContaining)
	sc.Step(`^a config file with Windows line endings containing:$`, w.aConfigFileWithWindowsLineEndings)
	sc.Step(`^a (?:previous )?config file that is malformed by having (.+)$`, w.aMalformedConfigFile)
	sc.Step(`^no config file exists$`, w.noConfigFileExists)
	sc.Step(`^a new release config file containing:$`, w.aNewReleaseConfigFileContaining)
	sc.Step(`^no new release config file exists$`, w.noNewReleaseConfigFileExists)

	sc.Step(`^I read "([^"]*)" in section "([^"]*)"$`, w.iRead)
	sc.Step(`^I read the whole configuration$`, w.iReadTheWholeConfiguration)
	sc.Step(`^I load the configuration$`, w.iLoad)
	sc.Step(`^I load the configuration after the request was cancelled$`, w.iLoadAfterCancel)
	sc.Step(`^I load the configuration and save it again$`, w.iLoadAndSaveAgain)
	sc.Step(`^I save an empty document$`, w.iSaveAnEmptyDocument)
	sc.Step(`^I set "([^"]*)" in section "([^"]*)" to "([^"]*)"$`, w.iSet)
	sc.Step(`^I set these settings together:$`, w.iSetTogether)
	sc.Step(`^I set these settings together after the request was cancelled:$`, w.iSetTogetherAfterCancel)
	sc.Step(`^I set "([^"]*)" in section "([^"]*)" to a value containing a ([a-z ]+)$`, w.iSetToValueContaining)
	sc.Step(`^I set the extra paths of "(docker|podman)" to (a folder that exists|two folders that exist|a folder that does not exist|a relative folder|a folder name containing a quote|a folder name using a variable|a long list of folders)$`, w.iSetExtraPaths)
	sc.Step(`^I set "([^"]*)" in section "([^"]*)" to a text of (\d+) characters$`, w.iSetToValueOfLength)
	sc.Step(`^a config file where each of (\d+) keys repeats the previous one twice$`, w.anExponentialConfig)
	sc.Step(`^a config file where "([^"]*)" points at a key holding (\d+) characters$`, w.aLongReferencedValue)
	sc.Step(`^a config file with mode (\d{4}) containing:$`, w.aConfigFileWithMode)
	sc.Step(`^the config file mode is (\d{4})$`, w.theConfigFileModeIs)
	sc.Step(`^the config file is a symlink to a file containing:$`, w.aConfigFileBehindASymlink)
	sc.Step(`^the config file is still a symlink and its target holds "([^"]*)=([^"]*)" in section "([^"]*)"$`, func(k, v, sec string) error {
		return w.theConfigFileIsStillASymlinkHolding(k, sec, v)
	})
	sc.Step(`^a (stale|recent) temporary config file was left by an interrupted save$`, w.leftoverTemp)
	sc.Step(`^the workbench starts up$`, w.theWorkbenchStartsUp)
	sc.Step(`^the (stale|recent) temporary config file (still exists|is gone)$`, func(age, state string) error {
		return w.tempFileExists(age, state == "still exists")
	})
	sc.Step(`^the error message does not contain "([^"]*)"$`, w.theErrorDoesNotContain)
	sc.Step(`^the error message does not mention the workbench folder$`, w.theErrorDoesNotMentionTheFolder)
	sc.Step(`^the renderer is limited to reading a value, reading everything and setting one or several values$`, w.theRendererIsLimited)
	sc.Step(`^the renderer reads the whole configuration without learning where the file is$`, w.theRendererConfigAnswerDoesNotShowThePath)
	sc.Step(`^I set the key ("[^"]*") in section "([^"]*)" to "([^"]*)"$`, w.iSetQuotedKey)
	sc.Step(`^I merge the previous config into the new release layout$`, w.iMerge)

	sc.Step(`^the value of "([^"]*)" in section "([^"]*)" is "([^"]*)"$`, w.theValueIs)
	sc.Step(`^the key "([^"]*)" in section "([^"]*)" does not exist$`, w.theKeyDoesNotExist)
	sc.Step(`^no value is found$`, w.noValueIsFound)
	sc.Step(`^the key is reported as present$`, w.theKeyIsReportedAsPresent)
	sc.Step(`^section "([^"]*)" holds "([^"]*)" as "([^"]*)"$`, w.sectionHolds)
	sc.Step(`^the config file is unchanged$`, w.theConfigFileIsUnchanged)
	sc.Step(`^the config file contains no comments$`, w.theConfigFileContainsNoComments)
	sc.Step(`^the config file still does not exist$`, w.noConfigFileNowExists)

	sc.Step(`^the config file location is resolved for (\w+) in a (packaged|development) build$`, w.theConfigLocationIsResolved)
	sc.Step(`^the config file location is "([^"]*)"$`, w.theConfigLocationIs)
	sc.Step(`^the configuration service reports to the session log$`, w.theConfigServiceReportsToTheLog)
}
