//go:build production && (dev || probe)

package main

// A binary made with -tags production is the one that is shipped. The dev tag
// reads the renderer and the app root from the environment, and the probe tag
// binds a reporting service to every page; neither may be in it. This line
// does not compile, which is the point: build a shipped binary with
// `make -C go release`, a dev or probe one without the production tag.
var _ = the_production_tag_cannot_be_combined_with_the_dev_or_probe_tags
