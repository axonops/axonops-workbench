package ipc

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// hostTargets are the application-shell facilities a "host:<name>" target may
// name. The set is closed on purpose: a handler that needs something new from
// the shell adds it here, where a reviewer sees it.
var hostTargets = map[string]bool{
	"lifecycle":  true, // the start-up handshake between the intro and main windows
	"window":     true, // show, maximise, close, full screen and focus of a window
	"quit":       true, // ends the application
	"app":        true, // facts about the build
	"theme":      true, // the operating system's colour scheme
	"stage":      true, // picked files kept in memory for the page
	"terminate":  true, // the app-terminating flow: quit, restart and the close button
	"protection": true, // screenshot and recording protection of a window
	"badge":      true, // the number on the app's icon
	"box":        true, // a native message box
	"tunnels":    true, // the Go-only label API of the SSH tunnel manager
	"opener":     true, // the operating system's handler for a link or a preview file
	"webview":    true, // a window that shows a remote page and has no IPC
}

// CheckTargets returns a problem for every target of every spec that does not
// name something real. A "<package>.Service.<Method>" target must name an
// exported method of the service type registered under that package name in
// services; a "host:<name>" target must be one of the closed set of shell
// facilities.
func CheckTargets(specs []Spec, services map[string]reflect.Type) []string {
	var problems []string
	for _, s := range specs {
		for _, t := range s.Targets {
			if p := checkTarget(t, services); p != "" {
				problems = append(problems, fmt.Sprintf("%s: target %q %s", s.Channel, t, p))
			}
		}
	}
	sort.Strings(problems)
	return problems
}

func checkTarget(target string, services map[string]reflect.Type) string {
	if name, ok := strings.CutPrefix(target, HostTarget); ok {
		if !hostTargets[name] {
			return "is not a known host facility"
		}
		return ""
	}
	parts := strings.Split(target, ".")
	if len(parts) != 3 || parts[1] != "Service" {
		return "is not <package>.Service.<Method>"
	}
	typ, ok := services[parts[0]]
	if !ok {
		return "names a package with no bound service"
	}
	if _, ok := typ.MethodByName(parts[2]); !ok {
		return "names a method the service does not have"
	}
	return ""
}
