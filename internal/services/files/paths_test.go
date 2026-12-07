package files

import (
	"context"
	"strings"
	"testing"
)

func TestCleanRel_Rejects(t *testing.T) {
	bad := []string{
		"", "..", "../x", "a/../../x", "a/..", "/etc/passwd", "/", "a//b", "a/", "./a", "a/./b",
		`a\b`, `..\x`, `C:\x`, "a\x00b", "a\nb", "a\x7fb", "\xff\xfe", ".",
		strings.Repeat("a", 256), strings.Repeat("a/", 40) + "a", strings.Repeat("a", maxPathBytes+1),
	}
	for _, rel := range bad {
		t.Run(strings.ReplaceAll(rel, "\x00", "NUL"), func(t *testing.T) {
			if _, err := cleanRel(rel, false); err != ErrInvalidPath {
				t.Fatalf("cleanRel(%q) = %v, want ErrInvalidPath", rel, err)
			}
		})
	}
}

func TestCleanRel_Accepts(t *testing.T) {
	for _, rel := range []string{"a", "a/b/c.json", "My Workspace/connections.json", "a.b/.hidden", "..a", "a..", "ünï"} {
		if _, err := cleanRel(rel, false); err != nil {
			t.Errorf("cleanRel(%q) = %v", rel, err)
		}
	}
	if got, err := cleanRel(".", true); err != nil || got != "." {
		t.Errorf("cleanRel(., allowDot) = %q, %v", got, err)
	}
}

func TestManager_TraversalIsRejectedEverywhere(t *testing.T) {
	e := newEnv(t, Limits{})
	secret := e.outside("secret.txt", "top secret")
	ctx := context.Background()
	for _, rel := range []string{"../outside/secret.txt", secret, "a/../../outside/secret.txt", `..\outside\secret.txt`} {
		t.Run(rel, func(t *testing.T) {
			_, err := e.m.ReadFile(ctx, "ws", rel)
			wantErr(t, err, ErrInvalidPath)
			wantErr(t, e.m.WriteFile(ctx, "ws", rel, []byte("x")), ErrInvalidPath)
			wantErr(t, e.m.AppendFile(ctx, "ws", rel, []byte("x")), ErrInvalidPath)
			wantErr(t, e.m.Mkdir(ctx, "ws", rel), ErrInvalidPath)
			wantErr(t, e.m.Remove(ctx, "ws", rel), ErrInvalidPath)
			wantErr(t, e.m.RemoveTree(ctx, "ws", rel), ErrInvalidPath)
			wantErr(t, e.m.Rename(ctx, "ws", rel, "x"), ErrInvalidPath)
			wantErr(t, e.m.Rename(ctx, "ws", "x", rel), ErrInvalidPath)
			wantErr(t, e.m.Copy(ctx, "ws", rel, "x"), ErrInvalidPath)
			wantErr(t, e.m.Copy(ctx, "ws", "x", rel), ErrInvalidPath)
			_, err = e.m.Stat(ctx, "ws", rel)
			wantErr(t, err, ErrInvalidPath)
			_, err = e.m.List(ctx, "ws", rel)
			wantErr(t, err, ErrInvalidPath)
		})
	}
	if got := e.read(secret); got != "top secret" {
		t.Fatalf("outside file changed: %q", got)
	}
}

func TestManager_MutatingTheRootItselfIsRejected(t *testing.T) {
	e := newEnv(t, Limits{})
	ctx := context.Background()
	wantErr(t, e.m.Remove(ctx, "ws", "."), ErrInvalidPath)
	wantErr(t, e.m.RemoveTree(ctx, "ws", "."), ErrInvalidPath)
	wantErr(t, e.m.Mkdir(ctx, "ws", "."), ErrInvalidPath)
	wantErr(t, e.m.WriteFile(ctx, "ws", ".", nil), ErrInvalidPath)
	wantErr(t, e.m.Rename(ctx, "ws", ".", "x"), ErrInvalidPath)
}

func TestManager_UnknownRoot(t *testing.T) {
	e := newEnv(t, Limits{})
	for _, name := range []string{"", "nope", "../ws", "WS", e.ws} {
		_, err := e.m.ReadFile(context.Background(), name, "a")
		wantErr(t, err, ErrUnknownRoot)
	}
}

func TestCleanRelFor_WindowsRules(t *testing.T) {
	bad := []string{
		"CON.txt", "con", "NUL", "aux.tar.gz", "COM1", "lpt9.log", "COM²", "CONIN$", "CON .txt", "CON:x",
		"a.", "a ", "a..", "x.blob ", "x.blob.", "dir./f", "dir /f", "d/a.",
		"a::$DATA", "a:b", ":", "a<b", "a>b", `a"b`, "a|b", "a?b", "a*b",
	}
	for _, rel := range bad {
		t.Run("win/"+rel, func(t *testing.T) {
			if _, err := cleanRelFor(rel, false, true); err != ErrInvalidPath {
				t.Fatalf("cleanRelFor(%q, windows) = %v, want ErrInvalidPath", rel, err)
			}
			if err := checkComponentFor(rel, true); rel != "dir./f" && rel != "dir /f" && rel != "d/a." && err != ErrInvalidPath {
				t.Fatalf("checkComponentFor(%q, windows) = %v, want ErrInvalidPath", rel, err)
			}
		})
	}
	for _, rel := range []string{"a", "a.b", "COM0", "COM10", "CONSOLE", "my CON", "x.blob", "a b", ".hidden", "..a", "ünï"} {
		if _, err := cleanRelFor(rel, false, true); err != nil {
			t.Errorf("cleanRelFor(%q, windows) = %v, want ok", rel, err)
		}
	}
}

func TestIsWindowsReserved(t *testing.T) {
	for name, want := range map[string]bool{
		"CON": true, "con": true, "Prn": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true,
		"COM1": true, "com9": true, "LPT1": true, "lpt9": true, "COM²": true, "LPT³": true, "COM¹": true,
		"CON.txt": true, "nul.tar.gz": true, "CON ": true, "CON .x": true, "con:stream": true,
		"COM0": false, "COM10": false, "LPT0": false, "CONSOLE": false, "NULL": false, "AUXILIARY": false,
		"my.CON": false, "xCON": false, "": false, "COM": false,
	} {
		if got := isWindowsReserved(name); got != want {
			t.Errorf("isWindowsReserved(%q) = %v, want %v", name, got, want)
		}
	}
}

// A name is refused by the Windows rules whatever it is the name of: a file,
// a folder in the middle of a path, or the last component.
func TestCleanRelFor_WindowsRulesApplyToEveryComponent(t *testing.T) {
	for _, rel := range []string{"CON/a", "a/NUL/b", "a/b/COM1.txt", "ok/trail./x", "ok/sp /x", "a/b:c/d", "a/b/c?"} {
		if _, err := cleanRelFor(rel, false, true); err != ErrInvalidPath {
			t.Errorf("cleanRelFor(%q, windows) = %v, want ErrInvalidPath", rel, err)
		}
		if _, err := cleanRelFor(rel, false, false); err != nil {
			t.Errorf("cleanRelFor(%q, !windows) = %v, want ok", rel, err)
		}
	}
}

func TestCleanRelFor_WindowsBackslashAndDriveAreRefusedEverywhere(t *testing.T) {
	for _, rel := range []string{`a\b`, `C:\x`, `\\server\share`, `a/..\b`} {
		for _, win := range []bool{false, true} {
			if _, err := cleanRelFor(rel, false, win); err != ErrInvalidPath {
				t.Errorf("cleanRelFor(%q, %v) = %v, want ErrInvalidPath", rel, win, err)
			}
		}
	}
}

func TestCleanRelFor_WindowsRulesOffElsewhere(t *testing.T) {
	for _, rel := range []string{"CON.txt", "a.", "a ", "a..", "a:b", "x.blob "} {
		if _, err := cleanRelFor(rel, false, false); err != nil {
			t.Errorf("cleanRelFor(%q, !windows) = %v, want ok", rel, err)
		}
	}
}
