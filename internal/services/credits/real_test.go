//go:build modernc_sqlite

package credits

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// These tests run against the real driver (go test -tags modernc_sqlite).

func makeDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credits.db")
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE credits (name TEXT NOT NULL UNIQUE, license TEXT NOT NULL, repository TEXT, content BLOB, static INTEGER DEFAULT 0, PRIMARY KEY(name))`,
		`CREATE TABLE licenses (code TEXT NOT NULL UNIQUE, name TEXT, content BLOB, PRIMARY KEY(code))`,
		`INSERT INTO credits (name, license, repository, content) VALUES ('b','MIT','r','text b'), ('a','MIT','r','text a'), ('c','Apache','r','text c')`,
		`INSERT INTO licenses VALUES ('Apache2','Apache 2.0','full text')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestReal_ReadsAndOrders(t *testing.T) {
	m := New(makeDB(t))
	defer m.Close()
	got, err := m.Credits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Name != "c" || got[1].Name != "a" || got[2].Name != "b" || got[0].Content != "text c" {
		t.Fatalf("got %+v", got)
	}
	l, err := m.Licenses(context.Background())
	if err != nil || len(l) != 1 || l[0].Content != "full text" {
		t.Fatalf("got %+v, %v", l, err)
	}
}

func TestReal_ReadOnly(t *testing.T) {
	path := makeDB(t)
	m := New(path)
	defer m.Close()
	db, err := m.handle()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM credits`); err == nil {
		t.Fatal("write succeeded on the read-only handle")
	}
}

func TestReal_NotADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credits.db")
	if err := writeFile(path, "this is not sqlite, just text padded out to be longer than a header "+string(make([]byte, 200))); err != nil {
		t.Fatal(err)
	}
	m := New(path)
	defer m.Close()
	if _, err := m.Credits(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestReal_LockedDatabaseIsBusy(t *testing.T) {
	path := makeDB(t)
	locker, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()
	conn, err := locker.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), `BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	m := New(path, WithLimits(Limits{BusyTimeout: 100 * time.Millisecond, Timeout: 5 * time.Second}))
	defer m.Close()
	start := time.Now()
	if _, err := m.Credits(context.Background()); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("not bounded by the busy timeout")
	}
}

func writeFile(path, s string) error       { return osWriteFile(path, []byte(s)) }
func osWriteFile(p string, b []byte) error { return os.WriteFile(p, b, 0o600) }
