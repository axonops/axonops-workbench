package probe

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSave(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    Summary
		wantErr error
		anyErr  bool
	}{
		{name: "mixed", raw: `{"checks":[{"name":"a","status":"pass"},{"name":"b","status":"skip"},{"name":"c","status":"fail"},{"name":"d","status":"weird"}]}`, want: Summary{Pass: 1, Skip: 1, Fail: 2}},
		{name: "no checks", raw: `{"checks":[]}`, wantErr: ErrNoChecks},
		{name: "not json", raw: `nope`, anyErr: true},
		{name: "too large", raw: strings.Repeat("x", MaxReportBytes+1), wantErr: ErrTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "out.json")
			got, err := NewRecorder(path).Save(tt.raw)
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("got %v, want %v", err, tt.wantErr)
			}
			if tt.anyErr && err == nil {
				t.Fatal("expected error")
			}
			if tt.wantErr != nil || tt.anyErr {
				if _, serr := os.Stat(path); serr == nil {
					t.Fatal("invalid report must not be written")
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tt.want)
			}
			b, _ := os.ReadFile(path)
			if string(b) != tt.raw {
				t.Fatalf("file content mismatch: %s", b)
			}
		})
	}
}

func TestSave_NoPath_Errors(t *testing.T) {
	if _, err := NewRecorder("").Save(`{"checks":[{"name":"a","status":"pass"}]}`); !errors.Is(err, ErrNoOutPath) {
		t.Fatalf("got %v", err)
	}
}

func TestSave_UnwritableDir_Errors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "out.json")
	if _, err := NewRecorder(path).Save(`{"checks":[{"name":"a","status":"pass"}]}`); err == nil {
		t.Fatal("expected error")
	}
}
