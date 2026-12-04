package ipc

import (
	"bufio"
	"context"
	"errors"
	"strconv"
	"strings"
)

// storedConnection is what the CQL channels need of a saved connection: its
// cqlsh.rc text, its tunnel file and the ciphertexts of its credentials.
type storedConnection struct {
	CQLSHRC string
	SSH     *sshFile
	Secrets map[string]string
}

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
		if v.Info.ID == connectionID && !v.SCB {
			return storedConnection{CQLSHRC: v.CQLSHRC, SSH: v.SSH, Secrets: v.Info.Secrets}, nil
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
}

var errRCTarget = errors.New("ipc: connection has no usable host")

// parseRC reads the few cqlsh.rc options a session needs. cqlsh.rc is an INI
// file: [section] headers, key = value lines, ; or # comments.
func parseRC(text string) (rcTarget, error) {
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
		}
	}
	if sc.Err() != nil || t.Host == "" {
		return rcTarget{}, errRCTarget
	}
	return t, nil
}
