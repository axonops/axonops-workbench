package ipc

import (
	"context"
	"os/user"
	"runtime"
	"runtime/debug"
	"strings"
)

// AppInfo answers what the About dialog and the snippet author default need
// from the platform, which the renderer read from process.versions and
// os.userInfo():
//
//	app:info -> {go, wails, os, arch, user}
//
// A value that is not known is an empty text.
const AppInfo = "app:info"

// appInfo is the answer of AppInfo.
type appInfo struct {
	Go    string `json:"go"`
	Wails string `json:"wails"`
	OS    string `json:"os"`
	Arch  string `json:"arch"`
	User  string `json:"user"`
}

func init() { RegisterGroup("appinfo", appInfoGroup) }

func appInfoGroup(*Deps) []Entry { return appInfoEntries(readBuildInfo, currentUser) }

func readBuildInfo() (*debug.BuildInfo, bool) { return debug.ReadBuildInfo() }

func currentUser() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

func appInfoEntries(build func() (*debug.BuildInfo, bool), who func() (string, error)) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: AppInfo, Kind: KindInvoke, Windows: []string{WindowMain},
			Targets: []string{HostTarget + "app"},
			Note:    "Go and Wails versions, OS, architecture and the OS user name; what is not known is an empty text",
		}, func(context.Context, Call, None) (Result, error) {
			info := appInfo{Go: strings.TrimPrefix(runtime.Version(), "go"), OS: runtime.GOOS, Arch: runtime.GOARCH}
			if bi, ok := build(); ok && bi != nil {
				for _, dep := range bi.Deps {
					if dep.Path == "github.com/wailsapp/wails/v3" {
						if dep.Replace != nil {
							dep = dep.Replace
						}
						info.Wails = strings.TrimPrefix(dep.Version, "v")
						break
					}
				}
			}
			// A user name is only a default for a field the person can edit.
			if name, err := who(); err == nil {
				info.User = name
			}
			return Result{Value: info}, nil
		}),
	}
}
