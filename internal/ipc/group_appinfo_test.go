package ipc

import (
	"errors"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func fakeBuild(deps ...*debug.Module) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Deps: deps}, true }
}

func fakeUser(name string, err error) func() (string, error) {
	return func() (string, error) { return name, err }
}

func TestAppInfo_AnswersWhatTheBuildKnows(t *testing.T) {
	svc := serviceOf(t, WindowMain, appInfoEntries(
		fakeBuild(&debug.Module{Path: "example.com/other", Version: "v9.9.9"}, &debug.Module{Path: "github.com/wailsapp/wails/v3", Version: "v3.1.0"}),
		fakeUser("sam", nil)))
	got := mustInvoke(t, svc, AppInfo, ``).(appInfo)
	if got.Wails != "3.1.0" || got.User != "sam" || got.OS != runtime.GOOS || got.Arch != runtime.GOARCH || got.Go == "" || got.Go[0] == 'g' {
		t.Fatalf("%+v", got)
	}
}

func TestAppInfo_UnknownValuesAreEmptyAndNoErrorLeaks(t *testing.T) {
	for name, build := range map[string]func() (*debug.BuildInfo, bool){
		"no build info": func() (*debug.BuildInfo, bool) { return nil, false },
		"no wails":      fakeBuild(),
	} {
		t.Run(name, func(t *testing.T) {
			svc := serviceOf(t, WindowMain, appInfoEntries(build, fakeUser("", errors.New("/etc/passwd: secret"))))
			got := mustInvoke(t, svc, AppInfo, ``).(appInfo)
			if got.Wails != "" || got.User != "" {
				t.Fatalf("%+v", got)
			}
			if s := asJSON(t, got); strings.Contains(s, "secret") {
				t.Fatalf("%s", s)
			}
		})
	}
}

func TestAppInfo_OnlyTheMainWindowWithNoPayload(t *testing.T) {
	intro := serviceOf(t, WindowIntro, appInfoEntries(fakeBuild(), fakeUser("u", nil)))
	if _, err := invoke(t, intro, AppInfo, ``); !errors.Is(err, ErrForbiddenWindow) {
		t.Errorf("intro: %v", err)
	}
	main := serviceOf(t, WindowMain, appInfoEntries(fakeBuild(), fakeUser("u", nil)))
	if _, err := invoke(t, main, AppInfo, `{"x":1}`); !errors.Is(err, ErrBadPayload) {
		t.Errorf("payload: %v", err)
	}
}
