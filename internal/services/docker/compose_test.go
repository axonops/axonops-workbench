package docker

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestComposePorts(t *testing.T) {
	cases := []struct {
		name string
		text string
		want Ports
	}{
		{"generated", composeYAML(true, "5.0", 41002, []int{41000, 41001}), Ports{AxonOps: 41002, Cassandra: 41000}},
		{"without axonops", composeYAML(false, "5.0", 0, []int{41000}), Ports{Cassandra: 41000}},
		{"js-yaml style", "services:\n  axon-dash:\n    ports:\n      - '33787:3000'\n  cassandra-0:\n    ports:\n      - '54543:54543'\n", Ports{AxonOps: 33787, Cassandra: 54543}},
		{"same indent list", "services:\n  cassandra-0:\n    ports:\n    - \"7000:9042\"\n    - \"7001:9043\"\n", Ports{Cassandra: 7000}},
		{"ip prefix", "services:\n  cassandra-0:\n    ports:\n      - 127.0.0.1:7100:9042\n", Ports{Cassandra: 7100}},
		{"crlf", "services:\r\n  cassandra-0:\r\n    ports:\r\n      - '7200:1'\r\n", Ports{Cassandra: 7200}},
		{"comment", "services:\n  cassandra-0:\n    ports:\n      # note\n      - '7300:1' # x\n", Ports{Cassandra: 7300}},
		{"other service only", "services:\n  web:\n    ports:\n      - '80:80'\n", Ports{}},
		{"ports in healthcheck only", "services:\n  cassandra-0:\n    healthcheck:\n      ports:\n        - '1:1'\n", Ports{}},
		{"not a number", "services:\n  cassandra-0:\n    ports:\n      - 'abc:1'\n", Ports{}},
		{"out of range", "services:\n  cassandra-0:\n    ports:\n      - '70000:1'\n", Ports{}},
		{"range", "services:\n  cassandra-0:\n    ports:\n      - '7000-7010:7000-7010'\n", Ports{}},
		{"after services", "services:\n  web:\n    image: x\nvolumes:\n  cassandra-0:\n", Ports{}},
		{"empty", "", Ports{}},
		{"garbage", "\x00\xff:::\n- - -", Ports{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := composePorts([]byte(c.text)); got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestComposeUsesChosenCassandraVersion(t *testing.T) {
	e := newEnv(t)
	for _, v := range []string{"4.0", "4.1", "5.0"} {
		t.Run(v, func(t *testing.T) {
			p, err := e.m.Create(context.Background(), CreateRequest{CassandraVersion: v, Nodes: 2})
			if err != nil {
				t.Fatal(err)
			}
			data := e.readFile(p.Folder + "/" + composeFile)
			want := "image: registry.axonops.com/axonops-public/axonops-docker/cassandra:" + v + "\n"
			if n := strings.Count(data, want); n != 2 {
				t.Fatalf("%d nodes use %q, want 2:\n%s", n, strings.TrimSpace(want), data)
			}
		})
	}
}

func TestComposeAxonOpsPortIsPerCluster(t *testing.T) {
	e := newEnv(t)
	a, err := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.m.Create(context.Background(), CreateRequest{Nodes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if a.Ports.AxonOps == 0 || a.Ports.AxonOps == b.Ports.AxonOps {
		t.Fatalf("AxonOps ports %d and %d, want two distinct ports", a.Ports.AxonOps, b.Ports.AxonOps)
	}
	for _, p := range []Project{a, b} {
		data := e.readFile(p.Folder + "/" + composeFile)
		if want := fmt.Sprintf("- '127.0.0.1:%d:3000'", p.Ports.AxonOps); !strings.Contains(data, want) {
			t.Errorf("compose of %s lacks %s", p.Folder, want)
		}
		if p.Ports.AxonOps == p.Ports.Cassandra {
			t.Errorf("AxonOps and Cassandra share port %d", p.Ports.AxonOps)
		}
		if got, _ := e.m.Ports(context.Background(), p.Folder); got != p.Ports {
			t.Errorf("Ports = %+v, want %+v", got, p.Ports)
		}
	}
}

func TestComposeWithoutAxonOpsOmitsOpenSearch(t *testing.T) {
	text := composeYAML(false, "5.0", 0, []int{41000})
	for _, s := range []string{"opensearch", "  axon-server:", "  axon-dash:"} {
		if strings.Contains(text, s) {
			t.Errorf("compose without AxonOps mentions %q:\n%s", s, text)
		}
	}
	if !strings.Contains(text, "volumes:\n  cassandra-0:\n") {
		t.Errorf("volumes are wrong:\n%s", text)
	}
	with := composeYAML(true, "5.0", 41001, []int{41000})
	if !strings.Contains(with, "  opensearch:\n    image: opensearchproject/opensearch") || !strings.Contains(with, "volumes:\n  opensearch:\n") {
		t.Errorf("compose with AxonOps lacks opensearch:\n%s", with)
	}
}
