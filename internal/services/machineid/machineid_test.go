package machineid

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

func src(v string, err error) Source { return func() (string, error) { return v, err } }

func TestID_IsStableHashedAndHidesTheRawID(t *testing.T) {
	raw := "4F3A2B1C-RAW-MACHINE-ID-0001"
	s := NewServiceFrom(src(raw+"\n", nil))
	a, err := s.ID(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !hex32.MatchString(a) {
		t.Fatalf("id %q is not 32 hex characters", a)
	}
	if strings.Contains(strings.ToLower(a), strings.ToLower(raw)) || strings.Contains(a, "raw") {
		t.Fatal("the id contains the raw machine id")
	}
	b, _ := NewServiceFrom(src(strings.ToLower(raw), nil)).ID(context.Background())
	if a != b {
		t.Fatalf("a new service over the same machine gave %q, want %q (case and trailing newline must not matter)", b, a)
	}
	other, _ := NewServiceFrom(src("another-machine", nil)).ID(context.Background())
	if other == a {
		t.Fatal("two machines share an id")
	}
}

func TestID_ReadsTheSourceOnce(t *testing.T) {
	var n atomic.Int32
	s := NewServiceFrom(func() (string, error) { n.Add(1); return "abc", nil })
	for i := 0; i < 3; i++ {
		if _, err := s.ID(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("source read %d times", n.Load())
	}
}

func TestID_Unavailable(t *testing.T) {
	for name, s := range map[string]*Service{
		"error":   NewServiceFrom(src("", errors.New("/etc/machine-id: permission denied secret-path"))),
		"empty":   NewServiceFrom(src("  \n", nil)),
		"no func": NewServiceFrom(nil),
	} {
		id, err := s.ID(context.Background())
		if !errors.Is(err, ErrUnavailable) || id != "" {
			t.Errorf("%s: got %q, %v", name, id, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret-path") {
			t.Errorf("%s: the error carries the source's text", name)
		}
	}
}

func TestID_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewServiceFrom(src("x", nil)).ID(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestBoundSurface_OnlyID(t *testing.T) {
	typ := reflect.TypeFor[*Service]()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "ID" {
		t.Fatalf("the bound surface is %d methods, want only ID", typ.NumMethod())
	}
}

func TestPlatformSource_OnThisMachine(t *testing.T) {
	// A container without a machine ID is a legitimate outcome; the id then
	// is unavailable, never a made-up value.
	id, err := NewService().ID(context.Background())
	if err != nil && !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if err == nil && !hex32.MatchString(id) {
		t.Fatalf("id %q", id)
	}
}
