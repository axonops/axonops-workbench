package ipc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// ShowContextMenu is the channel the renderer sent a menu to pop up on. In
// Electron each item carried a string of code that the main process
// evaluated; here an item carries the name of the event to push back and the
// strings of its payload, and the menu is built in Go from data.
const ShowContextMenu = "show-context-menu"

func init() { RegisterGroup("contextmenu", contextMenuGroup) }

// Limits of a menu. They are far above what the renderer builds (about 40
// items, one level of submenu) and keep a page from asking for a menu the
// shell cannot show.
const (
	menuMaxItems      = 64      // per level
	menuMaxTotalItems = 256     // in the whole menu
	menuMaxDepth      = 3       // levels of submenu below the top
	menuMaxLabel      = 256     // runes
	menuMaxValue      = 2 << 20 // bytes of one payload string
	menuMaxPayload    = 4 << 20 // bytes of the strings of one item's payload
	menuMaxCoord      = 1 << 16
	// menuMinInterval is the pause Electron's handler kept between two
	// requests; a request inside it is dropped without an answer.
	menuMinInterval = 500 * time.Millisecond
	// ContextMenuMaxPayload is the largest request accepted: the payload of
	// the items that carry the tree's JSON adds up.
	ContextMenuMaxPayload = 16 << 20
)

// Errors of a menu request. Each wraps ErrBadPayload and carries no content.
var (
	// ErrMenuInvalid means an item is malformed: no label, a control
	// character, an event with a submenu, a position out of range.
	ErrMenuInvalid = fmt.Errorf("%w: invalid menu", ErrBadPayload)
	// ErrMenuTooLarge means the menu has too many items, levels or bytes.
	ErrMenuTooLarge = fmt.Errorf("%w: menu too large", ErrBadPayload)
	// ErrMenuEvent means an item names an event that is not on the allowlist,
	// or a payload key the event does not take.
	ErrMenuEvent = fmt.Errorf("%w: menu event not allowed", ErrBadPayload)
)

// menuEvents is the allowlist: the events a click may push, with the payload
// keys each takes. They are the events the renderer listens on for the
// actions of its tree and result menus; every value is a string except
// saveAsFile (true or false) and numOfUDTs (a count).
var menuEvents = map[string][]string{
	"alter-keyspace":              {"btnID", "datacenters", "keyspaceName", "keyspaces", "tabID", "textareaID"},
	"alter-table":                 {"btnID", "isCounterTable", "keyspaceName", "numOfUDTs", "tabID", "tableName", "tables", "textareaID", "udts"},
	"alter-udt":                   {"btnID", "keyspaceName", "numOfUDTs", "tabID", "textareaID", "udtName", "udts"},
	"axonops-integration":         {"clusterName", "connectionID", "keyspaceName", "tableName", "workareaID"},
	"copy-table":                  {"btnID", "keyspaceName", "tabID", "tableName", "textareaID"},
	"cql-desc:get":                {"connectionID", "nodeID", "saveAsFile", "scope", "tabID"},
	"cql-snippets:view":           {"connectionID", "keyspaceName", "tableName", "workareaID"},
	"cql:snippets:create":         {"datacenters"},
	"cql:snippets:metadata:fetch": {"datacenters"},
	"create-counter-table":        {"btnID", "keyspaceName", "numOfUDTs", "tabID", "tables", "textareaID", "udts"},
	"create-dba-user":             {"btnID", "datacenters", "tabID", "textareaID"},
	"create-index":                {"btnID", "keyspaceName", "tabID", "tableName", "tables", "textareaID"},
	"create-keyspace":             {"btnID", "datacenters", "keyspaces", "tabID", "textareaID"},
	"create-super-user":           {"btnID", "tabID", "textareaID"},
	"create-table":                {"btnID", "keyspaceName", "numOfUDTs", "tabID", "tables", "textareaID", "udts"},
	"create-udt":                  {"btnID", "keyspaceName", "numOfUDTs", "tabID", "textareaID", "udts"},
	"delete-row-column":           {"btnID", "isCounterTable", "keyspaceName", "tabID", "tableName", "tables", "textareaID", "udts"},
	"drop-column":                 {"btnID", "columnKind", "columnName", "keyspaceName", "tabID", "tableName", "tables", "textareaID"},
	"drop-keyspace":               {"btnID", "keyspaceName", "tabID", "textareaID"},
	"drop-table":                  {"btnID", "keyspaceName", "tabID", "tableName", "textareaID"},
	"drop-udt":                    {"btnID", "keyspaceName", "tabID", "textareaID", "udtName"},
	"find-udt-usages":             {"btnID", "keyspaceName", "tabID", "tables", "textareaID", "udtName", "views"},
	"insert-row":                  {"asJSON", "btnID", "isCounterTable", "keyspaceName", "tabID", "tableName", "tables", "textareaID", "udts"},
	"insert-statements:generate":  {"tempObjectID"},
	"reset-counters":              {"btnID", "keyspaceName", "tabID", "tableName", "tables", "textareaID"},
	"select-row":                  {"asJSON", "btnID", "isCounterTable", "keyspaceName", "tabID", "tableName", "tables", "textareaID", "udts"},
	"truncate-table":              {"btnID", "keyspaceName", "tabID", "tableName", "textareaID"},
	"update-row":                  {"btnID", "isCounterTable", "keyspaceName", "tabID", "tableName", "tables", "textareaID", "udts"},
	"workarea:close":              {"btnID"},
}

// menuRoles are the editing items a page may ask for, as electron-context-menu
// offered in a text field. A role carries no event: the shell runs the
// webview's own editing command, so the page learns nothing it could not read
// itself and the clipboard never passes through it.
var menuRoles = []string{"cut", "copy", "paste", "selectAll"}

// menuBoolKeys are the payload keys that take true or false instead of text,
// and menuCountKeys the ones that take a whole number.
var (
	menuBoolKeys  = map[string]bool{"saveAsFile": true}
	menuCountKeys = map[string]bool{"numOfUDTs": true}
)

const menuMaxCount = 1 << 20

// MenuEvents returns the names of the allowlisted events, for the status
// table and the tests.
func MenuEvents() []string {
	out := make([]string, 0, len(menuEvents))
	for e := range menuEvents {
		out = append(out, e)
	}
	return out
}

// menuItemPayload is one item as the renderer sends it. Enabled and Visible
// default to true when absent.
type menuItemPayload struct {
	Label   string            `json:"label"`
	Type    string            `json:"type"`
	Enabled *bool             `json:"enabled"`
	Visible *bool             `json:"visible"`
	Event   string            `json:"event"`
	Payload map[string]any    `json:"payload"`
	Role    string            `json:"role"`
	Submenu []menuItemPayload `json:"submenu"`
}

type showMenuPayload struct {
	Items []menuItemPayload `json:"items"`
	X     int               `json:"x"`
	Y     int               `json:"y"`
}

// menuLimiter drops requests that follow another too closely, as Electron's
// handler did.
type menuLimiter struct {
	mu   sync.Mutex
	last time.Time
	now  func() time.Time
}

func (l *menuLimiter) allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.now()
	if !l.last.IsZero() && t.Sub(l.last) <= menuMinInterval {
		return false
	}
	l.last = t
	return true
}

func contextMenuGroup(d *Deps) []Entry { return contextMenuEntries(d.Host, time.Now) }

func contextMenuEntries(host Host, now func() time.Time) []Entry {
	lim := &menuLimiter{now: now}
	replies := MenuEvents()
	return []Entry{
		Handle(Spec{
			Channel: ShowContextMenu, Kind: KindSend, Windows: []string{WindowMain},
			Targets: []string{"host:window"}, MaxPayload: ContextMenuMaxPayload, Replies: replies,
			Note: "the menu is built in Go from data; a click pushes one of the allowlisted events to the window that asked. " +
				"No click string is evaluated, an unknown event or payload key refuses the whole menu",
		}, func(_ context.Context, c Call, p showMenuPayload) (Result, error) {
			if host == nil {
				return Result{}, ErrMenuInvalid
			}
			if p.X < 0 || p.Y < 0 || p.X > menuMaxCoord || p.Y > menuMaxCoord {
				return Result{}, ErrMenuInvalid
			}
			total := 0
			items, err := buildMenu(p.Items, 0, &total)
			if err != nil {
				return Result{}, err
			}
			if len(items) == 0 {
				return Result{}, ErrMenuInvalid
			}
			if !lim.allow() {
				return Result{}, nil
			}
			window := c.Window
			err = host.ShowContextMenu(window, items, p.X, p.Y, func(it MenuItem) {
				if it.Event == "" {
					return
				}
				_ = host.Push(window, it.Event, it.Payload)
			})
			if err != nil {
				return Result{}, errMenuNotShown
			}
			return Result{}, nil
		}),
	}
}

// errMenuNotShown is returned when the shell could not pop the menu up.
var errMenuNotShown = errors.New("ipc: menu not shown")

func buildMenu(in []menuItemPayload, depth int, total *int) ([]MenuItem, error) {
	if depth > menuMaxDepth {
		return nil, ErrMenuTooLarge
	}
	if len(in) > menuMaxItems {
		return nil, ErrMenuTooLarge
	}
	out := make([]MenuItem, 0, len(in))
	for _, p := range in {
		if p.Visible != nil && !*p.Visible {
			continue
		}
		*total++
		if *total > menuMaxTotalItems {
			return nil, ErrMenuTooLarge
		}
		it, err := buildItem(p, depth, total)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}

func buildItem(p menuItemPayload, depth int, total *int) (MenuItem, error) {
	switch p.Type {
	case "", "normal":
	case "separator":
		if p.Label != "" || p.Event != "" || p.Payload != nil || len(p.Submenu) > 0 {
			return MenuItem{}, ErrMenuInvalid
		}
		return MenuItem{Separator: true}, nil
	default:
		return MenuItem{}, ErrMenuInvalid
	}
	if !validLabel(p.Label) {
		return MenuItem{}, ErrMenuInvalid
	}
	if p.Role != "" {
		if !contains(menuRoles, p.Role) || p.Event != "" || p.Payload != nil || len(p.Submenu) > 0 {
			return MenuItem{}, ErrMenuInvalid
		}
		return MenuItem{Label: p.Label, Role: p.Role, Disabled: p.Enabled != nil && !*p.Enabled}, nil
	}
	it := MenuItem{Label: p.Label, Disabled: p.Enabled != nil && !*p.Enabled}
	switch {
	case len(p.Submenu) > 0:
		if p.Event != "" || p.Payload != nil {
			return MenuItem{}, ErrMenuInvalid
		}
		sub, err := buildMenu(p.Submenu, depth+1, total)
		if err != nil {
			return MenuItem{}, err
		}
		if len(sub) == 0 {
			it.Disabled = true
		}
		it.Submenu = sub
	case p.Event == "":
		// A label that does nothing (a heading): shown, never clickable.
		if p.Payload != nil {
			return MenuItem{}, ErrMenuInvalid
		}
		it.Disabled = true
	default:
		payload, err := checkMenuEvent(p.Event, p.Payload)
		if err != nil {
			return MenuItem{}, err
		}
		it.Event, it.Payload = p.Event, payload
	}
	return it, nil
}

func validLabel(s string) bool {
	if s == "" || len(s) > menuMaxLabel*utf8.UTFMax || utf8.RuneCountInString(s) > menuMaxLabel || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// checkMenuEvent accepts an allowlisted event with a payload of its own
// keys: text values, true or false for the boolean keys and a whole number
// for the count keys.
func checkMenuEvent(event string, payload map[string]any) (map[string]any, error) {
	keys, ok := menuEvents[event]
	if !ok {
		return nil, ErrMenuEvent
	}
	out := make(map[string]any, len(payload))
	size := 0
	for k, v := range payload {
		if !contains(keys, k) {
			return nil, ErrMenuEvent
		}
		if menuBoolKeys[k] {
			b, isBool := v.(bool)
			if !isBool {
				return nil, ErrMenuInvalid
			}
			out[k] = b
			continue
		}
		if menuCountKeys[k] {
			n, isNumber := v.(float64)
			if !isNumber || n < 0 || n > menuMaxCount || n != float64(int(n)) {
				return nil, ErrMenuInvalid
			}
			out[k] = int(n)
			continue
		}
		s, isString := v.(string)
		if !isString {
			return nil, ErrMenuInvalid
		}
		if len(s) > menuMaxValue {
			return nil, ErrMenuTooLarge
		}
		size += len(s)
		if size > menuMaxPayload {
			return nil, ErrMenuTooLarge
		}
		out[k] = s
	}
	return out, nil
}
