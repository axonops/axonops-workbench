// Command workbench is the Wails shell for AxonOps Workbench.
package main

import (
	"context"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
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

	logDir := logging.ResolveDir(runtime.GOOS, packaged, root, home, cfgDir)
	logMgr := logging.New(logDir)
	cfgPath := config.ResolvePath(runtime.GOOS, packaged, home, root)
	if err := ensureConfigDir(cfgPath); err != nil {
		return err
	}
	store := config.NewStore(cfgPath, logMgr)
	if _, err := store.SweepStaleTemp(); err != nil {
		_ = logMgr.AddLog(context.Background(), "error", "Error in process configuration. Details: "+err.Error())
	}

	// The OS keychain store reads any service, the RSA key pair included, so
	// it only backs the crypto Manager and the keychain facade.
	keys := keychain.NewStore()
	cryptoMgr := crypto.NewManager(keys, logMgr)

	// A private temp folder (0700) for the files service, replacing files the
	// renderer put straight into the shared system temp folder.
	// Folders left by runs that were killed are swept first.
	sweepStaleTempDirs(os.TempDir(), time.Now())
	tempDir, err := os.MkdirTemp("", tempPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)
	fileMgr, err := files.NewManager(files.DefaultRoots(runtime.GOOS, packaged, root, home, logDir, tempDir))
	if err != nil {
		return err
	}
	if _, err := fileMgr.SweepStaleTemp(context.Background()); err != nil {
		_ = logMgr.AddLog(context.Background(), "error", "Error sweeping temporary files. Details: "+err.Error())
	}

	// Only the narrow facades are bound to the webview. The Stores and
	// Managers (paths, merge, keys, any keychain service) stay in Go.
	app := application.New(application.Options{
		Name: "AxonOps Workbench",
		Services: []application.Service{
			application.NewService(config.NewService(store)),
			application.NewService(logging.NewService(logMgr)),
			application.NewService(crypto.NewService(cryptoMgr)),
			application.NewService(keychain.NewService(keys)),
		},
	})
	// The dialogs need the app, which needs the services, so the files
	// service is registered once the app exists.
	fileMgr.SetDialogs(wailsDialogs{app: app})
	app.RegisterService(application.NewService(files.NewService(fileMgr)))
	return app.Run()
}
