package files

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisplayPath(t *testing.T) {
	tests := []struct {
		name, goos, home, dir, want string
	}{
		{"below home", "linux", "/home/u", "/home/u/Documents/Team", "~/Documents/Team"},
		{"home itself", "linux", "/home/u", "/home/u", "~"},
		{"elsewhere shows only the name", "linux", "/home/u", "/mnt/secret/disk/Team", "…/Team"},
		{"a sibling of home is not below it", "linux", "/home/u", "/home/user2/x", "…/x"},
		{"linux is case sensitive", "linux", "/home/u", "/HOME/U/x", "…/x"},
		{"no home known", "linux", "", "/home/u/x", "…/x"},
		{"root", "linux", "/home/u", "/", "…"},
		{"macos folds case", "darwin", "/Users/u", "/users/U/Docs", "~/Docs"},
		{"windows below home", "windows", `C:\Users\u`, `C:\Users\u\Documents\Team`, `~\Documents\Team`},
		{"windows folds case", "windows", `C:\Users\u`, `c:\users\U\Team`, `~\Team`},
		{"windows other drive", "windows", `C:\Users\u`, `D:\Data\Team`, `…\Team`},
		{"windows drive root", "windows", `C:\Users\u`, `D:\`, `…\D:`},
		{"markup is replaced", "linux", "/home/u", `/home/u/a"b<i>&'c` + "`", "~/a_b_i___c_"},
		{"controls and overrides are replaced", "linux", "/home/u", "/home/u/a\nb\u202ec", "~/a_b_c"},
		{"invalid utf-8", "linux", "/home/u", "/home/u/a\xffb", "~/a_b"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DisplayPath(tc.goos, tc.home, tc.dir); got != tc.want {
				t.Fatalf("DisplayPath(%q, %q, %q) = %q, want %q", tc.goos, tc.home, tc.dir, got, tc.want)
			}
		})
	}
}

func TestDisplayPath_IsShort(t *testing.T) {
	got := DisplayPath("linux", "/h", "/h/"+strings.Repeat("é", 500))
	if r := []rune(got); len(r) != maxDisplayRunes+1 || r[len(r)-1] != '…' {
		t.Fatalf("display has %d runes: %q", len(r), got)
	}
}

func TestChooseFolder_GrantCarriesADisplayValueNotThePath(t *testing.T) {
	e := newEnv(t, Limits{})
	e.dlg.answers = [][]string{{e.out}}
	gs, err := e.m.ChooseFolder(context.Background(), ChooseOptions{})
	if err != nil || len(gs) != 1 {
		t.Fatalf("grants = %v, %v", gs, err)
	}
	if gs[0].Display != "…"+string(filepath.Separator)+"outside" || gs[0].Name != "outside" {
		t.Fatalf("grant = %+v", gs[0])
	}

	e.m.home = e.dir
	e.dlg.answers = [][]string{{e.out}}
	if gs, err = e.m.ChooseFolder(context.Background(), ChooseOptions{}); err != nil || gs[0].Display != "~"+string(filepath.Separator)+"outside" {
		t.Fatalf("grants = %+v, %v", gs, err)
	}
}

func TestChooseOpenFile_GrantHasNoDisplayValue(t *testing.T) {
	e := newEnv(t, Limits{})
	e.dlg.answers = [][]string{{e.outside("k.pem", "x")}}
	gs, err := e.m.ChooseOpenFile(context.Background(), ChooseOptions{})
	if err != nil || len(gs) != 1 || gs[0].Display != "" {
		t.Fatalf("grants = %+v, %v", gs, err)
	}
}
