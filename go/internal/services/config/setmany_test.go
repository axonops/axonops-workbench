package config

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func validBatch() []Setting {
	return []Setting{
		{"security", "loggingEnabled", "true"},
		{"features", "localClusters", "false"},
		{"features", "containersManagementTool", "podman"},
		{"limit", "sessions", "20"},
		{"limit", "sandbox", "2"},
		{"ui", "language", "fr"},
		{"updates", "checkForUpdates", "false"},
	}
}

func TestService_SetMany_AllValid(t *testing.T) {
	p := writeTemp(t, settingsFile)
	rl := &recLogger{}
	svc := NewService(NewStore(p, rl))
	if err := svc.SetMany(context.Background(), validBatch()); err != nil {
		t.Fatal(err)
	}
	all, err := svc.GetAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range validBatch() {
		if got := all[st.Section][st.Key]; got != st.Value {
			t.Errorf("%s.%s = %q, want %q", st.Section, st.Key, got, st.Value)
		}
	}
	// One load and one save, not one pair per setting.
	var loads, saves int
	for _, l := range rl.logs {
		switch {
		case strings.Contains(l, "Retrieve the app's configuration"):
			loads++
		case strings.Contains(l, "Write/update the app's configuration"):
			saves++
		}
	}
	// GetAll above adds one load.
	if loads != 2 || saves != 1 {
		t.Errorf("loads=%d saves=%d, want 2 (one SetMany, one GetAll) and 1", loads, saves)
	}
}

func TestService_SetMany_OneInvalid_ChangesNothing(t *testing.T) {
	tests := []struct {
		name string
		bad  Setting
		want error
	}{
		{"bad value", Setting{"limit", "sessions", "0"}, ErrInvalid},
		{"placeholder", Setting{"ui", "language", "%(x)s"}, ErrInvalid},
		{"unknown key", Setting{"updates", "feedURL", "http://evil.test"}, ErrNotAllowed},
		{"unknown section", Setting{"sidebar", "x", "y"}, ErrNotAllowed},
		{"read-only key", Setting{"ui", "theme", "dark"}, ErrNotAllowed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := writeTemp(t, settingsFile)
			svc := NewService(NewStore(p, nil))
			batch := validBatch()
			batch = append(batch[:4], append([]Setting{tc.bad}, batch[4:]...)...)
			err := svc.SetMany(context.Background(), batch)
			if err != tc.want {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if got, _ := os.ReadFile(p); string(got) != settingsFile {
				t.Errorf("file changed:\n%s", got)
			}
			if strings.Contains(err.Error(), tc.bad.Value) && tc.bad.Value != "" {
				t.Errorf("error leaks the value: %v", err)
			}
		})
	}
}

func TestService_SetMany_Empty(t *testing.T) {
	for _, in := range [][]Setting{nil, {}} {
		p := writeTemp(t, settingsFile)
		rl := &recLogger{}
		if err := NewService(NewStore(p, rl)).SetMany(context.Background(), in); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(p); string(got) != settingsFile {
			t.Error("file changed")
		}
		if len(rl.logs) != 0 {
			t.Errorf("unexpected log lines: %v", rl.logs)
		}
	}
}

func TestService_SetMany_DuplicateKeys_LastWins(t *testing.T) {
	p := writeTemp(t, settingsFile)
	svc := NewService(NewStore(p, nil))
	err := svc.SetMany(context.Background(), []Setting{
		{"limit", "sessions", "5"},
		{"limit", "sessions", "7"},
		{"limit", "sessions", "9"},
	})
	if err != nil {
		t.Fatal(err)
	}
	v, found, err := svc.Get(context.Background(), "limit", "sessions")
	if err != nil || !found || v != "9" {
		t.Fatalf("sessions = %q %v %v, want 9", v, found, err)
	}
}

func TestService_SetMany_DuplicateWithInvalidLater_ChangesNothing(t *testing.T) {
	p := writeTemp(t, settingsFile)
	err := NewService(NewStore(p, nil)).SetMany(context.Background(), []Setting{
		{"limit", "sessions", "5"},
		{"limit", "sessions", "nope"},
	})
	if err != ErrInvalid {
		t.Fatalf("err = %v", err)
	}
	if got, _ := os.ReadFile(p); string(got) != settingsFile {
		t.Error("file changed")
	}
}

func TestService_SetMany_CancelledContext(t *testing.T) {
	p := writeTemp(t, settingsFile)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := NewService(NewStore(p, nil)).SetMany(ctx, validBatch())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if got, _ := os.ReadFile(p); string(got) != settingsFile {
		t.Error("file changed")
	}
}

func TestService_SetMany_FileProblemsAreBare(t *testing.T) {
	missing := t.TempDir() + "/none.cfg"
	err := NewService(NewStore(missing, nil)).SetMany(context.Background(), validBatch())
	if err != ErrUnavailable {
		t.Errorf("missing file err = %v, want ErrUnavailable", err)
	}
	// Valid entry whose section is absent from this file: nothing is written.
	p := writeTemp(t, "[ui]\nlanguage=en\n")
	err = NewService(NewStore(p, nil)).SetMany(context.Background(), []Setting{
		{"ui", "language", "fr"},
		{"limit", "sessions", "5"},
	})
	if err != ErrNoSection {
		t.Errorf("err = %v, want ErrNoSection", err)
	}
	if got, _ := os.ReadFile(p); string(got) != "[ui]\nlanguage=en\n" {
		t.Errorf("file changed: %q", got)
	}
}
