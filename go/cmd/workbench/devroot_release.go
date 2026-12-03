//go:build !dev

package main

// devRoot is always empty in a build without the dev tag: the environment
// must not be able to move the config and log folders of a packaged app.
func devRoot() string { return "" }
