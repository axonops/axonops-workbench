package secondlaunch

import (
	"strings"
	"testing"
)

type fakeWindow struct {
	name               string
	visible, minimised bool
	calls              []string
}

func (f *fakeWindow) IsVisible() bool   { return f.visible }
func (f *fakeWindow) IsMinimised() bool { return f.minimised }
func (f *fakeWindow) UnMinimise() {
	f.calls = append(f.calls, "unminimise")
	f.minimised = false
}
func (f *fakeWindow) Focus() { f.calls = append(f.calls, "focus") }

func finder(ws ...*fakeWindow) Finder {
	return func(name string) (Window, bool) {
		for _, w := range ws {
			if w.name == name {
				return w, true
			}
		}
		return nil, false
	}
}

func TestRaise(t *testing.T) {
	cases := []struct {
		name        string
		main, intro *fakeWindow
		want        Outcome
		mainCalls   string
		introCalls  string
	}{
		{"main minimised", &fakeWindow{name: "main", visible: true, minimised: true}, nil, MainRestored, "unminimise,focus", ""},
		{"main minimised and reported not visible (macOS)", &fakeWindow{name: "main", visible: false, minimised: true}, nil, MainRestored, "unminimise,focus", ""},
		{"main shown", &fakeWindow{name: "main", visible: true}, nil, MainFocused, "focus", ""},
		{"main shown, intro still around", &fakeWindow{name: "main", visible: true}, &fakeWindow{name: "intro", visible: true}, MainFocused, "focus", ""},
		{"main hidden during start-up", &fakeWindow{name: "main"}, &fakeWindow{name: "intro", visible: true}, IntroFocused, "", "focus"},
		{"main hidden, intro hidden", &fakeWindow{name: "main"}, &fakeWindow{name: "intro"}, Nothing, "", ""},
		{"main hidden, intro gone", &fakeWindow{name: "main"}, nil, Nothing, "", ""},
		{"no window at all", nil, nil, Nothing, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ws []*fakeWindow
			if c.main != nil {
				ws = append(ws, c.main)
			}
			if c.intro != nil {
				ws = append(ws, c.intro)
			}
			if got := Raise(finder(ws...), "main", "intro"); got != c.want {
				t.Fatalf("outcome %q, want %q", got, c.want)
			}
			if c.main != nil && strings.Join(c.main.calls, ",") != c.mainCalls {
				t.Errorf("main calls %v, want %q", c.main.calls, c.mainCalls)
			}
			if c.intro != nil && strings.Join(c.intro.calls, ",") != c.introCalls {
				t.Errorf("intro calls %v, want %q", c.intro.calls, c.introCalls)
			}
		})
	}
}

func TestRaise_NilFinderDoesNothing(t *testing.T) {
	if got := Raise(nil, "main", "intro"); got != Nothing {
		t.Fatalf("outcome %q", got)
	}
}

func TestRaise_RepeatedLaunchesRestoreOnlyOnce(t *testing.T) {
	main := &fakeWindow{name: "main", visible: true, minimised: true}
	f := finder(main)
	Raise(f, "main", "intro")
	Raise(f, "main", "intro")
	if got := strings.Join(main.calls, ","); got != "unminimise,focus,focus" {
		t.Fatalf("calls %q", got)
	}
}

func TestRaise_AFinderThatReturnsANilWindowIsHandled(t *testing.T) {
	f := func(string) (Window, bool) { return nil, true }
	if got := Raise(f, "main", "intro"); got != Nothing {
		t.Fatalf("outcome %q", got)
	}
}
