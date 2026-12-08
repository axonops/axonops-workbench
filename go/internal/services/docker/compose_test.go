package docker

import "testing"

func TestComposePorts(t *testing.T) {
	cases := []struct {
		name string
		text string
		want Ports
	}{
		{"generated", composeYAML(true, []int{41000, 41001}), Ports{AxonOps: axonopsHostPort, Cassandra: 41000}},
		{"without axonops", composeYAML(false, []int{41000}), Ports{Cassandra: 41000}},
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
