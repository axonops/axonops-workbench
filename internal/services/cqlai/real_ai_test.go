//go:build cqlai_public

package cqlai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The probe goes through pkg/ai, with the application's HTTP client, and
// sorts the provider's answer into the package's failures.
func TestAIProbe_SortsTheProvidersAnswer(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		kind   error
	}{
		"refused key":   {401, `{"error":{"message":"bad key"}}`, ErrAIAuth},
		"unknown model": {404, `{"error":{"message":"no such model"}}`, ErrAIModel},
		"rate limited":  {429, `{"error":{"message":"slow down"}}`, ErrAIRateLimit},
	} {
		used := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		inner := srv.Client().Transport
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			used = true
			return inner.RoundTrip(r)
		})}
		err := NewAIProbe().Check(context.Background(), AIConfig{Provider: "ollama", Model: "llama3", URL: srv.URL, HTTPClient: client})
		srv.Close()
		var f *AIFailure
		if !errors.As(err, &f) || !errors.Is(err, c.kind) || f.Status != c.status || f.Message == "" {
			t.Errorf("%s: err = %v (%+v)", name, err, f)
		}
		if !used {
			t.Errorf("%s: the given HTTP client was not used", name)
		}
	}
}

func TestAIProbe_ListsModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"llama3:8b"},{"id":"mistral"}]}`)
	}))
	defer srv.Close()
	models, err := NewAIProbe().Models(context.Background(), AIConfig{Provider: "ollama", URL: srv.URL, HTTPClient: srv.Client()})
	if err != nil || len(models) != 2 {
		t.Fatalf("models = %v, %v", models, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
