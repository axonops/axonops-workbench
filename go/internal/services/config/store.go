// Package config reads and writes app-config.cfg, the INI file that holds
// the workbench settings.
//
// Two layers exist on purpose. Store does the file work and is meant for Go
// code only (startup merge, temp sweep). Service is the narrow facade bound to
// the webview: every exported method of a bound service is callable by the
// renderer, so Service exposes only Get, GetAll and the allowlisted Set and SetMany, and
// never takes a path.
package config

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// FileName and DirName give the location of the config file below the app root.
const (
	DirName  = "config"
	FileName = "app-config.cfg"
)

const (
	maxFileBytes   = 1 << 20
	staleTempAge   = time.Minute
	defaultFileMod = 0o600
)

// Logger receives the process/error messages the Electron implementation wrote
// through addLog. It is optional.
type Logger interface {
	AddLog(ctx context.Context, logType, message string) error
}

// ResolveBase returns the folder that holds the app's own data (config/,
// data/, internal_data/). A packaged build keeps it in the user's home
// (`~/.axonops-workbench`, no leading dot on Windows); a development build
// uses the source tree.
func ResolveBase(goos string, packaged bool, homeDir, appRoot string) string {
	if !packaged {
		return appRoot
	}
	dir := ".axonops-workbench"
	if goos == "windows" {
		dir = "axonops-workbench"
	}
	return filepath.Join(homeDir, dir)
}

// ResolvePath returns where app-config.cfg lives, below ResolveBase.
func ResolvePath(goos string, packaged bool, homeDir, appRoot string) string {
	return filepath.Join(ResolveBase(goos, packaged, homeDir, appRoot), DirName, FileName)
}

// Store gives Go code access to one config file. The mutex serialises
// read-modify-write cycles within the process only. Store must not be
// registered as a webview service.
type Store struct {
	path string
	log  Logger
	mu   sync.Mutex
}

// NewStore returns a Store for the file at path. log may be nil.
func NewStore(path string, log Logger) *Store {
	return &Store{path: path, log: log}
}

// Path returns the config file location.
func (s *Store) Path() string { return s.path }

func (s *Store) logf(ctx context.Context, typ, msg string) {
	if s.log != nil {
		_ = s.log.AddLog(ctx, typ, msg) // logging must never fail a config operation
	}
}

// bare drops the file path that *PathError and *LinkError carry, keeping the
// underlying errno so errors.Is(err, fs.ErrNotExist) and friends still work.
func bare(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}

// ReadFile parses the file at path. It is a plain function so it can serve
// both the live file and the merge input.
func ReadFile(path string) (*File, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", bare(err))
	}
	defer fh.Close()
	data, err := io.ReadAll(io.LimitReader(fh, maxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read config: %w", bare(err))
	}
	if len(data) > maxFileBytes {
		return nil, fmt.Errorf("%w: file is too large", ErrParse)
	}
	return Parse(string(data))
}

// WriteFile replaces path with the rendered file. It writes to a temp file in
// the same folder, syncs it, renames it over the target and syncs the folder,
// so a crash cannot leave a half-written config. A symlinked config is
// written through, not replaced. The mode of an existing file is kept; a new
// file gets 0600. The directory must already exist.
func WriteFile(path string, f *File) error {
	return writeText(path, f.String(), 0)
}

// writeText is WriteFile for text already rendered. A fixed mode other than 0
// is given to the file even when one exists.
func writeText(path, text string, fixed os.FileMode) error {
	target, mode := path, os.FileMode(defaultFileMod)
	switch resolved, err := filepath.EvalSymlinks(path); {
	case err == nil:
		target = resolved
		if st, serr := os.Stat(resolved); serr == nil && fixed == 0 {
			mode = st.Mode().Perm()
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("write config: %w", bare(err))
	default:
		// A dangling symlink must not be replaced by a regular file.
		if st, lerr := os.Lstat(path); lerr == nil && st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("write config: dangling symlink: %w", fs.ErrNotExist)
		}
	}
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, filepath.Base(target)+".*.tmp")
	if err != nil {
		return fmt.Errorf("write config: %w", bare(err))
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return fmt.Errorf("write config: %w", bare(err))
	}
	if err := tmp.Chmod(mode); err != nil && !errors.Is(err, os.ErrPermission) {
		tmp.Close()
		return fmt.Errorf("write config: %w", bare(err))
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("write config: %w", bare(err))
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write config: %w", bare(err))
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return fmt.Errorf("write config: %w", bare(err))
	}
	syncDir(dir)
	return nil
}

// syncDir makes the rename durable. Windows cannot open a folder for sync, and
// a failure here does not undo the write, so it is best effort.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// SweepStaleTemp removes leftover app-config.cfg.*.tmp regular files that a
// crash between create and rename can leave behind. Files younger than a
// minute are kept in case another instance is mid-write. It returns how many
// were removed.
func (s *Store) SweepStaleTemp() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	target := s.path
	if r, err := filepath.EvalSymlinks(s.path); err == nil {
		target = r
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(target), filepath.Base(target)+".*.tmp"))
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, m := range matches {
		st, err := os.Lstat(m)
		if err != nil || !st.Mode().IsRegular() || time.Since(st.ModTime()) < staleTempAge {
			continue
		}
		if err := os.Remove(m); err == nil {
			removed++
		}
	}
	return removed, nil
}

// Load reads the config file. A missing or malformed file is an error
// (getConfig handed its callback null in that case).
func (s *Store) Load(ctx context.Context) (*File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(ctx)
}

func (s *Store) load(ctx context.Context) (*File, error) {
	s.logf(ctx, "process", "Retrieve the app's configuration from 'app-config.cfg' file")
	f, err := ReadFile(s.path)
	if err != nil {
		s.logf(ctx, "error", "Error in process configuration. Details: "+err.Error())
		return nil, err
	}
	return f, nil
}

// Save writes f to the config file.
func (s *Store) Save(ctx context.Context, f *File) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f == nil {
		return fmt.Errorf("%w: nil file", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(ctx, f)
}

func (s *Store) save(ctx context.Context, f *File) error {
	s.logf(ctx, "process", "Write/update the app's configuration to file 'app-config.cfg'")
	if err := WriteFile(s.path, f); err != nil {
		s.logf(ctx, "error", "Error in process configuration. Details: "+err.Error())
		return err
	}
	return nil
}

// Get returns one interpolated value. found is false when the section or key
// does not exist.
func (s *Store) Get(ctx context.Context, section, key string) (value string, found bool, err error) {
	f, err := s.Load(ctx)
	if err != nil {
		return "", false, err
	}
	value, found, err = f.Get(section, key)
	if err != nil {
		s.logf(ctx, "error", "Error in process configuration. Details: "+err.Error())
	}
	return value, found, err
}

// GetAll returns every section's raw key/value pairs.
func (s *Store) GetAll(ctx context.Context) (map[string]map[string]string, error) {
	f, err := s.Load(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]map[string]string, len(f.sections))
	for _, sec := range f.sections {
		m := make(map[string]string, len(sec.items))
		for k, v := range sec.items {
			m[k] = v
		}
		out[sec.name] = m
	}
	return out, nil
}

// Set updates one key of an existing section and writes the file back. It
// only checks that the result can be read back; policy about which keys may
// change lives in Service. Comments in the file are lost, as with configparser.
func (s *Store) Set(ctx context.Context, section, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load(ctx)
	if err != nil {
		return err
	}
	if err := f.Set(section, key, value); err != nil {
		return err
	}
	return s.save(ctx, f)
}

// Setting is one (section, key, value) change for SetMany.
type Setting struct {
	Section string `json:"section"`
	Key     string `json:"key"`
	Value   string `json:"value"`
}

// SetMany applies all changes in order, so a later duplicate wins, with one
// load and one save. If any change cannot be applied the file is not written.
// Like Set it only checks that the result can be read back.
func (s *Store) SetMany(ctx context.Context, changes []Setting) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load(ctx)
	if err != nil {
		return err
	}
	for _, c := range changes {
		if err := f.Set(c.Section, c.Key, c.Value); err != nil {
			return err
		}
	}
	return s.save(ctx, f)
}

// Merge carries the user's values from the store's own file into the layout of
// the file at defaultsPath (the defaults shipped with a new release) and writes
// the result to the store's file. Keys that exist only in the old file are
// dropped; keys that exist only in defaultsPath keep their default. Old values
// are placeholder-expanded, as before. defaultsPath must come from Go code,
// never from the webview.
func (s *Store) Merge(ctx context.Context, defaultsPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.merge(defaultsPath)
	if err != nil {
		s.logf(ctx, "error", "Error in process configuration. Details: "+err.Error())
	}
	return err
}

func (s *Store) merge(defaultsPath string) error {
	oldCfg, err := ReadFile(s.path)
	if err != nil {
		return err
	}
	newCfg, err := ReadFile(defaultsPath)
	if err != nil {
		return err
	}
	for _, sec := range newCfg.sections {
		for _, key := range sec.keys {
			v, found, err := oldCfg.Get(sec.name, key)
			if err != nil {
				return err
			}
			if found {
				sec.set(key, v)
			}
		}
	}
	return WriteFile(s.path, newCfg)
}
