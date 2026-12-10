package biometric

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/axonops/axonops-workbench/internal/services/keychain/keychaintest"
)

type fakeAuth struct {
	avail   bool
	err     error
	calls   int
	reasons []string
	block   chan struct{} // when set, Verify waits for it or ctx
}

func (f *fakeAuth) Available(context.Context) bool { return f.avail }

func (f *fakeAuth) Verify(ctx context.Context, reason string) error {
	f.calls++
	f.reasons = append(f.reasons, reason)
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ErrCanceled
		}
	}
	return f.err
}

func newManager(auth *fakeAuth) (*Manager, *keychaintest.Store) {
	ks := keychaintest.New()
	return NewManager(ks, auth), ks
}

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if want := []string{"SetEnabled", "Status"}; !slices.Equal(got, want) {
		t.Fatalf("methods bound to the webview = %v, want %v", got, want)
	}
	st := reflect.TypeOf(Service{})
	for i := 0; i < st.NumField(); i++ {
		if st.Field(i).Anonymous || st.Field(i).IsExported() {
			t.Fatalf("field %s would widen the bound surface", st.Field(i).Name)
		}
	}
}

func TestStatus_OffByDefault(t *testing.T) {
	m, _ := newManager(&fakeAuth{avail: true})
	s, err := m.Status(context.Background())
	if err != nil || s != (Status{Available: true, Enabled: false}) {
		t.Fatalf("status = %+v, %v", s, err)
	}
}

func TestUnlock_OffAsksNothing(t *testing.T) {
	a := &fakeAuth{avail: true, err: ErrFailed}
	m, _ := newManager(a)
	if err := m.Unlock(context.Background(), ""); err != nil || a.calls != 0 {
		t.Fatalf("unlock = %v, %d prompts", err, a.calls)
	}
}

func TestSetEnabled_OnNeedsAPassedCheck(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
	}{
		{"canceled", ErrCanceled},
		{"failed", ErrFailed},
		{"unavailable", ErrUnavailable},
		{"system error", errors.New("odd")},
	} {
		a := &fakeAuth{avail: true, err: c.err}
		m, ks := newManager(a)
		s, err := m.SetEnabled(context.Background(), true)
		if err == nil || s.Enabled {
			t.Errorf("%s: set = %+v, %v", c.name, s, err)
		}
		if _, gerr := ks.Get(context.Background(), FlagService, FlagAccount); gerr == nil {
			t.Errorf("%s: the switch was written", c.name)
		}
	}
}

func TestSetEnabled_OnAndOffWithAPassedCheck(t *testing.T) {
	a := &fakeAuth{avail: true}
	m, ks := newManager(a)
	ctx := context.Background()
	s, err := m.SetEnabled(ctx, true)
	if err != nil || !s.Enabled {
		t.Fatalf("on = %+v, %v", s, err)
	}
	if v, _ := ks.Get(ctx, FlagService, FlagAccount); v != "true" {
		t.Fatalf("switch = %q", v)
	}
	if s, _ := m.Status(ctx); !s.Enabled {
		t.Fatal("status says off")
	}
	s, err = m.SetEnabled(ctx, false)
	if err != nil || s.Enabled {
		t.Fatalf("off = %+v, %v", s, err)
	}
	if _, err := ks.Get(ctx, FlagService, FlagAccount); err == nil {
		t.Fatal("the switch is still there")
	}
	if a.calls != 2 || a.reasons[0] != Reason {
		t.Fatalf("prompts = %d %v", a.calls, a.reasons)
	}
}

func TestSetEnabled_OffNeedsAPassedCheck(t *testing.T) {
	a := &fakeAuth{avail: true}
	m, ks := newManager(a)
	ks.Seed(FlagService, FlagAccount, "true")
	a.err = ErrCanceled
	s, err := m.SetEnabled(context.Background(), false)
	if !errors.Is(err, ErrCanceled) || !s.Enabled {
		t.Fatalf("off = %+v, %v", s, err)
	}
	if v, _ := ks.Get(context.Background(), FlagService, FlagAccount); v != "true" {
		t.Fatal("the switch was cleared without a passed check")
	}
}

func TestSetEnabled_SameStateShowsNoPrompt(t *testing.T) {
	a := &fakeAuth{avail: true}
	m, _ := newManager(a)
	if s, err := m.SetEnabled(context.Background(), false); err != nil || s.Enabled || a.calls != 0 {
		t.Fatalf("set = %+v, %v, %d prompts", s, err, a.calls)
	}
}

func TestSetEnabled_UnavailableCannotBeTurnedOn(t *testing.T) {
	a := &fakeAuth{avail: false}
	m, _ := newManager(a)
	s, err := m.SetEnabled(context.Background(), true)
	if !errors.Is(err, ErrUnavailable) || s.Enabled || a.calls != 0 {
		t.Fatalf("set = %+v, %v, %d prompts", s, err, a.calls)
	}
}

func TestUnlock_OnAsksAndPassesTheAnswer(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want error
	}{
		{"passed", nil, nil},
		{"canceled", ErrCanceled, ErrCanceled},
		{"failed", ErrFailed, ErrFailed},
		{"system error is unavailable", errors.New("odd"), ErrUnavailable},
	} {
		a := &fakeAuth{avail: true, err: c.err}
		m, ks := newManager(a)
		ks.Seed(FlagService, FlagAccount, "true")
		if err := m.Unlock(context.Background(), ""); !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
			t.Errorf("%s: unlock = %v, want %v", c.name, err, c.want)
		}
		if a.calls != 1 {
			t.Errorf("%s: %d prompts", c.name, a.calls)
		}
	}
}

// The switch stays on when the hardware goes away (a closed lid): the system
// prompt then falls back to the account password, so Unlock still asks.
func TestUnlock_OnStillAsksWhenBiometryIsGone(t *testing.T) {
	a := &fakeAuth{avail: false}
	m, ks := newManager(a)
	ks.Seed(FlagService, FlagAccount, "true")
	if err := m.Unlock(context.Background(), ""); err != nil || a.calls != 1 {
		t.Fatalf("unlock = %v, %d prompts", err, a.calls)
	}
}

func TestUnlock_UnreadableSwitchFailsClosed(t *testing.T) {
	a := &fakeAuth{avail: true}
	m, ks := newManager(a)
	ks.FailWith(errors.New("keychain locked"))
	if err := m.Unlock(context.Background(), ""); !errors.Is(err, ErrSetting) {
		t.Fatalf("unlock = %v, want ErrSetting", err)
	}
	if _, err := m.Status(context.Background()); !errors.Is(err, ErrSetting) {
		t.Fatalf("status = %v, want ErrSetting", err)
	}
}

func TestUnlock_NoKeychainFailsClosed(t *testing.T) {
	m := NewManager(nil, &fakeAuth{avail: true})
	if err := m.Unlock(context.Background(), ""); !errors.Is(err, ErrSetting) {
		t.Fatalf("unlock = %v", err)
	}
}

func TestUnlock_OnePromptAtATimeAndCancelWhileWaiting(t *testing.T) {
	a := &fakeAuth{avail: true, block: make(chan struct{})}
	m, ks := newManager(a)
	ks.Seed(FlagService, FlagAccount, "true")
	first := make(chan error, 1)
	go func() { first <- m.Unlock(context.Background(), "") }()
	// Wait for the first prompt to hold the slot.
	deadline := time.Now().Add(2 * time.Second)
	for len(m.prompt) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := m.Unlock(ctx, ""); !errors.Is(err, ErrCanceled) {
		t.Fatalf("second unlock = %v, want ErrCanceled", err)
	}
	close(a.block)
	if err := <-first; err != nil {
		t.Fatalf("first unlock = %v", err)
	}
	if a.calls != 1 {
		t.Fatalf("%d prompts, want 1", a.calls)
	}
}

func TestNilAuthenticatorIsNeverAvailable(t *testing.T) {
	m := NewManager(keychaintest.New(), nil)
	s, err := m.Status(context.Background())
	if err != nil || s.Available {
		t.Fatalf("status = %+v, %v", s, err)
	}
}

func TestUnlock_PromptNamesThePlainHostOnly(t *testing.T) {
	for node, want := range map[string]string{
		"db1.example.com": "unlock the saved credentials for db1.example.com",
		"10.0.0.5":        "unlock the saved credentials for 10.0.0.5",
		"":                "unlock the saved credentials of a connection",
		"evil\nhost":      "unlock the saved credentials of a connection",
		"h\u00f6st":       "unlock the saved credentials of a connection",
	} {
		a := &fakeAuth{avail: true}
		m, ks := newManager(a)
		ks.Seed(FlagService, FlagAccount, "true")
		if err := m.Unlock(context.Background(), node); err != nil {
			t.Fatal(err)
		}
		if a.reasons[0] != want {
			t.Errorf("%q: reason = %q, want %q", node, a.reasons[0], want)
		}
	}
}
