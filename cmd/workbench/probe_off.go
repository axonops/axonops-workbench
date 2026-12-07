//go:build !probe

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// probeBuild is true only in a binary made with -tags probe. The shim keeps
// its diagnostics off window otherwise.
const probeBuild = false

// extraShims are scripts served under /shim/ in addition to the embedded
// ones. A build without the probe tag has none.
var extraShims = map[string]string{}

// pageHeadExtra is added to the injected scripts of every page.
const pageHeadExtra = ""

// installProbe does nothing in a build without the probe tag.
func installProbe(*application.App) {}

// probeResult is nil in a build without the probe tag.
func probeResult() error { return nil }
