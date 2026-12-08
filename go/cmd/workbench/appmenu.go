package main

import "github.com/wailsapp/wails/v3/pkg/application"

// hasApplicationMenu says whether the build shows an application menu. The
// Electron app removed it (Menu.setApplicationMenu(null)), so Windows and
// Linux have none: Wails only draws one in a window that asks for it
// (UseApplicationMenu or a window menu), and neither window here does. On
// macOS the menu bar belongs to the system and cannot be empty, and Wails
// would fill it with its default File, View, Window and Help menus; a minimal
// one keeps the standard shortcuts working (Cmd+Q, Cmd+H, and Cmd+X/C/V/A in
// the text fields).
func hasApplicationMenu(goos string) bool { return goos == "darwin" }

// setApplicationMenu installs the macOS menu: the app menu (About, Services,
// Hide, Quit) and the Edit menu, nothing else.
func setApplicationMenu(app *application.App, goos string) {
	if !hasApplicationMenu(goos) {
		return
	}
	m := app.Menu.New()
	m.AddRole(application.AppMenu)
	m.AddRole(application.EditMenu)
	app.Menu.SetApplicationMenu(m)
}
