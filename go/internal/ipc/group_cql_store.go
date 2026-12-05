package ipc

import (
	"bufio"
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/axonops/axonops-workbench/go/internal/services/docker"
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

// ErrSCBUnsupported is returned for a connection that uses a secure connection
// bundle, which the CQL service cannot open.
var ErrSCBUnsupported = errors.New("ipc: secure connection bundles are not supported")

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
			return storedConnection{}, ErrSCBUnsupported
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
		}
	}
	if sc.Err() != nil || t.Host == "" {
		return rcTarget{}, errRCTarget
	}
	return t, nil
}

// rcUsed says whether a session reads this option of cqlsh.rc.
func rcUsed(section, key string) bool {
	switch section {
	case "connection":
		return key == "hostname" || key == "port" || key == "ssl"
	case "ssl":
		return key == "validate" || key == "certfile" || key == "usercert" || key == "userkey"
	}
	return false
}
