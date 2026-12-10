package cql

import (
	"context"
	"fmt"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
)

const defaultConnectTimeout = 5 * time.Second

// OpenGocql connects with the Apache Cassandra gocql v2 driver. This is the
// driver cqlai is built on; cqlai itself cannot be imported (internal/ only).
func OpenGocql(ctx context.Context, p ConnectParams) (Session, error) {
	timeout := defaultConnectTimeout
	if p.TimeoutMs > 0 {
		timeout = time.Duration(p.TimeoutMs) * time.Millisecond
	}
	cfg := gocql.NewCluster(p.Hosts...)
	cfg.Port = p.Port
	cfg.Keyspace = p.Keyspace
	cfg.ConnectTimeout = timeout
	cfg.Timeout = timeout
	if p.Username != "" {
		cfg.Authenticator = gocql.PasswordAuthenticator{Username: p.Username, Password: p.Password}
	}

	type outcome struct {
		s   *gocql.Session
		err error
	}
	// CreateSession takes no context; run it aside so ctx can abandon it.
	ch := make(chan outcome, 1)
	go func() {
		s, err := cfg.CreateSession()
		ch <- outcome{s, err}
	}()
	select {
	case o := <-ch:
		if o.err != nil {
			return nil, o.err
		}
		return &gocqlSession{s: o.s}, nil
	case <-ctx.Done():
		go func() {
			if o := <-ch; o.s != nil {
				o.s.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

type gocqlSession struct{ s *gocql.Session }

func (g *gocqlSession) Close() { g.s.Close() }

func (g *gocqlSession) Query(ctx context.Context, stmt string, maxRows int) (*Result, error) {
	iter := g.s.Query(stmt).IterContext(ctx)
	cols := iter.Columns()
	res := &Result{Columns: make([]string, len(cols)), Rows: [][]any{}}
	for i, c := range cols {
		res.Columns[i] = c.Name
	}
	for {
		m := make(map[string]any, len(cols))
		if !iter.MapScan(m) {
			break
		}
		if len(res.Rows) >= maxRows {
			res.Truncated = true
			break
		}
		row := make([]any, len(cols))
		for i, name := range res.Columns {
			row[i] = JSONSafe(m[name])
		}
		res.Rows = append(res.Rows, row)
	}
	if err := iter.Close(); err != nil {
		return nil, err
	}
	return res, nil
}

// JSONSafe maps driver values onto types that survive encoding/json
// unchanged in meaning (times as RFC 3339, everything exotic as a string).
func JSONSafe(v any) any {
	switch t := v.(type) {
	case nil, bool, string, int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, float32, float64:
		return t
	case []byte:
		return fmt.Sprintf("0x%x", t)
	case time.Time:
		return t.UTC().Format(time.RFC3339Nano)
	case fmt.Stringer:
		return t.String()
	default:
		return fmt.Sprint(t)
	}
}
