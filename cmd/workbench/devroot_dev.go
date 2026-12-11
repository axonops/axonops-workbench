//go:build dev

package main

import (
	"errors"
	"os"
	"strconv"
)

// assetsEnv names the folder the renderer is served from in a development
// run. It defaults to the dev root; a test run points it at the source tree
// while the dev root is a scratch folder for the config and data.
const assetsEnv = "AXONOPS_WORKBENCH_ASSETS"

// devRoot points at the source tree for development runs. It only exists in
// builds made with -tags dev, so a packaged binary cannot be redirected by
// its environment.
func devRoot() string { return os.Getenv(devRootEnv) }

// assetsRoot is where the renderer, custom_modules and node_modules are read
// from. Packaged builds will embed them; that is not done yet.
func assetsRoot() string {
	if v := os.Getenv(assetsEnv); v != "" {
		return v
	}
	return devRoot()
}

// debugPortEnv opens the WebView2 DevTools protocol on a loopback port, for
// the Playwright tests that attach to the app on Windows. Other webviews
// ignore the argument.
const debugPortEnv = "AXONOPS_WORKBENCH_DEBUG_PORT"

// devBrowserArgs are extra WebView2 browser arguments for a development run.
func devBrowserArgs() []string {
	port, err := strconv.Atoi(os.Getenv(debugPortEnv))
	if err != nil || port < 1024 || port > 65535 {
		return nil
	}
	return []string{"--remote-debugging-port=" + strconv.Itoa(port)}
}

// devBuild is true in a build made with -tags dev.
const devBuild = true

// devToolsEnabled: the web inspector is for development runs only.
const devToolsEnabled = true

// assetSource reads the renderer from the folder assetsRoot names.
func assetSource() (assetSrc, error) {
	root := assetsRoot()
	if root == "" {
		return assetSrc{}, errors.New("a -tags dev build needs " + devRootEnv + " (or " + assetsEnv + ") set to the source tree")
	}
	return dirSrc(root), nil
}
