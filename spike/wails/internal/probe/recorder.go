// Package probe persists the results reported by the in-webview probe page.
package probe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// MaxReportBytes bounds what the page may hand to Go.
const MaxReportBytes = 1 << 20

// Sentinel errors returned by Recorder.Save.
var (
	ErrTooLarge  = errors.New("probe: report too large")
	ErrNoChecks  = errors.New("probe: report has no checks")
	ErrNoOutPath = errors.New("probe: no output path configured")
)

// Check is one observation made by the page. Status is "pass", "fail" or
// "skip"; skip means not exercised, never a pass.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Summary tallies a report.
type Summary struct {
	Pass, Fail, Skip int
}

// Recorder validates and stores page reports.
type Recorder struct {
	path string
}

// NewRecorder writes reports to path.
func NewRecorder(path string) *Recorder { return &Recorder{path: path} }

// Save validates raw (a JSON object with a "checks" array), writes it
// atomically and returns the tally.
func (r *Recorder) Save(raw string) (Summary, error) {
	var s Summary
	if r.path == "" {
		return s, ErrNoOutPath
	}
	if len(raw) > MaxReportBytes {
		return s, ErrTooLarge
	}
	var doc struct {
		Checks []Check `json:"checks"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return s, fmt.Errorf("probe: decode report: %w", err)
	}
	if len(doc.Checks) == 0 {
		return s, ErrNoChecks
	}
	for _, c := range doc.Checks {
		switch c.Status {
		case "pass":
			s.Pass++
		case "skip":
			s.Skip++
		default:
			s.Fail++
		}
	}
	if err := writeAtomic(r.path, []byte(raw)); err != nil {
		return s, err
	}
	return s, nil
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".probe-*")
	if err != nil {
		return fmt.Errorf("probe: temp file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("probe: write: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("probe: close: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("probe: rename: %w", err)
	}
	return nil
}
