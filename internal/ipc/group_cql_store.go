package ipc

import (
	"bufio"
	"context"
	"errors"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/axonops/axonops-workbench/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/internal/services/docker"
	"github.com/axonops/axonops-workbench/internal/services/logging"
)

// storedConnection is what the CQL channels need of a saved connection: its
// cqlsh.rc text, its tunnel file and the ciphertexts of its credentials.
type storedConnection struct {
	CQLSHRC string
	SSH     *sshFile
	Secrets map[string]string
	// Vault is where the username and password are read from, when they are.
	Vault *vaultInfo

	// Where the connection is kept, so a credential read from a legacy file can
	// be put back. Empty for a connection that is not kept in a workspace.
	WorkspaceID string
	ID          string
	Folder      string

	// x expands the ${NAME} placeholders of this connection's text for the call
	// at hand (see group_cql_vars.go). Nil leaves text as it is.
	x *expander
}

// ErrAstraUnsupported is returned for a DataStax Astra DB connection saved by
// the Electron release ("scb" in connections.json). Astra DB is not supported.
var ErrAstraUnsupported = errors.New("ipc: DataStax Astra DB connections are not supported")

// connectionSource finds a saved connection by workspace and connection ID.
type connectionSource interface {
	stored(ctx context.Context, workspaceID, connectionID string) (storedConnection, error)
}

func (s *connectionStore) stored(ctx context.Context, workspaceID, connectionID string) (storedConnection, error) {
	if !connectionIDRe.MatchString(connectionID) {
		return storedConnection{}, ErrConnectionNotFound
	}
	list, err := s.list(ctx, listConnections{WorkspaceID: workspaceID})
	if err != nil {
		return storedConnection{}, err
	}
	for _, v := range list {
		if v.Info.ID == connectionID && v.SCB {
			return storedConnection{}, ErrAstraUnsupported
		}
		if v.Info.ID == connectionID {
			return storedConnection{CQLSHRC: v.CQLSHRC, SSH: v.SSH, Secrets: v.Info.Secrets, Vault: v.Info.vaultSource(), WorkspaceID: workspaceID, ID: connectionID, Folder: v.Folder}, nil
		}
	}
	return storedConnection{}, ErrConnectionNotFound
}

// projectLister is the part of docker.Service the sandbox lookup uses.
type projectLister interface {
	Projects(ctx context.Context) ([]docker.Project, error)
}

// sandboxSource answers for the local clusters, which are not saved
// connections: the cluster is on this machine at the Cassandra port of its
// project, with no credentials. Anything else goes to the saved connections.
type sandboxSource struct {
	inner    connectionSource
	projects projectLister
}

func (s sandboxSource) stored(ctx context.Context, workspaceID, connectionID string) (storedConnection, error) {
	if workspaceID != sandboxWorkspaceID {
		if s.inner == nil {
			return storedConnection{}, ErrConnectionNotFound
		}
		return s.inner.stored(ctx, workspaceID, connectionID)
	}
	list, err := s.projects.Projects(ctx)
	if err != nil {
		return storedConnection{}, ErrConnectionNotFound
	}
	for _, p := range list {
		if p.Folder == connectionID && p.Ports.Cassandra > 0 {
			return storedConnection{CQLSHRC: "[connection]\nhostname = 127.0.0.1\nport = " + strconv.Itoa(p.Ports.Cassandra) + "\n"}, nil
		}
	}
	return storedConnection{}, ErrConnectionNotFound
}

// rcTarget is where a connection's cqlsh.rc says to connect.
type rcTarget struct {
	Host     string
	Port     int
	TLS      bool
	Validate bool

	// The [ssl] files of cqlsh.rc: certfile is the CA, usercert and userkey are
	// the client certificate and key. Electron kept the path of each there.
	CAFile, CertFile, KeyFile string

	// ConnectTimeout and RequestTimeout are the [connection] timeouts in
	// whole seconds; zero means the option is absent or unusable.
	ConnectTimeout, RequestTimeout int

	// Ignored names the options of the file that this build does not apply,
	// as section.key, sorted and without values.
	Ignored []string
}

var errRCTarget = errors.New("ipc: connection has no usable host")

// parseRC reads the few cqlsh.rc options a session needs. cqlsh.rc is an INI
// file: [section] headers, key = value lines, ; or # comments.
func parseRC(text string) (rcTarget, error) { return parseRCWith(text, nil) }

// parseRCWith is parseRC with the ${NAME} placeholders of the values it reads
// expanded by expand (nil leaves them). An expansion error is returned as it
// is, and only for a value that is read.
func parseRCWith(text string, expand func(string) (string, error)) (rcTarget, error) {
	t := rcTarget{Port: 9042, Validate: true}
	ignored := map[string]bool{}
	section := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 4096), maxCQLSHRC)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == ';' || line[0] == '#' {
			continue
		}
		if line[0] == '[' && line[len(line)-1] == ']' {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			k, v, ok = strings.Cut(line, ":")
		}
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		if expand != nil && rcUsed(section, k) {
			var err error
			if v, err = expand(v); err != nil {
				return rcTarget{}, err
			}
		}
		switch {
		case section == "connection" && k == "hostname":
			t.Host = v
		case section == "connection" && k == "port":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 65535 {
				return rcTarget{}, errRCTarget
			}
			t.Port = n
		case section == "connection" && k == "ssl":
			t.TLS = strings.EqualFold(v, "true")
		case section == "ssl" && k == "validate":
			t.Validate = !strings.EqualFold(v, "false")
		case section == "ssl" && k == "certfile":
			t.CAFile = v
		case section == "ssl" && k == "usercert":
			t.CertFile = v
		case section == "ssl" && k == "userkey":
			t.KeyFile = v
		case section == "connection" && k == "connect_timeout":
			if t.ConnectTimeout = rcSeconds(v); t.ConnectTimeout == 0 {
				ignored[section+"."+k] = true
			}
		case section == "connection" && (k == "request_timeout" || k == "client_timeout"):
			n := rcSeconds(v)
			switch {
			case n == 0:
				ignored[section+"."+k] = true
			case k == "request_timeout" || t.RequestTimeout == 0:
				t.RequestTimeout = n
			}
		case rcIgnorable(section, k):
			ignored[section+"."+k] = true
		}
	}
	for name := range ignored {
		t.Ignored = append(t.Ignored, name)
	}
	sort.Strings(t.Ignored)
	if sc.Err() != nil || t.Host == "" {
		return rcTarget{}, errRCTarget
	}
	return t, nil
}

// rcUsed says whether a session reads this option of cqlsh.rc.
func rcUsed(section, key string) bool {
	switch section {
	case "connection":
		return key == "hostname" || key == "port" || key == "ssl" ||
			key == "connect_timeout" || key == "request_timeout" || key == "client_timeout"
	case "ssl":
		return key == "validate" || key == "certfile" || key == "usercert" || key == "userkey"
	}
	return false
}

// maxRCTimeoutSeconds bounds a timeout read from cqlsh.rc; the session layer
// caps it further.
const maxRCTimeoutSeconds = 3600

// rcSeconds reads a cqlsh.rc timeout (a number of seconds, fractions rounded
// up). It returns 0 for anything that is not a usable positive finite number.
func rcSeconds(v string) int {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || f <= 0 || f > maxRCTimeoutSeconds {
		return 0
	}
	return int(math.Ceil(f))
}

// rcIgnoredSections are the sections of cqlsh.rc whose options a session does
// not apply. Only the option names of these sections are ever reported, and
// only when they are plain names.
var rcIgnoredSections = map[string]bool{
	"cql": true, "ui": true, "csv": true, "tracing": true, "certfiles": true,
	"preconnect": true, "postconnect": true, "copy": true, "copy-to": true,
	"copy-from": true, "connection": true,
}

var rcOptionName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// rcIgnorable says whether the option is one this build knowingly does not
// apply. Options read elsewhere are not reported.
func rcIgnorable(section, key string) bool {
	if !rcIgnoredSections[section] || !rcOptionName.MatchString(key) {
		return false
	}
	if section == "connection" {
		return key != "hostname" && key != "port" && key != "ssl"
	}
	return true
}

// applyRC gives a connect request the options of cqlsh.rc that the session
// layer honours.
func applyRC(req *cqlai.ConnectRequest, t rcTarget) {
	req.ConnectTimeoutSeconds = t.ConnectTimeout
	req.RequestTimeoutSeconds = t.RequestTimeout
}

// noteIgnored records, once per call, which options of the file were not
// applied. The line holds option names only.
func (h *cqlHandlers) noteIgnored(ctx context.Context, t rcTarget) {
	if h.logger == nil || len(t.Ignored) == 0 {
		return
	}
	_ = h.logger.Add(ctx, logging.Entry{Type: "warn", Log: "cqlsh.rc options not applied: " + strings.Join(t.Ignored, ", ")})
}
