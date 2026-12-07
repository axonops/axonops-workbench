// Package credits reads the third-party credits and license texts the About
// dialog shows. The Electron renderer opened data/credits.db with
// better-sqlite3 and ran two parameterless SELECTs over it (credits and
// licenses); nothing else in the app reads SQLite at run time (the
// get_credits build script writes the file and stays a Node tool).
//
// Manager does the work for Go code: it opens one fixed, read-only database
// file chosen by the shell, lazily, with a busy timeout, and runs the two
// fixed queries under a timeout, a row cap and a byte cap. Service is the
// only type meant to be bound to the webview: Credits and Licenses. No SQL,
// no path and no parameter comes from the webview, so there is nothing to
// inject and no file to point it at.
//
// The database is a shipped asset, so it is opened with mode=ro and its
// journal mode is left alone: a WAL database would need -wal and -shm files
// next to it, which a read-only install folder cannot hold. Write-ahead
// logging only matters for databases the app writes; there are none.
//
// SQLite driver. The intended driver is modernc.org/sqlite (pure Go), which
// registers itself as "sqlite". It could not be fetched when this package was
// written (modernc.org and its dependencies were unreachable), so it is not in
// go.mod and nothing links it: Manager reports ErrUnavailable until a file
//
//	package credits
//
//	import _ "modernc.org/sqlite"
//
// is added and go mod tidy run. real_test.go (go test -tags modernc_sqlite)
// then checks the real driver: ordering, read-only, a non-database file and a
// locked database.
package credits
