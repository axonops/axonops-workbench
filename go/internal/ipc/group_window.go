package ipc

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Window control and the platform calls the page makes about its own window.
// None of them takes a path, a command or a window name: the window is the
// one the channel is limited to.
//
//	options:actions:quit, options:actions:restart  end the app through the
//	  app-terminating flow (see Terminator)
//	content-protection <bool>                      keep the window out of screenshots
//	badge:update <count>                           the number on the app's icon
//	box:create {...}                               a native message box, answered on box:<id>
const (
	OptionsQuit        = "options:actions:quit"
	OptionsRestart     = "options:actions:restart"
	ContentProtection  = "content-protection"
	BadgeUpdate        = "badge:update"
	BoxCreate          = "box:create"
	windowPayloadLimit = 4 << 10
	maxBadge           = 9999
)

// Limits of a message box. The intro window's start-up error is the one the
// page makes; the caps keep any other from being a surface.
const (
	boxMaxMessage = 1000
	boxMaxTitle   = 120
	boxMaxButtons = 4
	boxMaxLabel   = 64
	boxHold       = 10 * time.Minute

	boxReplyPrefix = "box:"
)

// ErrBox is returned when a message box cannot be shown, or one is open.
var ErrBox = errors.New("ipc: message box unavailable")

var boxIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

var boxKinds = map[string]bool{"none": true, "info": true, "warning": true, "error": true, "question": true}

func init() { RegisterGroup("window", windowGroup) }

type boxPayload struct {
	ID          string   `json:"id"`
	Message     string   `json:"message"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Buttons     []string `json:"buttons"`
	IsInitError bool     `json:"isInitError"`
}

// boxAnswer is what showMessageBox resolved to in Electron.
type boxAnswer struct {
	Response        int  `json:"response"`
	CheckboxChecked bool `json:"checkboxChecked"`
}

func windowGroup(d *Deps) []Entry {
	term := d.Terminator()
	return []Entry{
		Handle(Spec{
			Channel: OptionsQuit, Kind: KindSend, Windows: []string{WindowMain}, Targets: []string{HostTarget + "terminate"},
			Replies: []string{AppTerminating},
			Note:    "tells the page (app-terminating), waits 250 ms, then ends the app; repeated while ending does nothing",
		}, func(context.Context, Call, None) (Result, error) {
			term.Quit()
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: OptionsRestart, Kind: KindSend, Windows: []string{WindowMain}, Targets: []string{HostTarget + "terminate"},
			Replies: []string{AppTerminating},
			Note:    "as quit, then starts a new instance with this process's own arguments; the new one waits for this one to end",
		}, func(context.Context, Call, None) (Result, error) {
			term.Restart()
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: ContentProtection, Kind: KindSend, Windows: []string{WindowMain}, Targets: []string{HostTarget + "protection"},
			MaxPayload: windowPayloadLimit,
			Note:       "a boolean; has no effect on Linux, where the window system gives no way to hide a window from capture",
		}, func(_ context.Context, _ Call, on *bool) (Result, error) {
			if on == nil {
				return Result{}, ErrBadPayload
			}
			d.Host.SetContentProtection(WindowMain, *on)
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: BadgeUpdate, Kind: KindSend, Windows: []string{WindowMain}, Targets: []string{HostTarget + "badge"},
			MaxPayload: windowPayloadLimit,
			Note:       "a count from 0 to 9999; shown on the macOS dock icon only",
		}, func(_ context.Context, _ Call, n *int) (Result, error) {
			if n == nil || *n < 0 || *n > maxBadge {
				return Result{}, ErrBadPayload
			}
			d.Host.SetBadge(*n)
			return Result{}, nil
		}),
		Handle(Spec{
			Channel: BoxCreate, Kind: KindSend, Windows: []string{WindowIntro}, Targets: []string{HostTarget + "box"},
			MaxPayload: windowPayloadLimit, Replies: []string{"box:*"},
			Note: "intro window only (its start-up error); one box at a time; the answer on box:<id> is {response, checkboxChecked}; " +
				"a box dismissed without a pick is not answered",
		}, func(_ context.Context, c Call, p boxPayload) (Result, error) {
			return Result{}, d.showBox(c.Window, p)
		}),
	}
}

func (p boxPayload) validate() (MessageBox, error) {
	box := MessageBox{Kind: p.Type, Title: p.Title, Message: p.Message, Buttons: p.Buttons}
	if box.Kind == "" {
		box.Kind = "none"
	}
	switch {
	case !boxIDRe.MatchString(p.ID), !boxKinds[box.Kind]:
		return box, ErrBadPayload
	case boxReplyPrefix+p.ID == BoxCreate:
		// The answer would go to a channel the page itself sends on.
		return box, ErrBadPayload
	case !boxText(p.Message, boxMaxMessage, false), !boxText(p.Title, boxMaxTitle, true):
		return box, ErrBadPayload
	case len(p.Buttons) == 0 || len(p.Buttons) > boxMaxButtons:
		return box, ErrBadPayload
	}
	for _, b := range p.Buttons {
		if b == "" || !boxText(b, boxMaxLabel, true) {
			return box, ErrBadPayload
		}
	}
	return box, nil
}

// boxText accepts text of a sane size without control characters; a message
// may have line breaks.
func boxText(s string, max int, oneLine bool) bool {
	if len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && !(!oneLine && (r == '\n' || r == '\t')) {
			return false
		}
	}
	return true
}

func (d *Deps) showBox(window string, p boxPayload) error {
	box, err := p.validate()
	if err != nil {
		return err
	}
	slot := new(struct{})
	d.boxMu.Lock()
	if d.boxes == nil {
		d.boxes = map[string]*struct{}{}
	}
	if d.boxes[window] != nil {
		d.boxMu.Unlock()
		return ErrBox
	}
	d.boxes[window] = slot
	d.boxMu.Unlock()
	// Frees this box's slot, and only that: a late timer must not free the
	// slot of a later box.
	release := func() {
		d.boxMu.Lock()
		if d.boxes[window] == slot {
			delete(d.boxes, window)
		}
		d.boxMu.Unlock()
	}
	// A start-up error is shown with nothing else of the app on screen.
	if p.IsInitError {
		d.Host.Hide(window)
	}
	var answered sync.Once
	err = d.Host.ShowMessageBox(window, box, func(button int) {
		answered.Do(func() {
			release()
			_ = d.Host.Push(window, boxReplyPrefix+p.ID, boxAnswer{Response: button})
		})
	})
	if err != nil {
		release()
		if p.IsInitError {
			d.Host.Show(window)
		}
		return ErrBox
	}
	// A box nobody answered would otherwise keep the slot for good.
	time.AfterFunc(boxHold, release)
	return nil
}
