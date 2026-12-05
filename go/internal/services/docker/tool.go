package docker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Tool names. Anything but podman in the config means docker, as in the
// Electron app, which fell back to `docker compose`.
const (
	toolDocker = "docker"
	toolPodman = "podman"
)

const (
	cfgFeatures  = "features"
	cfgToolKey   = "containersManagementTool"
	cfgPathsSect = "containersManagementToolsPaths"

	maxExtraDirs   = 16
	maxExtraDirLen = 1024
)

// toolSpec is a resolved containers tool: the executable and the
// environment to run it with.
type toolSpec struct {
	name string
	bin  string
	// dir is the folder of bin, used as the working directory of probes.
	dir string
	env []string
}

// selectedTool reads the tool the user chose, on each call.
func (m *Manager) selectedTool(ctx context.Context) string {
	if m.cfg == nil {
		return toolDocker
	}
	v, found, err := m.cfg.Get(ctx, cfgFeatures, cfgToolKey)
	if err == nil && found && strings.TrimSpace(v) == toolPodman {
		return toolPodman
	}
	return toolDocker
}

// extraDirs reads the folders the user added for the tool (or any tool; the
// Electron app put both lists on the PATH). Entries that are not absolute
// folders are dropped.
func (m *Manager) extraDirs(ctx context.Context, tool string) []string {
	if m.cfg == nil {
		return nil
	}
	var dirs []string
	for _, k := range []string{tool, otherTool(tool)} {
		v, found, err := m.cfg.Get(ctx, cfgPathsSect, k)
		if err != nil || !found {
			continue
		}
		for _, d := range strings.Split(v, "|") {
			d = strings.Trim(strings.TrimSpace(d), `"`)
			if d == "" || len(d) > maxExtraDirLen || !filepath.IsAbs(d) || hasControl(d) {
				continue
			}
			if len(dirs) >= maxExtraDirs {
				return dirs
			}
			dirs = append(dirs, filepath.Clean(d))
		}
	}
	return dirs
}

func otherTool(t string) string {
	if t == toolPodman {
		return toolDocker
	}
	return toolPodman
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// defaultDirs are the places the tools are usually installed, which a GUI
// app does not always have on its PATH (the Electron app listed the same).
func defaultDirs(goos, tool string, getenv func(string) string) []string {
	switch goos {
	case "windows":
		name := strings.ToUpper(tool[:1]) + tool[1:]
		var dirs []string
		for _, base := range []string{getenv("ProgramFiles"), getenv("ProgramFiles(x86)"), getenv("ProgramW6432"), getenv("LOCALAPPDATA"), getenv("APPDATA")} {
			if base == "" {
				continue
			}
			dirs = append(dirs, filepath.Join(base, name))
			if tool == toolDocker {
				dirs = append(dirs, filepath.Join(base, name, name, "resources", "bin"))
			}
		}
		return dirs
	case "darwin":
		d := []string{"/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin", "/opt/homebrew/bin", "/opt/homebrew/sbin", "/opt/local/bin", "/opt/bin", "/usr/local/sbin", "/opt/" + tool + "/bin"}
		if h := getenv("HOME"); h != "" {
			d = append(d, filepath.Join(h, ".rd", "bin"), filepath.Join(h, "homebrew", "bin"))
		}
		return d
	default:
		return []string{"/usr/local/bin", "/usr/bin", "/bin", "/sbin", "/usr/sbin", "/opt/bin", "/opt/" + tool + "/bin", "/usr/local/sbin"}
	}
}

// searchDirs is the ordered list of folders to look for the tool in: the
// user's own, the PATH, the usual places. A folder that is, or resolves to,
// a place inside a files root is dropped: the webview can write there, so a
// program found there would be code of the webview's choosing.
func (m *Manager) searchDirs(ctx context.Context, tool string) []string {
	g := m.rootGuard()
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		if d == "" || !filepath.IsAbs(d) || seen[d] {
			return
		}
		seen[d] = true
		if g.denies(d) {
			return
		}
		dirs = append(dirs, d)
	}
	for _, d := range m.extraDirs(ctx, tool) {
		add(d)
	}
	for _, d := range filepath.SplitList(m.getenv("PATH")) {
		add(d)
	}
	for _, d := range m.defaultDirs(m.goos, tool, m.getenv) {
		add(d)
	}
	return dirs
}

// findExecutable returns the absolute path of name in dirs. Relative PATH
// entries (which would mean the current folder) are never used. A file whose
// real location is denied (a link into a files root) is skipped.
func findExecutable(goos, name string, dirs []string, g guard) (string, bool) {
	file := name
	if goos == "windows" {
		file += ".exe"
	}
	for _, d := range dirs {
		p := filepath.Join(d, file)
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if goos != "windows" && fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		if g.denies(p) {
			continue
		}
		return p, true
	}
	return "", false
}

// resolve finds the selected tool and builds its environment.
func (m *Manager) resolve(ctx context.Context) (toolSpec, error) {
	name := m.selectedTool(ctx)
	dirs := m.searchDirs(ctx, name)
	g := m.rootGuard()
	bin, ok := findExecutable(m.goos, name, dirs, g)
	if !ok {
		return toolSpec{name: name}, ErrNotInstalled
	}
	dir := filepath.Dir(bin)
	return toolSpec{name: name, bin: bin, dir: dir, env: m.environment(dir, g)}, nil
}

// envAllow lists the variables the tools need (the engine socket, the
// credential helpers, the user's home). Everything else, including secrets
// of the app's own environment, stays out.
var envAllow = map[string]bool{
	"HOME": true, "USER": true, "LOGNAME": true, "LANG": true, "LC_ALL": true,
	"TMPDIR": true, "TEMP": true, "TMP": true,
	"DOCKER_HOST": true, "DOCKER_CONTEXT": true, "DOCKER_CONFIG": true,
	"DOCKER_CERT_PATH": true, "DOCKER_TLS_VERIFY": true, "DOCKER_API_VERSION": true,
	"CONTAINER_HOST": true, "CONTAINER_CONNECTION": true,
	"XDG_RUNTIME_DIR": true, "XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true,
	"DBUS_SESSION_BUS_ADDRESS": true,
	// Podman pulls images itself, so it needs the proxy and CA settings.
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
	// Windows
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "COMSPEC": true,
	"PATHEXT": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true,
	"PROGRAMDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true,
	"PROGRAMW6432": true, "USERNAME": true, "HOMEDRIVE": true, "HOMEPATH": true,
}

// environment builds the environment of a tool process: the allowed
// variables, a PATH made of the folder of the tool and the system PATH
// (absolute entries outside the files roots; not the folders searched), and
// settings that keep the output plain. The agent socket is passed only when
// the engine is reached over ssh.
func (m *Manager) environment(binDir string, g guard) []string {
	var env []string
	viaSSH := strings.HasPrefix(m.getenv("DOCKER_HOST"), "ssh://")
	for _, kv := range m.environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		uk := strings.ToUpper(k)
		if envAllow[uk] || (uk == "SSH_AUTH_SOCK" && viaSSH) {
			env = append(env, kv)
		}
	}
	path := []string{binDir}
	for _, d := range filepath.SplitList(m.getenv("PATH")) {
		if d == "" || !filepath.IsAbs(d) || slices.Contains(path, d) || g.denies(d) {
			continue
		}
		path = append(path, d)
	}
	env = append(env,
		"PATH="+strings.Join(path, string(os.PathListSeparator)),
		"NO_COLOR=1",
		"COMPOSE_ANSI=never",
	)
	return env
}

// getenv reads one variable of the process environment, ignoring case on
// Windows.
func (m *Manager) getenv(k string) string {
	for _, kv := range m.environ() {
		name, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if name == k || (m.goos == "windows" && strings.EqualFold(name, k)) {
			return v
		}
	}
	return ""
}
