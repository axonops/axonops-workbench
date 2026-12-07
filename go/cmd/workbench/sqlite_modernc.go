//go:build modernc_sqlite

package main

// The About dialog's credits are read from data/credits.db through
// database/sql, and the pure-Go driver that registers "sqlite" is not linked
// by default (see internal/services/credits/doc.go): without it the credits
// report ErrUnavailable. A release build adds this file with
// -tags modernc_sqlite when modernc.org/sqlite is in the module graph
// (scripts/release.sh checks); the module is listed in the About credits and
// in the release's go-modules.txt.
import _ "modernc.org/sqlite"
