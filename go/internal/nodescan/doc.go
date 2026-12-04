// Package nodescan pins how much Node the renderer still uses (#1108).
//
// The renderer started out calling Node directly: require(), the fs-extra
// "FS" object's synchronous calls, and <webview> tags. Getting rid of them is
// done in slices, so this package counts them in the source and a test fails
// when a count goes above baseline.json. The baseline can only shrink.
//
// What is counted, per file, in renderer/ and custom_modules/renderer/ (not
// js/external, not node_modules, not dot folders):
//
//	require      calls of require(
//	fs_sync      calls of FS.<name>Sync(
//	go_ipc       uses of __goIPC (the Go build's branches, removed with Electron)
//	webview      <webview> tags and webview element references
//
// Lowering the baseline, after a change that removes uses:
//
//	go test ./internal/nodescan -run TestBaseline -update
//
// rewrites baseline.json with the current counts and refuses to raise any of
// them (-init writes the file from scratch, for the first creation only). A count that went up is a regression: remove the new use, or, if it
// is a deliberate transitional one, say so in the review and raise the number
// by editing baseline.json by hand. The issue is done when the baseline is
// empty.
package nodescan
