package ipc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/axonops/axonops-workbench/go/internal/services/files"
)

// Electron's dialog:create showed a native dialog and answered on
// dialog:<id> with the absolute paths the user picked. A page must not be
// handed a path, so the answer is a list of grants instead (one for a save
// dialog or a folder, several for a multiple open dialog, none when the user
// cancels): each is the single-use token and base name of files.Grant, and a
// folder's grant adds a display text (home-relative or masked) for the page to
// show in place of the path. What a
// grant stands for is used by Go: GrantWrite writes the content of a save
// grant, and GrantStat tells the size of an open-file grant without using it
// up. The start folder cannot be chosen by the page; a save dialog only
// takes the base name of defaultPath as the suggested file name.
const (
	DialogCreate = "dialog:create"
	GrantWrite   = "grant:write"
	GrantStat    = "grant:stat"
)

const (
	// dialogTimeout is how long a dialog may wait for a person.
	dialogTimeout     = 10 * time.Minute
	dialogMaxPayload  = 8 << 10
	grantWriteTimeout = 2 * time.Minute
	// grantWriteMax is the largest write payload; the files service applies its
	// own, smaller, cap to the decoded content.
	grantWriteMax = 48 << 20
)

// ErrDialogRequest is returned for a dialog request that names something the
// layer does not support.
var ErrDialogRequest = errors.New("ipc: unsupported dialog request")

var dialogIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func init() { RegisterGroup("dialogs", dialogsGroup) }

// dialogFiles is the part of files.Service the channels use.
type dialogFiles interface {
	ChooseOpenFile(ctx context.Context, opts files.ChooseOptions) ([]files.Grant, error)
	ChooseSaveFile(ctx context.Context, opts files.ChooseOptions) ([]files.Grant, error)
	ChooseFolder(ctx context.Context, opts files.ChooseOptions) ([]files.Grant, error)
	WriteGrantText(ctx context.Context, token, text string) error
	WriteGrantBytes(ctx context.Context, token string, data []byte) error
	StatGrant(ctx context.Context, token string) (files.GrantInfo, error)
}

type dialogFilter struct {
	Name       string   `json:"name"`
	Extensions []string `json:"extensions"`
}

// dialogRequest is every field the renderer's call sites send. Any other is
// refused, so a field that gains meaning in Electron's dialog options (a start
// folder, a button label) cannot reach the native dialog.
type dialogRequest struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Type        string         `json:"type"`
	Properties  []string       `json:"properties"`
	DefaultPath string         `json:"defaultPath"`
	Filters     []dialogFilter `json:"filters"`
}

type grantStatRequest struct {
	Token string `json:"token"`
}

type grantWriteRequest struct {
	Token string `json:"token"`
	// Text is the content, or its base64 when Encoding is "base64".
	Text     string `json:"text"`
	Encoding string `json:"encoding"`
}

// dialogProperties are the Electron options the call sites use. Those that
// only change a platform's presentation are accepted and ignored.
var dialogProperties = map[string]bool{
	"openFile": true, "openDirectory": true, "multiSelections": true, "showHiddenFiles": true,
	"createDirectory": true, "promptToCreate": true,
}

func dialogsGroup(d *Deps) []Entry {
	if d.Files == nil {
		return dialogEntries(nil)
	}
	return dialogEntries(d.Files)
}

func dialogEntries(svc dialogFiles) []Entry {
	createSpec := Spec{
		Channel: DialogCreate, Kind: KindSend, Windows: []string{WindowMain}, MaxPayload: dialogMaxPayload,
		Timeout: dialogTimeout, Replies: []string{"dialog:*"},
		Targets: []string{"files.Service.ChooseOpenFile", "files.Service.ChooseSaveFile", "files.Service.ChooseFolder"},
		Note: "answers with grants ({token, name, kind}, and for a folder a display text such as ~/Documents), not paths; none when cancelled. The start folder is not " +
			"settable, and a folder dialog is for one folder even with multiSelections",
	}
	writeSpec := Spec{
		Channel: GrantWrite, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: grantWriteMax,
		Timeout: grantWriteTimeout, Targets: []string{"files.Service.WriteGrantText", "files.Service.WriteGrantBytes"},
		Note: "writes the content to the file a save-dialog grant stands for; the grant is used up",
	}
	statSpec := Spec{
		Channel: GrantStat, Kind: KindInvoke, Windows: []string{WindowMain}, MaxPayload: stageMaxCall,
		Targets: []string{"files.Service.StatGrant"},
		Note:    "the base name and size in bytes of the file an open-file grant stands for; the grant is kept",
	}
	return []Entry{
		Handle(statSpec, func(ctx context.Context, _ Call, p grantStatRequest) (Result, error) {
			if len(p.Token) == 0 || len(p.Token) > 128 {
				return Result{}, ErrBadPayload
			}
			info, err := svc.StatGrant(ctx, p.Token)
			return Result{Value: info}, err
		}),
		Handle(createSpec, func(ctx context.Context, _ Call, p dialogRequest) (Result, error) {
			opts, kind, err := p.options()
			if err != nil {
				return Result{}, err
			}
			var grants []files.Grant
			switch kind {
			case files.DialogSaveFile:
				grants, err = svc.ChooseSaveFile(ctx, opts)
			case files.DialogFolder:
				grants, err = svc.ChooseFolder(ctx, opts)
			default:
				grants, err = svc.ChooseOpenFile(ctx, opts)
			}
			if err != nil {
				if cerr := ctx.Err(); cerr != nil {
					return Result{}, cerr
				}
				// A refused or failed dialog reads as a cancelled one, which
				// every call site already handles.
				grants = nil
			}
			if grants == nil {
				grants = []files.Grant{}
			}
			return Result{Replies: []Reply{{Channel: "dialog:" + p.ID, Payload: grants}}}, nil
		}),
		Handle(writeSpec, func(ctx context.Context, _ Call, p grantWriteRequest) (Result, error) {
			switch p.Encoding {
			case "", "utf8":
				return Result{Value: true}, svc.WriteGrantText(ctx, p.Token, p.Text)
			case "base64":
				b, err := base64.StdEncoding.DecodeString(p.Text)
				if err != nil {
					return Result{}, fmt.Errorf("%w: encoding", ErrBadPayload)
				}
				return Result{Value: true}, svc.WriteGrantBytes(ctx, p.Token, b)
			}
			return Result{}, fmt.Errorf("%w: encoding", ErrBadPayload)
		}),
	}
}

// options validates a request and turns it into what the files service takes.
func (p dialogRequest) options() (files.ChooseOptions, files.DialogKind, error) {
	var o files.ChooseOptions
	if !dialogIDRe.MatchString(p.ID) {
		return o, 0, ErrBadPayload
	}
	kind := files.DialogOpenFile
	switch p.Type {
	case "", "showOpenDialog":
	case "showSaveDialog":
		kind = files.DialogSaveFile
	default:
		return o, 0, ErrDialogRequest
	}
	for _, prop := range p.Properties {
		if !dialogProperties[prop] {
			return o, 0, ErrDialogRequest
		}
	}
	if kind == files.DialogOpenFile && slices.Contains(p.Properties, "openDirectory") {
		kind = files.DialogFolder
	}
	o.Title = p.Title
	o.Multiple = kind == files.DialogOpenFile && slices.Contains(p.Properties, "multiSelections")
	if kind == files.DialogSaveFile {
		o.DefaultName = suggestedName(p.DefaultPath)
	}
	for _, f := range p.Filters {
		var exts []string
		for _, e := range f.Extensions {
			if e != "*" {
				exts = append(exts, e)
			}
		}
		// "*" is every file, which a dialog without a filter already shows.
		if len(exts) > 0 {
			o.Filters = append(o.Filters, files.Filter{Name: f.Name, Extensions: exts})
		}
	}
	return o, kind, nil
}

// suggestedName is the last component of a path the page gave as the file
// name to suggest. Only the text is used; nothing is opened or resolved.
func suggestedName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return p
}
