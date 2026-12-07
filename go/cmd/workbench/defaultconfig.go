package main

import (
	"context"
	_ "embed"
)

// defaultConfig is the app-config.cfg a first start begins with. It follows
// config/app-config.cfg of the source tree, with the licence notice not yet
// acknowledged and logging off (TestDefaultConfig_FollowsTheSourceTree).
//
//go:embed defaults/app-config.cfg
var defaultConfig []byte

type configSeeder interface {
	Seed(ctx context.Context, defaults []byte) (bool, error)
}

// seedConfig makes the config file on a first start. Failing to is not fatal:
// the store has logged it and the settings read as unavailable, as when the
// file was removed.
func seedConfig(ctx context.Context, s configSeeder) {
	_, _ = s.Seed(ctx, defaultConfig)
}

type configUpgrader interface {
	Upgrade(ctx context.Context, defaults []byte) (int, error)
}

// upgradeConfig adds the settings a newer release introduced to a config file
// an earlier one made, with their defaults and without touching any value the
// user has. It runs after seedConfig on every start and writes only when a key
// is missing. Failing to is not fatal: the store has logged it.
func upgradeConfig(ctx context.Context, s configUpgrader) {
	_, _ = s.Upgrade(ctx, defaultConfig)
}
