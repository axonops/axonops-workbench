package ipc

import "context"

// WindowLoaded is the one channel with no Electron counterpart. Electron's
// main process pushed "extra-resources-path" when the page finished loading;
// the shim sends this when the page's load event fires, so the push cannot
// arrive before the page's listeners exist.
const WindowLoaded = "ipc:window-loaded"

// ExtraResourcesPath is the push that follows WindowLoaded.
const ExtraResourcesPath = "extra-resources-path"

func init() { RegisterGroup("lifecycle", lifecycleGroup) }

func lifecycleGroup(d *Deps) []Entry {
	life := NewLifecycle(d.Host)
	return []Entry{
		Handle(Spec{
			Channel: "loaded", Kind: KindSend, Windows: []string{WindowIntro},
			Targets: []string{HostTarget + "lifecycle"},
			Replies: []string{"windows-shown"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			life.Loaded()
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: "initialized", Kind: KindSend, Windows: []string{WindowMain},
			Targets: []string{HostTarget + "lifecycle"},
			Replies: []string{"windows-shown"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			life.Initialized()
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: WindowLoaded, Kind: KindSend, Windows: []string{AnyWindow},
			Targets: []string{HostTarget + "window"},
			Replies: []string{ExtraResourcesPath},
		}, func(_ context.Context, c Call, _ None) (Result, error) {
			if c.Window != WindowMain {
				return Result{}, nil
			}
			var path any // null in a development run
			if d.ExtraResourcesPath != "" {
				path = d.ExtraResourcesPath
			}
			return Result{}, d.Host.Push(c.Window, ExtraResourcesPath, path)
		}),
		Handle(Spec{
			Channel: "options:actions:quit:init", Kind: KindSend, Windows: []string{WindowIntro},
			Targets: []string{HostTarget + "quit"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			d.Terminator().QuitNow()
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: "options:view:toggle-fullscreen", Kind: KindSend, Windows: []string{WindowMain},
			Targets: []string{HostTarget + "window"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			d.Host.ToggleFullscreen(WindowMain)
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: "window:focused", Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{HostTarget + "window"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			return Result{Value: d.Host.IsFocused(WindowMain)}, nil
		}),
		// The main window sends this whenever its modules have loaded; the
		// main process only acts on it in CLI mode, which the windowed app
		// does not have.
		Handle(Spec{
			Channel: "cli:ready", Kind: KindSend, Windows: []string{WindowMain},
			Note:    "accepted and ignored: there is no CLI mode",
			Targets: []string{HostTarget + "app"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: "check-app-format", Kind: KindInvoke, Windows: []string{WindowMain},
			Note:    "macOS and Windows store flags are always false",
			Targets: []string{HostTarget + "app"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			f := d.AppFormat
			// The store flags of the Electron build have no equivalent here.
			return Result{Value: map[string]any{
				"devMode":       f.DevMode,
				"macOSAppStore": false,
				"windowsStore":  false,
				"linuxSnap":     orFalse(f.LinuxSnap),
				"linuxFlatpak":  orFalse(f.LinuxFlatpak),
			}}, nil
		}),
		Handle(Spec{
			Channel: "theme:is-dark", Kind: KindSend, Windows: []string{WindowMain},
			Note:    "answers the request; PushTheme sends the same answer when the operating system theme changes",
			Targets: []string{HostTarget + "theme"},
			Replies: []string{"theme:is-dark"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			return Result{Replies: []Reply{{Channel: "theme:is-dark", Payload: d.Host.IsDarkMode()}}}, nil
		}),
		// The renderer builds paths for its own file access from this. It has
		// no file system any more (the files service is addressed by root
		// name), so it is told nothing: no install or home folder leaks.
		Handle(Spec{
			Channel: "app-path:get", Kind: KindInvoke, Windows: []string{WindowMain},
			Note:    "returns an empty string: the renderer has no file system to build paths for",
			Targets: []string{HostTarget + "window"},
		}, func(_ context.Context, _ Call, _ None) (Result, error) {
			return Result{Value: ""}, nil
		}),
	}
}

// PushTheme tells the main window whether the operating system theme is dark.
// The shell calls it when the system theme changes, as the Electron main
// process did on nativeTheme's "updated" event. It is a push, not a channel a
// page can call. A main window that does not exist yet is not an error: it
// asks with theme:is-dark when its page loads.
func PushTheme(h Host) {
	if h == nil {
		return
	}
	_ = h.Push(WindowMain, "theme:is-dark", h.IsDarkMode())
}

// orFalse is the value the Electron build reported for an unset environment
// variable.
func orFalse(s string) any {
	if s == "" {
		return false
	}
	return s
}
