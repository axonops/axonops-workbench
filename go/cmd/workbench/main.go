// Command workbench is the Wails shell for AxonOps Workbench.
package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/services/config"
	"github.com/axonops/axonops-workbench/go/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/go/internal/services/credits"
	"github.com/axonops/axonops-workbench/go/internal/services/crypto"
	"github.com/axonops/axonops-workbench/go/internal/services/docker"
	"github.com/axonops/axonops-workbench/go/internal/services/files"
	"github.com/axonops/axonops-workbench/go/internal/services/keychain"
	"github.com/axonops/axonops-workbench/go/internal/services/logging"
	"github.com/axonops/axonops-workbench/go/internal/services/sshtunnel"
	"github.com/axonops/axonops-workbench/go/internal/services/transform"
)

// devRootEnv points at the source tree for development runs; it is only read
// in builds made with -tags dev (see devRoot). When unset, or in any other
// build, the process behaves as a packaged build.
const devRootEnv = "AXONOPS_WORKBENCH_ROOT"

// singleInstanceID names the lock that keeps one app per user.
const singleInstanceID = "com.axonops.workbench.cassandra"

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
	roots := files.DefaultRoots(runtime.GOOS, packaged, root, home, logDir, tempDir)
	fileMgr, err := files.NewManager(roots)
	if err != nil {
		return err
	}
	if _, err := fileMgr.SweepStaleTemp(context.Background()); err != nil {
		_ = logMgr.AddLog(context.Background(), "error", "Error sweeping temporary files. Details: "+err.Error())
	}

	// SSH tunnels: readyTimeout and forwardTimeout come from the config, a
	// private key file is only read through a dialog grant, and host keys are
	// pinned on first use in a file next to the config (not in a files root).
	// Tunnels are closed when the app exits.
	sshMgr := sshtunnel.NewManager(
		sshtunnel.NewFileHostKeys(knownHostsPath(cfgPath)),
		sshtunnel.WithConfig(store),
		sshtunnel.WithKeyReader(fileMgr),
		sshtunnel.WithLogger(logMgr),
	)
	defer sshMgr.Shutdown()

	// CQL sessions: cqlai is called in-process. Credentials come per call or
	// from the keychain slot of a saved connection, a tunnel is named by ID,
	// and TLS files arrive as content or dialog grants, never as paths.
	// Sessions are closed when the app exits.
	// The driver keeps its config and TLS key files in a folder of its own,
	// outside every files root: the webview can read and write the roots.
	cqlDriver, _, closeCQLDriver, err := newCQLDriver(roots)
	if err != nil {
		return err
	}
	defer closeCQLDriver()
	cqlMgr := cqlai.NewManager(
		cqlDriver,
		cqlai.WithTunnels(tunnelPorts{m: sshMgr}),
		cqlai.WithSecrets(keys),
		cqlai.WithGrants(fileMgr),
		cqlai.WithLogger(logMgr),
	)
	defer cqlMgr.Shutdown()

	// Work the Electron app ran in its hidden window: text diff, blob hex
	// conversion and the encrypted metadata files. A file is read only
	// through a dialog grant, and previews and blobs go through the files
	// service, so no path is taken from the webview. Opening a preview file
	// in the OS viewer is not part of this service.
	transformMgr := transform.NewManager(
		transform.WithGrants(fileMgr),
		transform.WithFiles(fileMgr),
		transform.WithSealer(cryptoMgr),
	)
	defer transformMgr.Shutdown()

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	creditsMgr := credits.New(creditsPath(packaged, root, filepath.Dir(exe)))
	defer creditsMgr.Close()

	// The local-cluster manager is made once the app exists (see below); the
	// shutdown hook reads it then.
	var dockerMgr *docker.Manager

	// Only the narrow facades are bound to the webview. The Stores and
	// Managers (paths, merge, keys, any keychain service) stay in Go.
	app := application.New(application.Options{
		Name: "AxonOps Workbench",
		// One instance per user. A second launch exits inside New, before
		// the local clusters are touched: otherwise it would take down
		// clusters the first instance is using. The ID is the one of the
		// Electron build.
		SingleInstance: &application.SingleInstanceOptions{UniqueID: singleInstanceID},
		// The deferred closes below cover a normal return of Run; this also
		// covers a quit the platform handles itself. Both are idempotent.
		OnShutdown: func() {
			cqlMgr.Shutdown()
			sshMgr.Shutdown()
			transformMgr.Shutdown()
			if dockerMgr != nil {
				dockerMgr.Shutdown()
			}
			_ = creditsMgr.Close()
		},
		Services: []application.Service{
			// A folder the webview can write to (a files root) cannot be added
			// to the folders searched for docker or podman.
			application.NewService(config.NewService(store, config.WithToolDirGuard(func(dir string) bool {
				return docker.InsideRoots(runtime.GOOS, fileMgr.RootDirs(), dir)
			}))),
			application.NewService(logging.NewService(logMgr)),
			application.NewService(crypto.NewService(cryptoMgr)),
			application.NewService(keychain.NewService(keys)),
			application.NewService(sshtunnel.NewService(sshMgr)),
			application.NewService(credits.NewService(creditsMgr)),
			application.NewService(cqlai.NewService(cqlMgr)),
			application.NewService(transform.NewService(transformMgr)),
		},
	})
	// The dialogs need the app, which needs the services, so the files
	// service is registered once the app exists.
	fileMgr.SetDialogs(wailsDialogs{app: app})
	app.RegisterService(application.NewService(files.NewService(fileMgr)))

	// Local clusters: the docker or podman CLI is run with arguments only,
	// the project folders live in the localclusters root of the files
	// service, and the webview names a project by its folder ID. Projects
	// this run started or saw running are stopped when the app exits. The
	// manager is made last, just before Run, so no early return above (and
	// no second instance) runs `down` on saved projects.
	dockerMgr = docker.NewManager(
		fileMgr,
		docker.WithConfig(store),
		docker.WithLogger(logMgr),
	)
	defer dockerMgr.Shutdown()
	app.RegisterService(application.NewService(docker.NewService(dockerMgr)))
	return app.Run()
}
