package keychain

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/keychain/keychaintest"
)

func TestService_BoundSurface(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	slices.Sort(got)
	if want := []string{"Delete", "Get", "Set"}; !slices.Equal(got, want) {
		t.Fatalf("methods bound to the webview = %v, want %v", got, want)
	}
	st := reflect.TypeOf(Service{})
	for i := 0; i < st.NumField(); i++ {
		if st.Field(i).Anonymous || st.Field(i).IsExported() {
			t.Fatalf("field %s would widen the bound surface", st.Field(i).Name)
		}
	}
}

func TestService_SlotsUseKeytarNames(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		slot, id, service, account string
	}{
		{SlotClusterSecrets, "abc-1", "AxonOpsWorkbenchClustersSecrets", "abc-1"},
		{SlotVarsManifest, "", "AxonOpsWorkbenchVarsManifest", "content"},
		{SlotVarsValues, "", "AxonOpsWorkbenchVarsValues", "content"},
		{SlotContentProtection, "", "AxonOpsWorkbenchContentProtection", "value"},
	}
	for _, c := range cases {
		t.Run(c.slot, func(t *testing.T) {
			ks := keychaintest.New()
			ks.Seed(c.service, c.account, "from-electron")
			s := NewService(ks)
			if v, err := s.Get(ctx, c.slot, c.id); err != nil || v != "from-electron" {
				t.Fatalf("Get = %q, %v", v, err)
			}
			if err := s.Set(ctx, c.slot, c.id, "new"); err != nil {
				t.Fatal(err)
			}
			if v, _ := ks.Get(ctx, c.service, c.account); v != "new" {
				t.Fatalf("stored %q", v)
			}
		})
	}
}

func TestService_Refusals_NeverReachTheStore(t *testing.T) {
	ctx := context.Background()
	ks := keychaintest.New()
	ks.Seed(crypto.PrivateKeyService, crypto.KeyAccount, "PRIVATE")
	s := NewService(ks)
	long := strings.Repeat("a", maxIDBytes+1)

	cases := []struct {
		name string
		call func() error
		want error
	}{
		{"key pair as slot", func() error { _, e := s.Get(ctx, crypto.PrivateKeyService, ""); return e }, ErrInvalidSlot},
		{"key pair slot with id", func() error { _, e := s.Get(ctx, crypto.PrivateKeyService, "key"); return e }, ErrInvalidSlot},
		{"raw service name", func() error { _, e := s.Get(ctx, "AxonOpsWorkbenchClustersSecrets", "x"); return e }, ErrInvalidSlot},
		{"empty slot", func() error { _, e := s.Get(ctx, "", ""); return e }, ErrInvalidSlot},
		{"set unknown slot", func() error { return s.Set(ctx, "nope", "", "v") }, ErrInvalidSlot},
		{"delete unknown slot", func() error { return s.Delete(ctx, "nope", "x") }, ErrInvalidSlot},
		{"fixed slot with id", func() error { _, e := s.Get(ctx, SlotVarsValues, "x"); return e }, ErrInvalidSlot},
		{"set fixed slot with id", func() error { return s.Set(ctx, SlotContentProtection, "x", "v") }, ErrInvalidSlot},
		{"slot of the removed assistant", func() error { _, e := s.Get(ctx, "aiAssistant", ""); return e }, ErrInvalidSlot},
		{"delete fixed slot", func() error { return s.Delete(ctx, SlotVarsValues, "") }, ErrInvalidSlot},
		{"empty id", func() error { _, e := s.Get(ctx, SlotClusterSecrets, ""); return e }, ErrInvalidID},
		{"slash in id", func() error { _, e := s.Get(ctx, SlotClusterSecrets, "a/b"); return e }, ErrInvalidID},
		{"colon in id", func() error { return s.Set(ctx, SlotClusterSecrets, "a:b", "v") }, ErrInvalidID},
		{"control char in id", func() error { return s.Delete(ctx, SlotClusterSecrets, "a\nb") }, ErrInvalidID},
		{"NUL in id", func() error { _, e := s.Get(ctx, SlotClusterSecrets, "a\x00"); return e }, ErrInvalidID},
		{"DEL in id", func() error { _, e := s.Get(ctx, SlotClusterSecrets, "a\x7f"); return e }, ErrInvalidID},
		{"long id", func() error { _, e := s.Get(ctx, SlotClusterSecrets, long); return e }, ErrInvalidID},
		{"invalid utf8 id", func() error { _, e := s.Get(ctx, SlotClusterSecrets, "\xff"); return e }, ErrInvalidID},
		{"NUL value", func() error { return s.Set(ctx, SlotVarsValues, "", "a\x00b") }, ErrInvalidValue},
		{"invalid utf8 value", func() error { return s.Set(ctx, SlotVarsValues, "", "\xff") }, ErrInvalidValue},
		{"huge value", func() error { return s.Set(ctx, SlotVarsValues, "", strings.Repeat("a", MaxValueBytes+1)) }, ErrTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); err != c.want {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
	if n := len(ks.Calls()); n != 0 {
		t.Fatalf("store reached %d times: %v", n, ks.Calls())
	}
}

func TestService_NoSlotReachesTheKeyPair(t *testing.T) {
	for name, d := range slots {
		if isKeyPairService(d.service) {
			t.Errorf("slot %s maps to key pair service %s", name, d.service)
		}
	}
}

func TestService_MaxValue_Accepted(t *testing.T) {
	ks := keychaintest.New()
	if err := NewService(ks).Set(context.Background(), SlotVarsValues, "", strings.Repeat("a", MaxValueBytes)); err != nil {
		t.Fatal(err)
	}
}

func TestService_Errors_AreBareSentinels(t *testing.T) {
	ctx := context.Background()
	leak := errors.New("open /home/u/.local/share/keyrings/login.keyring: secret-token-123")
	cases := []struct {
		name  string
		store error
		want  error
	}{
		{"absent", crypto.ErrKeyNotFound, ErrNotFound},
		{"too large", crypto.ErrValueTooLarge, ErrTooLarge},
		{"store failure", crypto.ErrKeyStore, ErrUnavailable},
		{"wrapped store failure", errors.Join(leak, crypto.ErrKeyStore), ErrUnavailable},
		{"unknown", leak, ErrUnavailable},
		{"cancelled", context.Canceled, context.Canceled},
		{"deadline", context.DeadlineExceeded, context.DeadlineExceeded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ks := keychaintest.New()
			ks.FailWith(c.store)
			s := NewService(ks)
			_, gerr := s.Get(ctx, SlotClusterSecrets, "id")
			serr := s.Set(ctx, SlotClusterSecrets, "id", "v")
			derr := s.Delete(ctx, SlotClusterSecrets, "id")
			for _, err := range []error{gerr, serr, derr} {
				if err != c.want {
					t.Errorf("got %v, want bare %v", err, c.want)
				}
			}
		})
	}
}

func TestService_CancelledContext(t *testing.T) {
	ks := keychaintest.New()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := NewService(ks)
	if _, err := s.Get(ctx, SlotVarsManifest, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("Get: %v", err)
	}
	if err := s.Set(ctx, SlotVarsManifest, "", "v"); !errors.Is(err, context.Canceled) {
		t.Errorf("Set: %v", err)
	}
}

func TestService_Delete(t *testing.T) {
	ctx := context.Background()
	ks := keychaintest.New()
	s := NewService(ks)
	if err := s.Set(ctx, SlotClusterSecrets, "c1", `{"password":"x"}`); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, SlotClusterSecrets, "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, SlotClusterSecrets, "c1"); err != ErrNotFound {
		t.Fatalf("after delete: %v", err)
	}
	if err := s.Delete(ctx, SlotClusterSecrets, "c1"); err != nil {
		t.Fatalf("deleting an absent value: %v", err)
	}
}

func TestService_OverStore_WindowsLimit(t *testing.T) {
	f := newFake()
	f.limit = maxWindowsBlob
	s := NewService(newStore(f))
	ctx := context.Background()
	if err := s.Set(ctx, SlotVarsValues, "", strings.Repeat("a", maxWindowsBlob)); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(ctx, SlotVarsValues, "", strings.Repeat("a", maxWindowsBlob+1)); err != ErrTooLarge {
		t.Fatalf("got %v", err)
	}
	if v, _ := s.Get(ctx, SlotVarsValues, ""); len(v) != maxWindowsBlob {
		t.Fatalf("stored value changed: %d bytes", len(v))
	}
}
