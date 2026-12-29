// Command seed creates the keyspace and table the e2e tests query, on the
// Cassandra node the e2e job starts (tests/e2e/cassandra/start-windows.sh).
//
// usage: go run ./tests/e2e/cassandra/seed [-host 127.0.0.1] [-port 9042]
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
)

// The rows the feature expects (tests/e2e/features/query.feature).
var statements = []string{
	`CREATE KEYSPACE IF NOT EXISTS e2e WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}`,
	`CREATE TABLE IF NOT EXISTS e2e.greetings (id int PRIMARY KEY, message text)`,
	`INSERT INTO e2e.greetings (id, message) VALUES (1, 'hello from cassandra')`,
}

func main() {
	host := flag.String("host", "127.0.0.1", "Cassandra host")
	port := flag.Int("port", 9042, "CQL port")
	wait := flag.Duration("wait", 2*time.Minute, "how long to retry the first connection")
	flag.Parse()

	if err := seed(*host, *port, *wait); err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
	fmt.Println("seed: e2e.greetings is ready")
}

func seed(host string, port int, wait time.Duration) error {
	cluster := gocql.NewCluster(host)
	cluster.Port = port
	cluster.Timeout = 30 * time.Second
	cluster.ConnectTimeout = 10 * time.Second

	// The CQL port opens a little before the node takes schema changes.
	var session *gocql.Session
	deadline := time.Now().Add(wait)
	for {
		var err error
		if session, err = cluster.CreateSession(); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("connect to %s:%d: %w", host, port, err)
		}
		time.Sleep(2 * time.Second)
	}
	defer session.Close()

	for _, stmt := range statements {
		if err := session.Query(stmt).Exec(); err != nil {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}
	return nil
}
