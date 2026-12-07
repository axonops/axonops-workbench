package crypto

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func exportedMethods(v any) []string {
	t := reflect.TypeOf(v)
	var names []string
	for i := 0; i < t.NumMethod(); i++ {
		names = append(names, t.Method(i).Name)
	}
	slices.Sort(names)
	return names
}

func TestService_BoundSurface(t *testing.T) {
	want := []string{"Decrypt", "Encrypt"}
	if got := exportedMethods(&Service{}); !slices.Equal(got, want) {
		t.Fatalf("methods bound to the webview = %v, want %v", got, want)
	}
	typ := reflect.TypeOf(Service{})
	for i := 0; i < typ.NumField(); i++ {
		if typ.Field(i).Anonymous || typ.Field(i).IsExported() {
			t.Fatalf("field %s would widen the bound surface", typ.Field(i).Name)
		}
	}
}

func TestService_RoundTrip(t *testing.T) {
	m, _ := newTestManager(t, newMemStore())
	s := NewService(m)
	ctx := context.Background()
	ct, err := s.Encrypt(ctx, "cassandra")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Decrypt(ctx, ct)
	if err != nil || got != "cassandra" {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := s.Decrypt(ctx, ""); err != nil || got != "" {
		t.Fatalf("empty: %q, %v", got, err)
	}
}

func TestService_Errors_AreBareSentinels(t *testing.T) {
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	cases := []struct {
		name string
		call func() error
		want error
	}{
		{"garbage ciphertext", func() error {
			m, _ := newTestManager(t, newMemStore())
			_, _ = m.PublicKey(ctx)
			_, err := NewService(m).Decrypt(ctx, "garbage!")
			return err
		}, ErrInvalidCiphertext},
		{"no private key", func() error {
			m, _ := newTestManager(t, newMemStore())
			_, err := NewService(m).Decrypt(ctx, "AAAA")
			return err
		}, ErrKeyNotFound},
		{"oversized plaintext", func() error {
			m, _ := newTestManager(t, newMemStore())
			_, err := NewService(m).Encrypt(ctx, strings.Repeat("a", MaxPlaintextBytes+1))
			return err
		}, ErrTooLarge},
		{"store failure", func() error {
			m, _ := newTestManager(t, &failingStore{KeyStore: newMemStore(), failGet: map[string]bool{PublicKeyService: true}})
			_, err := NewService(m).Encrypt(ctx, "x")
			return err
		}, ErrKeyStore},
		{"stored key corrupt", func() error {
			st := newMemStore()
			_ = st.Set(ctx, PublicKeyService, KeyAccount, "junk")
			m, _ := newTestManager(t, st)
			_, err := NewService(m).Encrypt(ctx, "x")
			return err
		}, ErrInvalidKey},
		{"cancelled", func() error {
			m, _ := newTestManager(t, newMemStore())
			_, err := NewService(m).Encrypt(cancelled, "x")
			return err
		}, context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			if err != tc.want { //nolint:errorlint // the facade must return the sentinel itself, not a wrapper
				t.Fatalf("err = %#v, want exactly %v", err, tc.want)
			}
		})
	}
}

func TestPublic_UnknownErrorMapsToKeyStore(t *testing.T) {
	if got := public(errors.New("path /home/u/.keys leaked")); got != ErrKeyStore { //nolint:errorlint
		t.Fatalf("got %v", got)
	}
	if public(nil) != nil {
		t.Fatal("nil must stay nil")
	}
}
