package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// boundServices is the whole of what the webview can call: the one ipc
// service. The services behind it (config, keychain, files, crypto, ...) are
// reached through the channel registry only, where each channel names the
// windows that may use it, the payload it takes and the time it may run. Wails
// has no per-method or per-window rule of its own for a bound service, so a
// service bound here would be open to every method from every page.
//
// Nothing else may be bound in a packaged build; services_test.go checks it.
// A probe build adds its own reporting service (see probe.go).
func boundServices(svc *ipc.Service) []application.Service {
	return []application.Service{application.NewService(svc)}
}

// bindServices binds them to the app. The ipc service is made after the app
// because the docker manager must not exist before a second instance has
// exited (see main.go).
func bindServices(app *application.App, svc *ipc.Service) {
	for _, s := range boundServices(svc) {
		app.RegisterService(s)
	}
}
