//go:build !dev

package main

// devRoot is always empty in a build without the dev tag: the environment
// must not be able to move the config and log folders of a packaged app.
func devRoot() string { return "" }

// assetsRoot is empty: a packaged build reads the renderer from the tree
// embedded in the binary (assetSource), never from a folder.
func assetsRoot() string { return "" }

// devBrowserArgs is always empty: the environment must not be able to open
// a debugging port on a packaged app.
func devBrowserArgs() []string { return nil }

// devBuild is false in a build without the dev tag.
const devBuild = false

// devToolsEnabled is always false in a build without the dev tag. The Wails
// debug mode (every build without -tags production) turns the inspector on
// whatever this says, which devToolsProblem refuses at start-up.
const devToolsEnabled = false
