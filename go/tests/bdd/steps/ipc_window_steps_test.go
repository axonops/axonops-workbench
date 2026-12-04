//go:build bdd

package bdd_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/go/internal/ipc"
)

// windowHost records what the channels ask of the windows.
type windowHost struct {
	quietHost
	mu         sync.Mutex
	events     []string
	pushes     []pushedEvent
	badge      []int
	protection []bool
	boxes      []ipc.MessageBox
	boxWindows []string
	boxClose   func(int)
	quits      int
	relaunches int
}

func (h *windowHost) rec(s string) { h.mu.Lock(); h.events = append(h.events, s); h.mu.Unlock() }

func (h *windowHost) Push(w, ch string, p any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, "push:"+w+":"+ch)
	h.pushes = append(h.pushes, pushedEvent{w, ch, p})
	return nil
}
func (h *windowHost) Quit() {
	h.mu.Lock()
	h.quits++
	h.events = append(h.events, "quit")
	h.mu.Unlock()
}
func (h *windowHost) Hide(w string)     { h.rec("hide:" + w) }
func (h *windowHost) Minimise(w string) { h.rec("minimise:" + w) }
func (h *windowHost) Relaunch() error {
	h.mu.Lock()
	h.relaunches++
	h.events = append(h.events, "relaunch")
	h.mu.Unlock()
	return nil
}
func (h *windowHost) SetBadge(n int) {
	h.mu.Lock()
	h.badge = append(h.badge, n)
	h.events = append(h.events, "badge")
	h.mu.Unlock()
}
func (h *windowHost) SetContentProtection(w string, on bool) {
	h.mu.Lock()
	h.protection = append(h.protection, on)
	h.events = append(h.events, "protect:"+w)
	h.mu.Unlock()
}
func (h *windowHost) ShowMessageBox(w string, b ipc.MessageBox, onClose func(int)) error {
	h.mu.Lock()
	h.boxes = append(h.boxes, b)
	h.boxWindows = append(h.boxWindows, w)
	h.boxClose = onClose
	h.events = append(h.events, "box:"+w)
	h.mu.Unlock()
	return nil
}

type windowWorld struct {
	host   *windowHost
	deps   *ipc.Deps
	cancel bool
}

func (w *world) theIPCLayerOverARecordingWindowHost() error {
	h := &windowHost{}
	d := &ipc.Deps{Host: h}
	reg, err := ipc.NewRegistry(d)
	if err != nil {
		return err
	}
	s := &w.ip
	s.svc = ipc.NewService(reg, ipc.WithWindowResolver(func(context.Context) string { return s.window }))
	w.win = windowWorld{host: h, deps: d}
	return nil
}

func (w *world) eventually(limit time.Duration, ok func() bool) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if ok() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return ok()
}

func (w *world) theWindowWasSentPush(window, channel string) error {
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.pushes {
		if p.window == window && p.channel == channel {
			return nil
		}
	}
	return fmt.Errorf("no push of %q to %s; events %v", channel, window, h.events)
}

func (w *world) theAppEndsWithin(secs int, how string) error {
	h := w.win.host
	if !w.eventually(time.Duration(secs)*time.Second, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.quits > 0
	}) {
		return errors.New("the app did not end")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch how {
	case "without a restart":
		if h.relaunches != 0 {
			return errors.New("a new instance was started")
		}
	default:
		if h.relaunches != 1 {
			return fmt.Errorf("new instances started: %d", h.relaunches)
		}
		// The new instance is started while this one is still alive.
		if i, j := indexOf(h.events, "relaunch"), indexOf(h.events, "quit"); i < 0 || j < i {
			return fmt.Errorf("order %v", h.events)
		}
	}
	// The page is told before the app goes.
	if i, j := indexOf(h.events, "push:main:app-terminating"), indexOf(h.events, "quit"); i < 0 || j < i {
		return fmt.Errorf("order %v", h.events)
	}
	return nil
}

func indexOf(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

func (w *world) theAppWasEndedExactlyOnce() error {
	time.Sleep(500 * time.Millisecond) // a second end would have come by now
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.quits != 1 {
		return fmt.Errorf("the app ended %d times", h.quits)
	}
	return nil
}

func (w *world) theHostWasToldNothing() error {
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.events) != 0 {
		return fmt.Errorf("the host was told %v", h.events)
	}
	return nil
}

func (w *world) theCloseButtonIsPressed(window string) error {
	w.win.cancel = w.win.deps.Terminator().OnClose(window)
	return nil
}

func (w *world) theCloseIs(what string) error {
	if got := w.win.cancel; got != (what == "cancelled") {
		return fmt.Errorf("cancel = %v", got)
	}
	return nil
}

func (w *world) contentProtectionIs(state string) error {
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.protection) != 1 || h.protection[0] != (state == "on") {
		return fmt.Errorf("protection calls %v", h.protection)
	}
	return nil
}

func (w *world) theBadgeCountIs(n int) error {
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if !reflect.DeepEqual(h.badge, []int{n}) {
		return fmt.Errorf("badge calls %v", h.badge)
	}
	return nil
}

func (w *world) theIntroWindowWasHidden() error {
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if indexOf(h.events, "hide:intro") < 0 {
		return fmt.Errorf("events %v", h.events)
	}
	return nil
}

func (w *world) aBoxIsShownOver(kind, buttons, window string) error {
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.boxes) != 1 || h.boxWindows[0] != window || h.boxes[0].Kind != kind || strings.Join(h.boxes[0].Buttons, ",") != buttons {
		return fmt.Errorf("boxes %+v over %v", h.boxes, h.boxWindows)
	}
	return nil
}

func (w *world) thePersonPicksButton(n int) error {
	h := w.win.host
	h.mu.Lock()
	cb := h.boxClose
	h.mu.Unlock()
	if cb == nil {
		return errors.New("no box is open")
	}
	cb(n)
	return nil
}

func (w *world) theWindowWasSentTheResponse(window, channel string, n int) error {
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.pushes {
		if p.window == window && p.channel == channel {
			b, _ := json.Marshal(p.payload)
			if string(b) != fmt.Sprintf(`{"response":%d,"checkboxChecked":false}`, n) {
				return fmt.Errorf("answer %s", b)
			}
			return nil
		}
	}
	return fmt.Errorf("no push of %q; events %v", channel, h.events)
}

func (w *world) theIntroHasOpenedABox() error {
	w.ip.window = "intro"
	return w.ipcCall("intro", "sends", ipc.BoxCreate, `{"id":"first","message":"m","buttons":["OK"]}`, false)
}

func (w *world) nBoxesWereShown(n int) error {
	h := w.win.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.boxes) != n {
		return fmt.Errorf("%d boxes shown", len(h.boxes))
	}
	return nil
}

func registerIPCWindow(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the ipc layer over a recording window host$`, w.theIPCLayerOverARecordingWindowHost)
	sc.Step(`^the (main|intro) window was sent "([^"]*)"$`, w.theWindowWasSentPush)
	sc.Step(`^the app ends within (\d+) seconds (without a restart|after starting a new instance)$`, w.theAppEndsWithin)
	sc.Step(`^the app was ended exactly once$`, w.theAppWasEndedExactlyOnce)
	sc.Step(`^the host was told nothing$`, w.theHostWasToldNothing)
	sc.Step(`^the close button of the (main|intro) window is pressed$`, w.theCloseButtonIsPressed)
	sc.Step(`^the close is (cancelled|allowed)$`, w.theCloseIs)
	sc.Step(`^the window content protection is set to (on|off)$`, w.contentProtectionIs)
	sc.Step(`^the badge count is (\d+)$`, w.theBadgeCountIs)
	sc.Step(`^the intro window was hidden$`, w.theIntroWindowWasHidden)
	sc.Step(`^a "([^"]*)" message box with the buttons "([^"]*)" is shown over the (intro|main) window$`, w.aBoxIsShownOver)
	sc.Step(`^the person picks button (\d+) in the message box$`, w.thePersonPicksButton)
	sc.Step(`^the (intro|main) window was sent "([^"]*)" with the response (\d+)$`, w.theWindowWasSentTheResponse)
	sc.Step(`^the intro window has opened a message box$`, w.theIntroHasOpenedABox)
	sc.Step(`^(\d+) message box(?:es)? (?:was|were) shown$`, w.nBoxesWereShown)
}
