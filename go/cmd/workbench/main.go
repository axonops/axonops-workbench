// Command workbench is the Wails shell for AxonOps Workbench.
package main

import (
	"context"
	"log"
	"os"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
	"github.com/axonops/axonops-workbench/go/internal/services/logging"
)

// devRootEnv points at the source tree for development runs; it is only read
// in builds made with -tags dev (see devRoot). When unset, or in any other
// build, the process behaves as a packaged build.
const devRootEnv = "AXONOPS_WORKBENCH_ROOT"

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	root := devRoot()
	packaged := root == ""

	logMgr := logging.New(logging.ResolveDir(runtime.GOOS, packaged, root, home, cfgDir))
	store := config.NewStore(config.ResolvePath(runtime.GOOS, packaged, home, root), logMgr)
	if _, err := store.SweepStaleTemp(); err != nil {
		_ = logMgr.AddLog(context.Background(), "error", "Error in process configuration. Details: "+err.Error())
	}

	// Only the narrow facades are bound to the webview. The Store and Manager
	// (paths, merge, dated entries) stay in Go.
	app := application.New(application.Options{
		Name: "AxonOps Workbench",
		Services: []application.Service{
			application.NewService(config.NewService(store)),
			application.NewService(logging.NewService(logMgr)),
		},
	})
	return app.Run()
}
