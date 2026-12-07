package files

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

const (
	maxPathBytes     = 1024
	maxComponentLen  = 255
	maxPathDepth     = 32
	maxTitleBytes    = 128
	maxFilters       = 8
	maxFilterExts    = 16
	maxGrantNameSize = 255
)

// cleanRel validates a slash-separated path relative to a root and returns it
// in the OS form. Only canonical paths are accepted: what path.Clean would
// change (".." , "//", "./x", a trailing slash) is refused instead of
// silently rewritten. "." is the root itself and is accepted only when
// allowDot is set.
func cleanRel(rel string, allowDot bool) (string, error) {
	return cleanRelFor(rel, allowDot, runtime.GOOS == "windows")
}

// cleanRelFor is cleanRel with the Windows name rules switched by a flag, so
// they can be tested on any platform.
func cleanRelFor(rel string, allowDot, windows bool) (string, error) {
	if rel == "" || len(rel) > maxPathBytes || !utf8.ValidString(rel) {
		return "", ErrInvalidPath
	}
	if rel == "." {
		if !allowDot {
			return "", ErrInvalidPath
		}
		return ".", nil
	}
	if strings.ContainsRune(rel, '\\') || path.IsAbs(rel) || path.Clean(rel) != rel {
		return "", ErrInvalidPath
	}
	parts := strings.Split(rel, "/")
	if len(parts) > maxPathDepth {
		return "", ErrInvalidPath
	}
	for _, p := range parts {
		if err := checkComponentFor(p, windows); err != nil {
			return "", err
		}
	}
	native := filepath.FromSlash(rel)
	if !filepath.IsLocal(native) {
		return "", ErrInvalidPath
	}
	return native, nil
}

// checkComponent validates one file name for the running platform.
func checkComponent(p string) error {
	return checkComponentFor(p, runtime.GOOS == "windows")
}

// checkComponentFor validates one file name. With windows set it also applies
// the Win32 name rules: os.Root works at the NT layer, which keeps a trailing
// dot or space, while Win32 callers (Explorer, child processes) strip it, so
// "a." and "a" would be two names for one file. Reserved device names (also
// with an extension), alternate data streams and the characters Win32
// forbids are refused for the same reason.
func checkComponentFor(p string, windows bool) error {
	if p == "" || p == "." || p == ".." || len(p) > maxComponentLen || !utf8.ValidString(p) || strings.ContainsAny(p, `/\`) {
		return ErrInvalidPath
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return ErrInvalidPath
		}
	}
	if windows {
		if strings.ContainsAny(p, `:<>"|?*`) || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") || isWindowsReserved(p) {
			return ErrInvalidPath
		}
	}
	return nil
}

// isWindowsReserved reports whether name is a DOS device name. It is
// stricter than the standard library: a device name followed by an extension
// ("CON.txt") is refused too, because older Windows versions still treat it
// as the device. The device part ends at the first dot or colon, and
// trailing spaces before it are ignored.
func isWindowsReserved(name string) bool {
	base := name
	if i := strings.IndexAny(base, ".:"); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimRight(base, " ")
	up := strings.ToUpper(base)
	switch up {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(up) == 4 && (strings.HasPrefix(up, "COM") || strings.HasPrefix(up, "LPT")) && up[3] >= '1' && up[3] <= '9' {
		return true
	}
	if len(up) == 5 && (strings.HasPrefix(up, "COM") || strings.HasPrefix(up, "LPT")) {
		switch up[3:] {
		case "\u00b2", "\u00b3", "\u00b9":
			return true
		}
	}
	return false
}

// isInside reports whether child is dir itself or below it (both cleaned OS
// paths from cleanRel).
func isInside(dir, child string) bool {
	if dir == "." {
		return true
	}
	return child == dir || strings.HasPrefix(child, dir+string(filepath.Separator))
}
