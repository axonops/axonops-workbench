package ipc

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// manualTimer collects the waits a Terminator asks for and runs them on demand.
type manualTimer struct {
	mu   sync.Mutex
	runs []func()
	ds   []time.Duration
}

func (m *manualTimer) after(d time.Duration, f func()) {
	m.mu.Lock()
	m.runs = append(m.runs, f)
	m.ds = append(m.ds, d)
	m.mu.Unlock()
}

func (m *manualTimer) fire() {
	m.mu.Lock()
	runs := m.runs
	m.runs = nil
	m.mu.Unlock()
	for _, f := range runs {
		f()
	}
}

func newTerm(h *fakeHost, opts ...TerminatorOption) (*Terminator, *manualTimer) {
	m := &manualTimer{}
	return NewTerminator(h, append([]TerminatorOption{WithTerminateTimer(m.after)}, opts...)...), m
}

func TestTerminator_QuitTellsThePageThenEndsTheAppAfterTheGrace(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h)
	term.Quit()
	if want := []string{"push:main:app-terminating"}; !reflect.DeepEqual(h.events, want) {
		t.Fatalf("before the grace: %v", h.events)
	}
	if tm.ds[0] != TerminateGrace {
		t.Fatalf("grace = %v", tm.ds[0])
	}
	tm.fire()
	if want := []string{"push:main:app-terminating", "quit"}; !reflect.DeepEqual(h.events, want) {
		t.Fatalf("events: %v", h.events)
	}
	if h.relaunches != 0 {
		t.Fatal("quit relaunched")
	}
}

func TestTerminator_RestartStartsTheNewInstanceBeforeQuitting(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h)
	term.Restart()
	tm.fire()
	if want := []string{"push:main:app-terminating", "relaunch", "quit"}; !reflect.DeepEqual(h.events, want) {
		t.Fatalf("events: %v", h.events)
	}
}

func TestTerminator_AFailedRelaunchStillEndsTheApp(t *testing.T) {
	h := &fakeHost{relaunchErr: errors.New("/usr/bin/secret: no such file")}
	term, tm := newTerm(h)
	term.Restart()
	tm.fire()
	if h.events[len(h.events)-1] != "quit" {
		t.Fatalf("events: %v", h.events)
	}
}

func TestTerminator_OnlyTheFirstRequestActs(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h)
	term.Quit()
	term.Restart()
	term.Quit()
	if term.OnClose(WindowMain) != true {
		t.Fatal("a close during the grace was not held")
	}
	tm.fire()
	if want := []string{"push:main:app-terminating", "quit"}; !reflect.DeepEqual(h.events, want) {
		t.Fatalf("events: %v", h.events)
	}
}

func TestTerminator_TheCloseButtonIsHeldOnceThenLetThrough(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h)
	if !term.OnClose(WindowMain) {
		t.Fatal("the first close was not cancelled")
	}
	if !term.Terminating() || h.events[0] != "push:main:app-terminating" {
		t.Fatalf("events: %v", h.events)
	}
	if !term.OnClose(WindowMain) {
		t.Fatal("a close during the grace was let through")
	}
	tm.fire()
	// The app is going: the quit's own close of the window passes.
	if term.OnClose(WindowMain) {
		t.Fatal("the close after the grace was cancelled")
	}
	if h.events[len(h.events)-1] != "quit" {
		t.Fatalf("events: %v", h.events)
	}
}

func TestTerminator_OtherWindowsCloseFreely(t *testing.T) {
	h := &fakeHost{}
	term, _ := newTerm(h)
	for _, w := range []string{WindowIntro, "", "other"} {
		if term.OnClose(w) {
			t.Errorf("close of %q was held", w)
		}
	}
	if len(h.events) != 0 || term.Terminating() {
		t.Fatalf("events: %v", h.events)
	}
}

func TestTerminator_OnMacOSTheCloseButtonMinimisesUntilQuitIsAsked(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h, WithMinimiseOnClose())
	if !term.OnClose(WindowMain) || !reflect.DeepEqual(h.events, []string{"minimise:main"}) {
		t.Fatalf("events: %v", h.events)
	}
	if term.Terminating() {
		t.Fatal("minimising started the shutdown")
	}
	term.Quit()
	tm.fire()
	if want := []string{"minimise:main", "push:main:app-terminating", "quit"}; !reflect.DeepEqual(h.events, want) {
		t.Fatalf("events: %v", h.events)
	}
}

func TestTerminator_ConcurrentRequestsActOnce(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); term.OnClose(WindowMain); term.Quit(); term.Restart() }()
	}
	wg.Wait()
	tm.fire()
	n := 0
	for _, e := range h.events {
		if e == "quit" {
			n++
		}
	}
	if n != 1 || h.relaunches != 0 && h.relaunches != 1 {
		t.Fatalf("quits %d, events %v", n, h.events)
	}
}

func windowDeps(h *fakeHost) (*Deps, *manualTimer) {
	d := &Deps{Host: h}
	tm := &manualTimer{}
	d.term = NewTerminator(h, WithTerminateTimer(tm.after))
	return d, tm
}

func TestWindowChannels_QuitAndRestartAreForTheMainWindow(t *testing.T) {
	for _, ch := range []string{OptionsQuit, OptionsRestart} {
		h := &fakeHost{}
		d, tm := windowDeps(h)
		if _, err := serviceOf(t, WindowIntro, windowGroup(d)).Send(context.Background(), ch, nil); !errors.Is(err, ErrForbiddenWindow) {
			t.Fatalf("%s from intro: %v", ch, err)
		}
		if len(h.events) != 0 {
			t.Fatalf("%s acted: %v", ch, h.events)
		}
		if _, err := serviceOf(t, WindowMain, windowGroup(d)).Send(context.Background(), ch, []byte(`{"x":1}`)); !errors.Is(err, ErrBadPayload) {
			t.Fatalf("%s with a payload: %v", ch, err)
		}
		if _, err := serviceOf(t, WindowMain, windowGroup(d)).Send(context.Background(), ch, nil); err != nil {
			t.Fatal(err)
		}
		tm.fire()
		if h.events[len(h.events)-1] != "quit" {
			t.Fatalf("%s: %v", ch, h.events)
		}
		if (ch == OptionsRestart) != (h.relaunches == 1) {
			t.Fatalf("%s relaunched %d times", ch, h.relaunches)
		}
	}
}

func TestWindowChannels_ContentProtectionTakesABoolean(t *testing.T) {
	h := &fakeHost{}
	d, _ := windowDeps(h)
	svc := serviceOf(t, WindowMain, windowGroup(d))
	for _, body := range []string{"true", "false"} {
		if _, err := svc.Send(context.Background(), ContentProtection, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(h.protection, []bool{true, false}) {
		t.Fatalf("protection %v", h.protection)
	}
	for _, body := range []string{`"true"`, `1`, `{"on":true}`, ``, `null`, `[true]`} {
		if _, err := svc.Send(context.Background(), ContentProtection, []byte(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%q: %v", body, err)
		}
	}
	if len(h.protection) != 2 {
		t.Fatalf("a bad payload changed the protection: %v", h.protection)
	}
	if _, err := serviceOf(t, WindowIntro, windowGroup(d)).Send(context.Background(), ContentProtection, []byte("true")); !errors.Is(err, ErrForbiddenWindow) {
		t.Fatalf("intro: %v", err)
	}
}

func TestWindowChannels_BadgeTakesACountInRange(t *testing.T) {
	h := &fakeHost{}
	d, _ := windowDeps(h)
	svc := serviceOf(t, WindowMain, windowGroup(d))
	for _, body := range []string{"0", "3", "9999"} {
		if _, err := svc.Send(context.Background(), BadgeUpdate, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(h.badge, []int{0, 3, 9999}) {
		t.Fatalf("badge %v", h.badge)
	}
	for _, body := range []string{"-1", "10000", "1.5", `"3"`, `{"n":3}`, "null", "", "true", "1e9"} {
		if _, err := svc.Send(context.Background(), BadgeUpdate, []byte(body)); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%q: %v", body, err)
		}
	}
	if len(h.badge) != 3 {
		t.Fatalf("badge %v", h.badge)
	}
}

const initErrorBox = `{"message":"An initialization error requires a retry.","id":"initErrorBoxID","type":"error","buttons":["Exit"],"title":"Initialization Failed","isInitError":true}`

func TestWindowChannels_BoxIsShownOverTheIntroAndAnsweredOnItsChannel(t *testing.T) {
	h := &fakeHost{}
	d, _ := windowDeps(h)
	svc := serviceOf(t, WindowIntro, windowGroup(d))
	if _, err := svc.Send(context.Background(), BoxCreate, []byte(initErrorBox)); err != nil {
		t.Fatal(err)
	}
	if want := []string{"hide:intro", "box:intro"}; !reflect.DeepEqual(h.events, want) {
		t.Fatalf("events %v", h.events)
	}
	want := MessageBox{Kind: "error", Title: "Initialization Failed", Message: "An initialization error requires a retry.", Buttons: []string{"Exit"}}
	if !reflect.DeepEqual(h.boxes[0], want) {
		t.Fatalf("box %+v", h.boxes[0])
	}
	h.boxClose(0)
	h.boxClose(0) // a second answer is ignored
	if n := len(h.pushed); n != 1 || h.pushed[0].Channel != "box:initErrorBoxID" || h.pushTo[0] != WindowIntro {
		t.Fatalf("pushed %v to %v", h.pushed, h.pushTo)
	}
	if got := asJSON(t, h.pushed[0].Payload); got != `{"response":0,"checkboxChecked":false}` {
		t.Fatal(got)
	}
	// The answer frees the slot.
	if _, err := svc.Send(context.Background(), BoxCreate, []byte(initErrorBox)); err != nil {
		t.Fatalf("second box: %v", err)
	}
}

func TestWindowChannels_OnlyOneBoxAtATime(t *testing.T) {
	h := &fakeHost{}
	d, _ := windowDeps(h)
	svc := serviceOf(t, WindowIntro, windowGroup(d))
	if _, err := svc.Send(context.Background(), BoxCreate, []byte(initErrorBox)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Send(context.Background(), BoxCreate, []byte(initErrorBox)); !errors.Is(err, ErrBox) {
		t.Fatalf("second box: %v", err)
	}
	if len(h.boxes) != 1 {
		t.Fatalf("boxes %d", len(h.boxes))
	}
}

func TestWindowChannels_BoxFailureFreesTheSlotAndSaysNothingOfTheCause(t *testing.T) {
	h := &fakeHost{boxErr: errors.New("gtk: /home/u/.config denied")}
	d, _ := windowDeps(h)
	svc := serviceOf(t, WindowIntro, windowGroup(d))
	_, err := svc.Send(context.Background(), BoxCreate, []byte(initErrorBox))
	if !errors.Is(err, ErrBox) || strings.Contains(err.Error(), "/home") {
		t.Fatalf("err %v", err)
	}
	h.boxErr = nil
	if _, err := svc.Send(context.Background(), BoxCreate, []byte(initErrorBox)); err != nil {
		t.Fatalf("slot not freed: %v", err)
	}
}

func TestWindowChannels_FailedInitErrorBoxShowsTheIntroAgain(t *testing.T) {
	h := &fakeHost{boxErr: errors.New("no display")}
	d, _ := windowDeps(h)
	svc := serviceOf(t, WindowIntro, windowGroup(d))
	if _, err := svc.Send(context.Background(), BoxCreate, []byte(initErrorBox)); !errors.Is(err, ErrBox) {
		t.Fatalf("err %v", err)
	}
	if n := len(h.events); n == 0 || h.events[n-1] != "show:intro" {
		t.Fatalf("events %v: the intro window was left hidden", h.events)
	}
}

func TestTerminator_AppQuitBecomesTheGracefulQuit(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h)
	if term.ShouldQuit() {
		t.Fatal("the first quit was let through before the page was told")
	}
	if term.ShouldQuit() {
		t.Fatal("a second quit during the grace was let through")
	}
	if want := []string{"push:main:app-terminating"}; !reflect.DeepEqual(h.events, want) {
		t.Fatalf("events %v", h.events)
	}
	tm.fire()
	if !term.ShouldQuit() {
		t.Fatal("the quit made by the terminator was refused")
	}
}

func TestTerminator_AppQuitWithMinimiseOnCloseStillQuits(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h, WithMinimiseOnClose())
	if term.ShouldQuit() {
		t.Fatal("let through before the grace")
	}
	tm.fire()
	if n := len(h.events); n == 0 || h.events[n-1] != "quit" {
		t.Fatalf("events %v", h.events)
	}
	if !term.ShouldQuit() {
		t.Fatal("the quit made by the terminator was refused")
	}
}

func TestTerminator_AppQuitDuringRestartKeepsTheRestart(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h)
	term.Restart()
	if term.ShouldQuit() {
		t.Fatal("let through during the grace")
	}
	tm.fire()
	if h.relaunches != 1 {
		t.Fatalf("relaunches = %d, want 1", h.relaunches)
	}
}

func TestTerminator_QuitNowEndsTheAppWithoutGrace(t *testing.T) {
	h := &fakeHost{}
	term, tm := newTerm(h)
	term.QuitNow()
	if want := []string{"quit"}; !reflect.DeepEqual(h.events, want) {
		t.Fatalf("events %v", h.events)
	}
	if len(tm.ds) != 0 {
		t.Fatal("a grace was started")
	}
	if !term.ShouldQuit() {
		t.Fatal("the app's own quit was refused")
	}
}

func TestWindowChannels_BoxRefusesWhatItDoesNotKnow(t *testing.T) {
	h := &fakeHost{}
	d, _ := windowDeps(h)
	svc := serviceOf(t, WindowIntro, windowGroup(d))
	long := strings.Repeat("a", 1001)
	tests := map[string]string{
		"no id":            `{"message":"m","type":"error","buttons":["x"]}`,
		"bad id":           `{"id":"a:b","message":"m","buttons":["x"]}`,
		"unknown type":     `{"id":"i","message":"m","type":"showOpenDialog","buttons":["x"]}`,
		"no buttons":       `{"id":"i","message":"m","buttons":[]}`,
		"five buttons":     `{"id":"i","message":"m","buttons":["a","b","c","d","e"]}`,
		"empty label":      `{"id":"i","message":"m","buttons":[""]}`,
		"long label":       `{"id":"i","message":"m","buttons":["` + strings.Repeat("b", 65) + `"]}`,
		"long message":     `{"id":"i","message":"` + long + `","buttons":["x"]}`,
		"control in title": `{"id":"i","message":"m","title":"a\u0007b","buttons":["x"]}`,
		"newline in label": `{"id":"i","message":"m","buttons":["a\nb"]}`,
		"unknown field":    `{"id":"i","message":"m","buttons":["x"],"defaultId":1}`,
		"detail field":     `{"id":"i","message":"m","buttons":["x"],"detail":"d"}`,
		"checkbox field":   `{"id":"i","message":"m","buttons":["x"],"checkboxLabel":"d"}`,
		"buttons not list": `{"id":"i","message":"m","buttons":"x"}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := svc.Send(context.Background(), BoxCreate, []byte(body)); !errors.Is(err, ErrBadPayload) {
				t.Fatalf("err %v", err)
			}
		})
	}
	if len(h.boxes) != 0 || len(h.events) != 0 {
		t.Fatalf("a refused request acted: %v", h.events)
	}
}

func TestWindowChannels_BoxIDCannotNameAChannelThePageSendsOn(t *testing.T) {
	h := &fakeHost{}
	d, _ := windowDeps(h)
	svc := serviceOf(t, WindowIntro, windowGroup(d))
	reg, err := NewRegistry(&Deps{Host: h})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, sp := range reg.Specs() {
		id, ok := strings.CutPrefix(sp.Channel, "box:")
		if !ok {
			continue
		}
		n++
		t.Run(sp.Channel, func(t *testing.T) {
			body := `{"id":"` + id + `","message":"m","buttons":["x"]}`
			if _, err := svc.Send(context.Background(), BoxCreate, []byte(body)); !errors.Is(err, ErrBadPayload) {
				t.Fatalf("err %v", err)
			}
		})
	}
	if n == 0 {
		t.Fatal("no box: channel found")
	}
	if len(h.boxes) != 0 {
		t.Fatal("a box was shown")
	}
}

func TestWindowChannels_BoxAllowsLineBreaksInTheMessageAndAnyKnownType(t *testing.T) {
	for _, kind := range []string{"", "none", "info", "warning", "error", "question"} {
		h := &fakeHost{}
		d, _ := windowDeps(h)
		svc := serviceOf(t, WindowIntro, windowGroup(d))
		body := `{"id":"i","message":"line one\nline two","type":"` + kind + `","buttons":["OK","Cancel"]}`
		if _, err := svc.Send(context.Background(), BoxCreate, []byte(body)); err != nil {
			t.Fatalf("%q: %v", kind, err)
		}
		if got := h.boxes[0].Kind; got != kind && !(kind == "" && got == "none") {
			t.Fatalf("kind %q became %q", kind, got)
		}
		// Not an init error: the intro stays.
		for _, e := range h.events {
			if strings.HasPrefix(e, "hide:") {
				t.Fatalf("hid the window for a plain box")
			}
		}
	}
}

func TestWindowChannels_BoxIsNotForTheMainWindow(t *testing.T) {
	h := &fakeHost{}
	d, _ := windowDeps(h)
	if _, err := serviceOf(t, WindowMain, windowGroup(d)).Send(context.Background(), BoxCreate, []byte(initErrorBox)); !errors.Is(err, ErrForbiddenWindow) {
		t.Fatalf("err %v", err)
	}
	if len(h.events) != 0 {
		t.Fatalf("events %v", h.events)
	}
}
