// Command workbench is the Wails shell for AxonOps Workbench.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/axonops/axonops-workbench/internal/httpclient"
	"github.com/axonops/axonops-workbench/internal/ipc"
	"github.com/axonops/axonops-workbench/internal/services/aisettings"
	"github.com/axonops/axonops-workbench/internal/services/biometric"
	"github.com/axonops/axonops-workbench/internal/services/config"
	"github.com/axonops/axonops-workbench/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/internal/services/credits"
	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/docker"
	"github.com/axonops/axonops-workbench/internal/services/files"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
	"github.com/axonops/axonops-workbench/internal/services/legacyfile"
	"github.com/axonops/axonops-workbench/internal/services/logging"
	"github.com/axonops/axonops-workbench/internal/services/machineid"
	"github.com/axonops/axonops-workbench/internal/services/scripts"
	"github.com/axonops/axonops-workbench/internal/services/sshtunnel"
	"github.com/axonops/axonops-workbench/internal/services/toolpaths"
	"github.com/axonops/axonops-workbench/internal/services/transform"
	"github.com/axonops/axonops-workbench/internal/services/updater"
	"github.com/axonops/axonops-workbench/internal/services/vault"
)

// devRootEnv points at the source tree for development runs; it is only read
// in builds made with -tags dev (see devRoot). When unset, or in any other
// build, the process behaves as a packaged build.
const devRootEnv = "AXONOPS_WORKBENCH_ROOT"

// singleInstanceID names the lock that keeps one app per user.
const singleInstanceID = "com.axonops.workbench.cassandra"

// linuxProgramName is the name of the desktop entry (without .desktop).
const linuxProgramName = "axonops-workbench"

func main() {
	// Answered before anything else is made: no window, lock or service.
	if res, ok := cliCheck(os.Args[1:], packageVersion); ok {
		res.write(os.Stdout, os.Stderr)
		os.Exit(res.code)
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	// A restarted instance waits here for the one that started it to end.
	waitForRelaunchParent()
	assets, err := assetSource()
	if err != nil {
		return err
	}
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
	seedConfig(context.Background(), store)
	upgradeConfig(context.Background(), store)
	if _, err := store.SweepStaleTemp(); err != nil {
		_ = logMgr.AddLog(context.Background(), "error", "Error in process configuration. Details: "+err.Error())
	}

	// The OS keychain store reads any service, the RSA key pair included, so
	// it only backs the crypto Manager and the keychain facade.
	keys := newKeyStore()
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
	// A workspace folder the user picks must not reach the configuration
	// (settings, host keys) that the built-in roots leave out.
	fileMgr, err := files.NewManager(roots, files.WithProtected(filepath.Dir(cfgPath)), files.WithDisplayHome(home))
	if err != nil {
		return err
	}

	// SSH tunnels: readyTimeout and forwardTimeout come from the config, a
	// private key file is read through a dialog grant, and host keys are
	// pinned on first use in a file next to the config (not in a files root).
	// Tunnels are closed when the app exits.
	sshMgr := sshtunnel.NewManager(
		sshtunnel.NewFileHostKeys(knownHostsPath(cfgPath)),
		sshtunnel.WithConfig(store),
		sshtunnel.WithKeyReader(fileMgr),
		sshtunnel.WithLogger(logMgr),
	)
	defer sshMgr.Shutdown()

	// Vault and OpenBao: the leases handed out for connections are ended when
	// their sessions close and, for any still open, when the app exits, after
	// the sessions are closed (deferred first, so it runs last).
	vaultMgr := vault.NewManager()
	defer vaultMgr.Shutdown()

	// CQL sessions: cqlai is called in-process. Credentials come per call or
	// from the keychain slot of a saved connection, a tunnel is named by ID,
	// and TLS files arrive as content or dialog grants, or are read once from
	// the paths an earlier version saved (see LegacyFiles below).
	// Sessions are closed when the app exits.
	// The driver keeps its config and TLS key files in a folder of its own,
	// outside every files root: the webview can read and write the roots.
	cqlDriver, _, closeCQLDriver, err := newCQLDriver(roots)
	if err != nil {
		return err
	}
	defer closeCQLDriver()
	// Every request to an AI provider goes through the application's client,
	// so the proxy and CA settings apply to them. An unusable CA bundle does
	// not stop the app: it is logged and every AI request fails with it, as
	// update checks do.
	aiHTTP, err := httpclient.NewClientOrFailing(httpclient.Options{KeepAlives: true})
	if err != nil {
		_ = logMgr.AddLog(context.Background(), "error", "The HTTP client for AI providers could not be made; AI requests will fail. Details: "+err.Error())
	}
	aiSettingsMgr := aisettings.NewManager(store, keys, aisettings.WithProber(aiProber{probe: cqlai.NewAIProbe(), client: aiHTTP}),
		aisettings.WithLog(func(ctx context.Context, msg string) { _ = logMgr.AddLog(ctx, "error", msg) }))
	cqlMgr := cqlai.NewManager(
		cqlDriver,
		cqlai.WithTunnels(tunnelPorts{m: sshMgr}),
		cqlai.WithSecrets(keys),
		cqlai.WithGrants(fileMgr),
		cqlai.WithLogger(logMgr),
		cqlai.WithAIConfig(aiConfigOf(aiSettingsMgr, aiHTTP)),
		cqlai.WithAIDiagnose(aiDiagnoseOf(aiSettingsMgr)),
	)
	defer cqlMgr.Shutdown()
	cqlTransfer := cqlai.NewTransfer(cqlMgr, fileMgr, cqlai.TransferLimits{})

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

	// The facades below are not bound to the webview: only the ipc service
	// is (see services.go), and it reaches them through its channel registry.
	// The Stores and Managers (paths, merge, keys) stay in Go.
	frames := &frameSources{}
	external := &externalSet{}
	assetHandler := newAssetHandlerSrc(assets, shimFS, serviceName(), frames)
	cfgSvc := config.NewService(store)
	// Extra folders for the containers tool are picked in a folder dialog and
	// stored here, never taken from the page. A folder the webview can write
	// to (a files root, the folder of the config) would let it choose the
	// program that is run; the docker service checks again when it looks.
	toolPathsSvc := toolpaths.NewService(toolpaths.NewManager(
		toolpaths.WithConfig(store),
		toolpaths.WithFolders(fileMgr),
		toolpaths.WithGuard(func(dir string) bool {
			return docker.InsideRoots(runtime.GOOS, append(fileMgr.RootDirs(), filepath.Dir(cfgPath)), dir)
		}),
	))
	aiSettingsSvc := aisettings.NewService(aiSettingsMgr)
	logSvc := logging.NewService(logMgr)
	cryptoSvc := crypto.NewService(cryptoMgr)
	keychainSvc := keychain.NewService(keys)
	sshSvc := sshtunnel.NewService(sshMgr)
	creditsSvc := credits.NewService(creditsMgr)
	cqlSvc := cqlai.NewService(cqlMgr)
	transformSvc := transform.NewService(transformMgr)

	// The terminator is made with the IPC deps below, before Run.
	var quit quitGate
	var second secondInstance
	app := application.New(application.Options{
		Name:       "AxonOps Workbench",
		ShouldQuit: quit.shouldQuit,
		// The program name is the Wayland app_id and the X11 class name; it
		// matches packaging/linux/axonops-workbench.desktop (file name and
		// StartupWMClass) so the window groups with its launcher and icon.
		Linux:   application.LinuxOptions{ProgramName: linuxProgramName},
		Windows: application.WindowsOptions{AdditionalBrowserArgs: devBrowserArgs()},
		// One instance per user. A second launch exits inside New, before
		// the local clusters are touched: otherwise it would take down
		// clusters the first instance is using. The ID is the one of the
		// Electron build. The first instance brings its window forward, as
		// the Electron app's second-instance handler did.
		SingleInstance: &application.SingleInstanceOptions{UniqueID: singleInstanceID, OnSecondInstanceLaunch: second.launched},
		// The deferred closes below cover a normal return of Run; this also
		// covers a quit the platform handles itself. Both are idempotent.
		OnShutdown: func() {
			cqlMgr.Shutdown()
			vaultMgr.Shutdown()
			sshMgr.Shutdown()
			transformMgr.Shutdown()
			if dockerMgr != nil {
				dockerMgr.Shutdown()
			}
			_ = creditsMgr.Close()
		},
		Assets: application.AssetOptions{Handler: assetHandler, Middleware: application.ChainMiddleware(func(next http.Handler) http.Handler { return refuseExternal(next, external) }, guardRuntime)},
	})
	second.set(app)
	setApplicationMenu(app, runtime.GOOS)
	watchReopen(app, &second, runtime.GOOS)
	if err := devToolsProblem(devBuild, app.Env.Info().Debug); err != nil {
		return err
	}
	watchForgedPushes(app, func(sender string) {
		_ = logMgr.AddLog(context.Background(), "error", "A page emitted the ipc:push event; it was ignored. Window: "+sanitizeLog(sender))
	})
	// The dialogs need the app.
	fileMgr.SetDialogs(wailsDialogs{app: app})
	filesSvc := files.NewService(fileMgr)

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
	dockerSvc := docker.NewService(dockerMgr)

	// The IPCRenderer compatibility layer: the one bound service, in front of
	// the services above and made last because it needs all of them.
	host := &wailsHost{app: app}
	watchTheme(app, host)
	// Programs a person approved to run before and after a saved connection
	// (see internal/services/scripts). They are picked with a dialog grant,
	// kept in the config folder, which the page cannot write, and refused
	// inside any folder the webview can write to.
	scriptsSvc := scripts.NewService(scripts.NewManager(
		scripts.WithDir(filepath.Dir(cfgPath)),
		scripts.WithFiles(fileMgr),
		scripts.WithGuard(func(dir string) bool {
			return docker.InsideRoots(runtime.GOOS, append(fileMgr.RootDirs(), filepath.Dir(cfgPath)), dir)
		}),
		scripts.WithConfirm(ipc.NewConfirmer(host)),
		scripts.WithLogger(logMgr),
	))
	// Touch ID before saved credentials are used, when the person turned it
	// on. The switch sits in the keychain, outside the slots the page reaches.
	bioMgr := biometric.NewManager(keys, biometric.Platform())
	deps := &ipc.Deps{
		Host:            host,
		MinimiseOnClose: runtime.GOOS == "darwin",
		AppFormat:       ipc.AppFormat{DevMode: !packaged, LinuxSnap: firstEnv("SNAP", "SNAP_REVISION"), LinuxFlatpak: os.Getenv("FLATPAK_ID")},
		Config:          cfgSvc,
		Logging:         logSvc,
		Crypto:          cryptoSvc,
		Keychain:        keychainSvc,
		Files:           filesSvc,
		Roots:           fileMgr,
		SSHTunnel:       sshSvc,
		TunnelLabels:    sshMgr,
		LegacyFiles: legacyfile.New(legacyfile.WithProtected(func() []string {
			return append(fileMgr.RootDirs(), filepath.Dir(cfgPath))
		})),
		Credits:        creditsSvc,
		CQL:            cqlSvc,
		CQLTransfer:    cqlTransfer,
		Vault:          vaultMgr,
		Docker:         dockerSvc,
		Transform:      transformSvc,
		ToolPaths:      toolPathsSvc,
		AISettings:     aiSettingsSvc,
		Scripts:        scriptsSvc,
		MachineID:      machineid.NewService(),
		Biometric:      biometric.NewService(bioMgr),
		CredentialGate: bioMgr,
		Updater:        updater.NewService(updater.New()),
		Webviews:       &wailsWebviews{app: app, ext: external},
	}
	// Only for the page to show the default workspaces folder.
	deps.ExtraResourcesPath = dataBase(roots)
	frames.set(deps.WebviewFrameSources)
	reg, err := ipc.NewRegistry(deps)
	if err != nil {
		return err
	}
	// Swept after the registry: the workspace folders the user chose are
	// roots only once it restored them.
	if _, err := fileMgr.SweepStaleTemp(context.Background()); err != nil {
		_ = logMgr.AddLog(context.Background(), "error", "Error sweeping temporary files. Details: "+err.Error())
	}
	ipcSvc := ipc.NewService(reg, ipc.WithWindowResolver(callingWindow))
	bindServices(app, ipcSvc)
	term := deps.Terminator()
	quit.set(term)
	mainWin := newWindows(app, term)
	// Read once the app runs and the window exists, in the background with the
	// keychain's own time limit, so a keychain prompt never holds the window
	// back.
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go applySavedContentProtection(context.Background(), runtime.GOOS, keychainSvc,
			func(on bool) { mainWin.SetContentProtection(on) },
			func(msg string) { _ = logMgr.AddLog(context.Background(), "error", msg) })
	})
	installProbe(app)
	if err := app.Run(); err != nil {
		return err
	}
	return probeResult()
}

// firstEnv returns the first of the named environment variables that is set.
func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}
