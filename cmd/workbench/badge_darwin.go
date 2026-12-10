//go:build darwin

package main

import (
	"log"
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/services/dock"
)

// SetBadge puts the number of open work areas on the dock icon; zero clears it.
// The dock service is used as a plain value and is not registered with the
// app: a registered service is bound to the webview, and the ipc service is the
// only one that may be (see services.go). A badge that cannot be set only
// costs the number on the icon, so a failure is logged and not reported.
func (h *wailsHost) SetBadge(count int) {
	d := dock.New()
	var err error
	if count <= 0 {
		err = d.RemoveBadge()
	} else {
		err = d.SetBadge(strconv.Itoa(count))
	}
	if err != nil {
		log.Printf("dock badge: %v", err)
	}
}
