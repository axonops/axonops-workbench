package ipc

import (
	"context"
	"sync"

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

// Window names used by the application shell.
const (
	WindowMain  = "main"
	WindowIntro = "intro"
)

// Host is what the application shell gives the channel handlers: delivery of
// messages to a window and control of the windows. cmd/workbench implements
// it with Wails; tests use a fake.
type Host interface {
	// Push delivers a message from Go to the listeners of one window.
	Push(window, channel string, payload any) error
	// Show makes a window visible.
	Show(window string)
	// Maximise maximises a window.
	Maximise(window string)
	// Close destroys a window.
	Close(window string)
	// ToggleFullscreen switches a window in or out of full screen.
	ToggleFullscreen(window string)
	// IsFocused reports whether a window has the focus.
	IsFocused(window string) bool
	// Quit ends the application.
	Quit()
	// IsDarkMode reports whether the operating system theme is dark.
	IsDarkMode() bool
	// Minimise minimises a window.
	Minimise(window string)
	// Hide hides a window without closing it.
	Hide(window string)
	// Relaunch starts a new instance of the app, which waits for this one to
	// end before it takes the single-instance lock. The arguments are those of
	// this process; nothing comes from a page.
	Relaunch() error
	// SetBadge sets the number on the app's icon, where the platform has one
	// (macOS); elsewhere it does nothing. Zero clears it.
	SetBadge(count int)
	// SetContentProtection keeps a window out of screenshots and screen
	// recordings, where the platform can; elsewhere it does nothing.
	SetContentProtection(window string, on bool)
	// ShowMessageBox shows a native message box over a window and calls
	// onClose with the index of the button that was picked. It returns once
	// the box is shown, not when it closes; onClose is not called when the box
	// is dismissed without a pick. The box is already validated.
	ShowMessageBox(window string, box MessageBox, onClose func(button int)) error
	// ShowContextMenu pops a native menu up in a window at a point (in the
	// window's own coordinates) and calls onSelect with the item the person
	// picks. It returns once the menu is shown, not when it closes; onSelect is
	// never called if nothing is picked. The items are already validated.
	ShowContextMenu(window string, items []MenuItem, x, y int, onSelect func(MenuItem)) error
}

// MessageBox is a native message box. Kind is one of "none", "info",
// "warning", "error" and "question"; it only changes the icon.
type MessageBox struct {
	Kind    string
	Title   string
	Message string
	Buttons []string
}

// MenuItem is one entry of a context menu. A menu is built from data only:
// what a click does is the push of Event with Payload to the window, and
// Event is one of an allowlist (see group_contextmenu.go).
type MenuItem struct {
	Label     string
	Separator bool
	Disabled  bool
	// Event and Payload are what a click pushes. Both are empty for a
	// separator, a submenu and a label that does nothing.
	Event   string
	Payload map[string]any
	// Role is one of cut, copy, paste and selectAll: the shell runs the
	// webview's editing command on a click and pushes nothing.
	Role    string
	Submenu []MenuItem
}

// AppFormat says how the app was packaged, for the update check.
type AppFormat struct {
	DevMode      bool
	LinuxSnap    string
	LinuxFlatpak string
}

// Deps is everything the channel groups may use. The services are the
// facades, not the Managers behind them, so a group cannot reach a path, a key
// or a store the services keep to themselves. They are not bound to the
// webview: the ipc Service is the only bound service, and a channel's Spec is
// the only way a page reaches one of these. Every service is here from the start so that adding a group
// needs no change to the code that builds Deps.
type Deps struct {
	Host Host
	// ExtraResourcesPath is what the renderer is told the extra-resources
	// path is. Empty is sent as null, as a development run of the Electron
	// app did.
	ExtraResourcesPath string
	AppFormat          AppFormat

	Config   *config.Service
	Logging  *logging.Service
	Crypto   *crypto.Service
	Keychain *keychain.Service
	Files    *files.Service
	// Roots is the Go-only part of the files manager that workspaces in
	// folders the user chose need. Without it only the default location works.
	Roots     RootRegistry
	SSHTunnel *sshtunnel.Service
	// TunnelLabels is the Go-only part of the tunnel manager that names a
	// tunnel after the page's ID for the test or session it serves. Without it
	// tunnels are opened unnamed and ssh-tunnel:terminate and
	// ssh-tunnel:update find nothing.
	TunnelLabels TunnelLabels
	// LegacyFiles reads the key and certificate files that connections saved by
	// the Electron app name by path. Without it such a path is not read.
	LegacyFiles *legacyfile.Reader
	Credits     *credits.Service
	CQL         *cqlai.Service
	// CQLTransfer runs COPY and reads the files of a file run for the CQL
	// sessions. It is Go-only, not part of the bound service. Without it
	// COPY and SOURCE answer a fixed "not available" text.
	CQLTransfer *cqlai.Transfer
	// Vault reads the credentials of a connection that takes them from Vault
	// or OpenBao; without it such a connection is refused.
	Vault     *vault.Manager
	Docker    *docker.Service
	Transform *transform.Service
	// ToolPaths keeps the extra folders of the containers tool; without it the
	// settings:tool-paths channels fail.
	ToolPaths *toolpaths.Service
	// AISettings keeps the AI query mode's provider, models, URLs and API
	// keys; without it the settings:ai channels fail.
	AISettings *aisettings.Service
	// Scripts keeps and runs the programs a person approved for a saved
	// connection; without it the scripts channels fail.
	Scripts   *scripts.Service
	MachineID *machineid.Service
	// Biometric answers the settings:biometric channels; without it the check
	// is reported unavailable. CredentialGate is the Go-only check run before
	// saved credentials are used; without it they are used as before.
	Biometric      *biometric.Service
	CredentialGate CredentialGate
	// Updater answers updater:check; without it the channel fails.
	Updater *updater.Service

	// Launcher starts the system handler for a link or a preview file; the
	// operating system's own is used when it is nil.
	Launcher Launcher

	// Webviews opens the windows of webview:open; without it the channel
	// fails. WebviewSources overrides where the allowed addresses are read
	// from (the saved connections and local clusters when nil).
	Webviews       WebviewWindows
	WebviewSources WebviewSources

	// MinimiseOnClose makes the main window's close button minimise it (macOS).
	MinimiseOnClose bool

	termMu    sync.Mutex
	term      *Terminator
	boxMu     sync.Mutex
	boxes     map[string]*struct{}
	openMu    sync.Mutex
	openState *opener
	stageMu   sync.Mutex
	stage     *fileStage

	webviewMu    sync.Mutex
	webviewState *webviewState
}

// WindowResolver names the window a bound call came from.
type WindowResolver func(ctx context.Context) string
