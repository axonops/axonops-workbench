//go:build probe && !dev

package main

// A probe binary reads probe flags, uses an in-memory keychain and binds a
// reporting service to every page. It must never be built without the dev
// tag, which is what tells a reader (and a release script) it is not a
// product. Build it with -tags 'dev probe': the line below does not compile
// otherwise.
var _ = the_probe_build_needs_the_dev_tag__build_with_tags_dev_probe
