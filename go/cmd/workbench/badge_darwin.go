//go:build darwin

package main

import (
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/services/dock"
)

// The dock service is used as a plain value and is not registered with the
// app: a registered service is bound to the webview, and the ipc service is the
// only one that may be (see services.go).
var dockBadge = dock.New()

// SetBadge puts the number of open work areas on the dock icon; zero clears it.
func (h *wailsHost) SetBadge(count int) {
	if count <= 0 {
		_ = dockBadge.RemoveBadge()
		return
	}
	_ = dockBadge.SetBadge(strconv.Itoa(count))
}
