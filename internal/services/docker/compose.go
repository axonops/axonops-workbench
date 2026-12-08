package docker

import (
	"fmt"
	"strconv"
	"strings"
)

// composeFile is the file name inside a project folder.
const composeFile = "docker-compose.yml"

// axonopsHostPort is the host port of the AxonOps dashboard in the template.
// The Electron template had placeholders for a random one, but the template
// that shipped had a literal port and the replacement never matched, so every
// project got this one; the behaviour is kept. See the follow-up in doc.go.
const axonopsHostPort = 33787

const composeHead = `services:
`

const composeOpenSearch = `  opensearch:
    image: opensearchproject/opensearch:2.18.0
    restart: unless-stopped
    environment:
      - discovery.type=single-node
      - OPENSEARCH_JAVA_OPTS=-Xms256m -Xmx256m
      - DISABLE_INSTALL_DEMO_CONFIG=true
      - DISABLE_SECURITY_PLUGIN=true
    volumes:
      - opensearch:/usr/share/opensearch/data
    healthcheck:
      test:
        - CMD
        - curl
        - '-sSf'
        - '-k'
        - 'http://127.0.0.1:9200'
      interval: 10s
      timeout: 5s
      start_period: 30s
      retries: 50
`

const composeAxonOps = `  axon-server:
    depends_on:
      opensearch:
        condition: service_healthy
    image: registry.axonops.com/axonops-public/axonops-docker/axon-server:latest
    pull_policy: always
    environment:
      - SEARCH_DB_HOSTS=http://opensearch:9200
    healthcheck:
      test:
        - CMD
        - curl
        - '-sf'
        - 127.0.0.1:8080
      interval: 10s
      timeout: 5s
      start_period: 10s
      retries: 5
  axon-dash:
    restart: unless-stopped
    depends_on:
      axon-server:
        condition: service_healthy
    image: registry.axonops.com/axonops-public/axonops-docker/axon-dash:latest
    pull_policy: always
    environment:
      - AXONSERVER_PRIVATE_ENDPOINTS=http://axon-server:8080
    ports:
      - '127.0.0.1:%d:3000'
    healthcheck:
      test:
        - CMD
        - curl
        - '-sf'
        - 127.0.0.1:3000
      interval: 10s
      timeout: 5s
      start_period: 10s
      retries: 5
`

const composeNode = `  cassandra-%[1]d:
    image: registry.axonops.com/axonops-public/axonops-docker/cassandra:%[3]s
    hostname: cassandra-%[1]d
    restart: unless-stopped
    volumes:
      - cassandra-%[1]d:/var/lib/cassandra
    environment:
      - CASSANDRA_CLUSTER_NAME=sandbox-cluster
      - CASSANDRA_SEEDS=cassandra-0
      - CASSANDRA_ENDPOINT_SNITCH=GossipingPropertyFileSnitch
      - CASSANDRA_DC=dc1
      - CASSANDRA_RACK=rack0
      - CASSANDRA_BROADCAST_RPC_ADDRESS=127.0.0.1
      - CASSANDRA_NATIVE_TRANSPORT_PORT=%[2]d
      - MAX_HEAP_SIZE=256m
      - HEAP_NEWSIZE=50m
      - AXON_AGENT_SERVER_HOST=axon-server
      - AXON_AGENT_SERVER_PORT=1888
      - AXON_AGENT_ORG=sandbox
      - AXON_AGENT_TLS_MODE=none
      - AXON_AGENT_LOG_OUTPUT=file
    ports:
      - '127.0.0.1:%[2]d:%[2]d'
    healthcheck:
      test:
        - CMD
        - nc
        - '-z'
        - 127.0.0.1
        - '%[2]d'
      interval: 10s
      timeout: 5s
      retries: 50
      start_period: 60s
`

// composeYAML renders the project file: the OpenSearch service, the AxonOps
// services (unless left out), one Cassandra service per port with the image
// of the given Cassandra version, and the volumes. Node 0 uses ports[0]. When AxonOps is left out the Electron app
// removed axon-dash, axon-server and "elasticsearch", but the template's
// service is named opensearch, so that one stayed (and its volume); this is
// kept, see the follow-up in doc.go.
func composeYAML(installAxonOps bool, version string, ports []int) string {
	var b strings.Builder
	b.WriteString(composeHead)
	b.WriteString(composeOpenSearch)
	if installAxonOps {
		fmt.Fprintf(&b, composeAxonOps, axonopsHostPort)
	}
	for i, p := range ports {
		fmt.Fprintf(&b, composeNode, i, p, version)
	}
	b.WriteString("volumes:\n  opensearch:\n")
	for i := range ports {
		fmt.Fprintf(&b, "  cassandra-%d:\n", i)
	}
	return b.String()
}

// composePorts reads the host port of the first entry under `ports` of the
// axon-dash and cassandra-0 services, as the Electron app did (the part
// before the first colon of the first entry). A service or a port that is not
// there gives 0.
func composePorts(data []byte) Ports {
	return Ports{
		AxonOps:   firstHostPort(data, "axon-dash"),
		Cassandra: firstHostPort(data, "cassandra-0"),
	}
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

func firstHostPort(data []byte, service string) int {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	inServices := false
	svcIndent := -1
	inService := false
	blockIndent := -1
	inPorts := false
	portsIndent := -1
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		ind := indentOf(raw)
		if ind == 0 {
			inServices = t == "services:"
			inService, inPorts, svcIndent = false, false, -1
			continue
		}
		if !inServices {
			continue
		}
		if svcIndent < 0 {
			svcIndent = ind
		}
		if ind == svcIndent {
			inService = t == service+":"
			inPorts = false
			blockIndent = -1
			continue
		}
		if !inService {
			continue
		}
		if blockIndent < 0 {
			blockIndent = ind
		}
		if inPorts {
			if ind > portsIndent || (ind == portsIndent && strings.HasPrefix(t, "-")) {
				if strings.HasPrefix(t, "-") {
					return hostPort(strings.TrimSpace(t[1:]))
				}
				continue
			}
			return 0
		}
		if ind == blockIndent && t == "ports:" {
			inPorts = true
			portsIndent = ind
		}
	}
	return 0
}

// hostPort extracts the host side of a short port entry: "p:c", "ip:p:c",
// with optional quotes. A range or an unreadable entry gives 0.
func hostPort(entry string) int {
	if i := strings.Index(entry, " #"); i >= 0 {
		entry = entry[:i]
	}
	entry = strings.Trim(strings.TrimSpace(entry), `'"`)
	parts := strings.Split(entry, ":")
	var host string
	switch len(parts) {
	case 2:
		host = parts[0]
	case 3:
		host = parts[1]
	default:
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(host))
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}
