//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/services/logging"
)

// sessionLogger is created lazily so Given steps can first choose the clock,
// zone and folder.
func (w *world) sessionLogger() *logging.Manager {
	if w.logger == nil {
		clock := w.clock
		opts := []logging.Option{
			logging.WithLocation(w.loc),
			logging.WithClock(func() time.Time { return clock }),
		}
		if w.maxBytes > 0 {
			opts = append(opts, logging.WithMaxSessionBytes(w.maxBytes))
		}
		w.logger = logging.New(w.logDir, opts...)
	}
	return w.logger
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("bad time %q: %w", s, err)
	}
	return t, nil
}

func (w *world) theClockReads(s string) error {
	t, err := parseTime(s)
	if err != nil {
		return err
	}
	w.clock = t
	return nil
}

func (w *world) logTimesAreShownInUTCMinus(hours int) error {
	w.loc = time.FixedZone(fmt.Sprintf("UTC-%d", hours), -hours*3600)
	return nil
}

func (w *world) theLogFolderDoesNotExistYet() error {
	_, err := os.Stat(w.logDir)
	if err == nil {
		return fmt.Errorf("log folder %s already exists", w.logDir)
	}
	if !os.IsNotExist(err) {
		return err
	}
	return nil
}

// theLogFolderCannotBeCreated puts a regular file where a parent folder would
// have to be. Unlike chmod this also fails when the tests run as root.
func (w *world) theLogFolderCannotBeCreated() error {
	w.blocker = filepath.Join(w.dir, "not-a-folder")
	if err := os.WriteFile(w.blocker, []byte("x"), 0o644); err != nil {
		return err
	}
	w.logDir = filepath.Join(w.blocker, "logs")
	return nil
}

func (w *world) theLogFolderBecomesAvailable() error {
	return os.Remove(w.blocker)
}

func (w *world) iLog(message, logType string) error {
	return w.record(w.sessionLogger().AddLog(context.Background(), logType, message))
}

func (w *world) iLogAt(message, logType, at string) error {
	t, err := parseTime(at)
	if err != nil {
		return err
	}
	return w.record(w.sessionLogger().Add(context.Background(), logging.Entry{Date: t, Type: logType, Log: message}))
}

func (w *world) iLogAfterCancel(message, logType string) error {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return w.record(w.sessionLogger().AddLog(ctx, logType, message))
}

func (w *world) iLogNumberedAnytime(n int) error { return w.iLogNumbered(n) }

func (w *world) iLogNumbered(n int) error {
	for i := 1; i <= n; i++ {
		if err := w.sessionLogger().AddLog(context.Background(), "info", fmt.Sprintf("message %d", i)); err != nil {
			return fmt.Errorf("logging message %d: %w", i, err)
		}
	}
	return nil
}

func (w *world) iStartSession(id string) error {
	svc := w.sessionLogger()
	err := svc.Init(context.Background(), logging.InitData{ID: id})
	if err == nil {
		info, ierr := svc.Info(context.Background())
		if ierr != nil {
			return ierr
		}
		w.sessions = append(w.sessions, info.File)
	}
	return w.record(err)
}

func (w *world) currentFile() (string, error) {
	info, err := w.sessionLogger().Info(context.Background())
	if err != nil {
		return "", err
	}
	if info.File == "" {
		return "", fmt.Errorf("no session has started")
	}
	return filepath.Join(info.Folder, info.File), nil
}

func (w *world) readLines(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return lines(string(data)), nil
}

func (w *world) currentLines() ([]string, error) {
	p, err := w.currentFile()
	if err != nil {
		return nil, err
	}
	return w.readLines(p)
}

func compareLines(what string, got []string, want string) error {
	if w := lines(want); strings.Join(got, "\n") != strings.Join(w, "\n") {
		return fmt.Errorf("%s has:\n%s\nwant:\n%s", what, strings.Join(got, "\n"), strings.Join(w, "\n"))
	}
	return nil
}

func (w *world) theCurrentLogContains(doc *godog.DocString) error {
	got, err := w.currentLines()
	if err != nil {
		return err
	}
	return compareLines("the current session log", got, doc.Content)
}

func (w *world) theLogOfSessionContains(n int, doc *godog.DocString) error {
	got, err := w.sessionLines(n)
	if err != nil {
		return err
	}
	return compareLines(fmt.Sprintf("the log of session %d", n), got, doc.Content)
}

func (w *world) sessionLines(n int) ([]string, error) {
	if n < 1 || n > len(w.sessions) {
		return nil, fmt.Errorf("session %d was not started (%d started)", n, len(w.sessions))
	}
	return w.readLines(filepath.Join(w.logDir, w.sessions[n-1]))
}

func (w *world) theCurrentLogHasLines(want int) error {
	got, err := w.currentLines()
	if err != nil {
		return err
	}
	if len(got) != want {
		return fmt.Errorf("the current session log has %d lines, want %d", len(got), want)
	}
	return nil
}

func (w *world) theLogOfSessionHasLines(n, want int) error {
	got, err := w.sessionLines(n)
	if err != nil {
		return err
	}
	if len(got) != want {
		return fmt.Errorf("the log of session %d has %d lines, want %d", n, len(got), want)
	}
	return nil
}

func (w *world) theFirstLineEndsWith(suffix string) error {
	got, err := w.currentLines()
	if err != nil {
		return err
	}
	if len(got) == 0 || !strings.HasSuffix(got[0], suffix) {
		return fmt.Errorf("first line is %q, want it to end with %q", first(got), suffix)
	}
	return nil
}

func (w *world) theLastLineEndsWith(suffix string) error {
	got, err := w.currentLines()
	if err != nil {
		return err
	}
	if len(got) == 0 || !strings.HasSuffix(got[len(got)-1], suffix) {
		return fmt.Errorf("last line is %q, want it to end with %q", first(got[max(len(got)-1, 0):]), suffix)
	}
	return nil
}

func first(l []string) string {
	if len(l) == 0 {
		return "<no lines>"
	}
	return l[0]
}

func (w *world) theLogFolderExists() error {
	st, err := os.Stat(w.logDir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a folder", w.logDir)
	}
	return nil
}

func (w *world) theSessionInfoNamesTheFolder() error {
	info, err := w.sessionLogger().Info(context.Background())
	if err != nil {
		return err
	}
	if info.Folder != w.logDir {
		return fmt.Errorf("folder is %q, want %q", info.Folder, w.logDir)
	}
	return nil
}

func (w *world) theSessionInfoNamesNoFile() error {
	info, err := w.sessionLogger().Info(context.Background())
	if err != nil {
		return err
	}
	if info.File != "" {
		return fmt.Errorf("session file is %q, want none", info.File)
	}
	return nil
}

func (w *world) theSessionInfoNamesFileEndingWith(suffix string) error {
	info, err := w.sessionLogger().Info(context.Background())
	if err != nil {
		return err
	}
	if !strings.HasSuffix(info.File, suffix) {
		return fmt.Errorf("session file is %q, want a name ending with %q", info.File, suffix)
	}
	return nil
}

// theSessionFileIsInsideTheFolder checks that the file really sits directly in
// the log folder, whatever the session id looked like.
func (w *world) theSessionFileIsInsideTheFolder() error {
	info, err := w.sessionLogger().Info(context.Background())
	if err != nil {
		return err
	}
	if info.File == "" || info.File != filepath.Base(info.File) {
		return fmt.Errorf("session file name %q is empty or contains a path", info.File)
	}
	entries, err := os.ReadDir(info.Folder)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == info.File {
			return nil
		}
	}
	return fmt.Errorf("session file %q not found directly in %s", info.File, info.Folder)
}

func (w *world) thereAreSessionFiles(want int) error {
	entries, err := os.ReadDir(w.logDir)
	if err != nil {
		return err
	}
	if len(entries) != want {
		return fmt.Errorf("log folder holds %d files, want %d", len(entries), want)
	}
	return nil
}

func (w *world) theSessionFileIsDeleted() error {
	p, err := w.currentFile()
	if err != nil {
		return err
	}
	return os.Remove(p)
}

func (w *world) theLogFolderIsResolved(goos, build string) error {
	w.resolved = filepath.ToSlash(logging.ResolveDir(goos, build == "packaged", "/opt/workbench", "/home/testuser", "/home/testuser/.config"))
	return nil
}

func (w *world) theLogFolderIs(want string) error {
	if w.resolved != want {
		return fmt.Errorf("log folder is %q, want %q", w.resolved, want)
	}
	return nil
}

func (w *world) theSessionLogHasEntry(label string, want bool) error {
	got, err := w.currentLines()
	if err != nil {
		return err
	}
	has := false
	for _, l := range got {
		if strings.Contains(l, " "+label+"] ") {
			has = true
		}
	}
	if has != want {
		return fmt.Errorf("session log has a %s entry = %v, want %v; log:\n%s", label, has, want, strings.Join(got, "\n"))
	}
	return nil
}

// facade is what the webview can call. It is created once per scenario so its
// one-shot Init state survives between steps.
func (w *world) facade() *logging.Service {
	if w.svc == nil {
		w.svc = logging.NewService(w.sessionLogger())
	}
	return w.svc
}

// hostileMessages gives each named trick a concrete message.
var hostileMessages = map[string]string{
	"line feed":       "first\nsecond",
	"carriage return": "first\rsecond",
	"forged entry":    "ok\n[02-01-2024 03:04:05.7 ERROR] forged",
	"terminal escape": "a\x1b[2Jb",
	"line separator":  "first\u2028second",
}

func (w *world) theRendererLogs(message, logType string) error {
	return w.record(w.facade().Add(context.Background(), logging.Entry{Type: logType, Log: message}))
}

func (w *world) theRendererLogsHostile(kind, logType string) error {
	msg, ok := hostileMessages[kind]
	if !ok {
		return fmt.Errorf("unknown message kind %q", kind)
	}
	return w.theRendererLogs(msg, logType)
}

func (w *world) theRendererLogsClaiming(message, logType, at string) error {
	t, err := parseTime(at)
	if err != nil {
		return err
	}
	return w.record(w.facade().Add(context.Background(), logging.Entry{Date: t, Type: logType, Log: message}))
}

func (w *world) theRendererLogsLong(n int, logType string) error {
	return w.theRendererLogs(strings.Repeat("a", n), logType)
}

func (w *world) theRendererStartsSession(id string) error {
	err := w.facade().Init(context.Background(), logging.InitData{ID: id})
	if err == nil {
		info, ierr := w.sessionLogger().Info(context.Background())
		if ierr != nil {
			return ierr
		}
		w.sessions = append(w.sessions, info.File)
	}
	return w.record(err)
}

func (w *world) sessionsAreLimitedTo(n int) error {
	w.maxBytes = int64(n)
	return nil
}

func (w *world) theLastLineIsAboutTheLimit() error {
	got, err := w.currentLines()
	if err != nil {
		return err
	}
	n := 0
	for _, l := range got {
		if strings.Contains(l, "size limit reached") {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("the log mentions the size limit %d times, want once:\n%s", n, strings.Join(got, "\n"))
	}
	return nil
}

func (w *world) theCurrentLogIsSmallerThan(n int) error {
	p, err := w.currentFile()
	if err != nil {
		return err
	}
	st, err := os.Stat(p)
	if err != nil {
		return err
	}
	if st.Size() >= int64(n) {
		return fmt.Errorf("the session log has %d bytes, want fewer than %d", st.Size(), n)
	}
	return nil
}

func (w *world) anEarlierLogFileHolds(name, content string) error {
	return writeFile(filepath.Join(w.logDir, name), []byte(content))
}

func (w *world) theLogFileStillHolds(name, content string) error {
	b, err := os.ReadFile(filepath.Join(w.logDir, name))
	if err != nil {
		return err
	}
	if !strings.Contains(string(b), content) {
		return fmt.Errorf("%s no longer holds %q: %q", name, content, b)
	}
	return nil
}

func (w *world) aSymlinkInTheLogFolder(name, content string) error {
	w.linkTarget = filepath.Join(w.dir, "elsewhere", "target.txt")
	if err := writeFile(w.linkTarget, []byte(content)); err != nil {
		return err
	}
	if err := os.MkdirAll(w.logDir, 0o755); err != nil {
		return err
	}
	return os.Symlink(w.linkTarget, filepath.Join(w.logDir, name))
}

func (w *world) theLinkTargetStillHolds(content string) error {
	b, err := os.ReadFile(w.linkTarget)
	if err != nil {
		return err
	}
	if string(b) != content {
		return fmt.Errorf("the link target holds %q, want %q", b, content)
	}
	return nil
}

func (w *world) thePermissionsArePrivate() error {
	if runtime.GOOS == "windows" {
		return nil // permission bits are not meaningful there
	}
	st, err := os.Stat(w.logDir)
	if err != nil {
		return err
	}
	if st.Mode().Perm() != 0o700 {
		return fmt.Errorf("log folder mode is %04o, want 0700", st.Mode().Perm())
	}
	p, err := w.currentFile()
	if err != nil {
		return err
	}
	if st, err = os.Stat(p); err != nil {
		return err
	}
	if st.Mode().Perm() != 0o600 {
		return fmt.Errorf("log file mode is %04o, want 0600", st.Mode().Perm())
	}
	return nil
}

func (w *world) theRendererSeesOnlyTheFileName() error {
	info, err := w.facade().Info(context.Background())
	if err != nil {
		return err
	}
	b, err := json.Marshal(info)
	if err != nil {
		return err
	}
	if strings.Contains(string(b), w.dir) || strings.Contains(string(b), "folder") {
		return fmt.Errorf("session information shows the folder: %s", b)
	}
	return nil
}

func (w *world) theSessionLogDoesNotContain(text string) error {
	got, err := w.currentLines()
	if err != nil {
		return err
	}
	if strings.Contains(strings.Join(got, "\n"), text) {
		return fmt.Errorf("the session log contains %q", text)
	}
	return nil
}

func registerLogging(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the renderer logs "([^"]*)" as "([^"]*)"$`, w.theRendererLogs)
	sc.Step(`^the renderer logs a message with a (line feed|carriage return|forged entry|terminal escape|line separator) as "([^"]*)"$`, w.theRendererLogsHostile)
	sc.Step(`^the renderer logs "([^"]*)" as "([^"]*)" claiming it happened at "([^"]*)"$`, w.theRendererLogsClaiming)
	sc.Step(`^the renderer logs a message of (\d+) characters as "([^"]*)"$`, w.theRendererLogsLong)
	sc.Step(`^the renderer starts session "([^"]*)"$`, w.theRendererStartsSession)
	sc.Step(`^session logs are limited to (\d+) bytes$`, w.sessionsAreLimitedTo)
	sc.Step(`^the log mentions the size limit once$`, w.theLastLineIsAboutTheLimit)
	sc.Step(`^the current session log is smaller than (\d+) bytes$`, w.theCurrentLogIsSmallerThan)
	sc.Step(`^an earlier log file named "([^"]*)" holds "([^"]*)"$`, w.anEarlierLogFileHolds)
	sc.Step(`^the log file "([^"]*)" still holds "([^"]*)"$`, w.theLogFileStillHolds)
	sc.Step(`^a symlink named "([^"]*)" in the log folder points at a file holding "([^"]*)"$`, w.aSymlinkInTheLogFolder)
	sc.Step(`^the file behind the symlink still holds "([^"]*)"$`, w.theLinkTargetStillHolds)
	sc.Step(`^the log folder and the session file are private to the owner$`, w.thePermissionsArePrivate)
	sc.Step(`^the renderer asks for session information and sees only the file name$`, w.theRendererSeesOnlyTheFileName)
	sc.Step(`^the session log does not contain "([^"]*)"$`, w.theSessionLogDoesNotContain)
	sc.Step(`^the clock reads "([^"]*)"$`, w.theClockReads)
	sc.Step(`^log times are shown in UTC-(\d+)$`, w.logTimesAreShownInUTCMinus)
	sc.Step(`^the log folder does not exist yet$`, w.theLogFolderDoesNotExistYet)
	sc.Step(`^the log folder cannot be created$`, w.theLogFolderCannotBeCreated)
	sc.Step(`^the log folder becomes available$`, w.theLogFolderBecomesAvailable)

	sc.Step(`^I log "([^"]*)" as "([^"]*)"$`, w.iLog)
	sc.Step(`^I log "([^"]*)" as "([^"]*)" at "([^"]*)"$`, w.iLogAt)
	sc.Step(`^I log "([^"]*)" as "([^"]*)" after the request was cancelled$`, w.iLogAfterCancel)
	sc.Step(`^I log (\d+) numbered messages before the session starts$`, w.iLogNumbered)
	sc.Step(`^I log (\d+) numbered messages$`, w.iLogNumberedAnytime)
	sc.Step(`^I start session "([^"]*)"$`, w.iStartSession)
	sc.Step(`^the session file is deleted$`, w.theSessionFileIsDeleted)

	sc.Step(`^the current session log contains exactly these lines:$`, w.theCurrentLogContains)
	sc.Step(`^the log of session (\d+) contains exactly these lines:$`, w.theLogOfSessionContains)
	sc.Step(`^the current session log has (\d+) lines?$`, w.theCurrentLogHasLines)
	sc.Step(`^the log of session (\d+) has (\d+) lines?$`, w.theLogOfSessionHasLines)
	sc.Step(`^the first line of the current session log ends with "([^"]*)"$`, w.theFirstLineEndsWith)
	sc.Step(`^the last line of the current session log ends with "([^"]*)"$`, w.theLastLineEndsWith)
	sc.Step(`^the log folder exists$`, w.theLogFolderExists)
	sc.Step(`^there are (\d+) session log files$`, w.thereAreSessionFiles)
	sc.Step(`^the session information names the log folder$`, w.theSessionInfoNamesTheFolder)
	sc.Step(`^the session information names no session file$`, w.theSessionInfoNamesNoFile)
	sc.Step(`^the session information names a file ending with "([^"]*)"$`, w.theSessionInfoNamesFileEndingWith)
	sc.Step(`^the session file is inside the log folder$`, w.theSessionFileIsInsideTheFolder)

	sc.Step(`^the log folder is resolved for (\w+) in a (packaged|development) build$`, w.theLogFolderIsResolved)
	sc.Step(`^the log folder is "([^"]*)"$`, w.theLogFolderIs)

	sc.Step(`^the session log has an? (PROCESS|ERROR) entry$`, func(l string) error { return w.theSessionLogHasEntry(l, true) })
	sc.Step(`^the session log has no (PROCESS|ERROR) entry$`, func(l string) error { return w.theSessionLogHasEntry(l, false) })
}
