//go:build bdd

package bdd_test

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
)

func (w *world) theReturnedAppInfoDescribesThisBuild() error {
	if err := w.theCallSucceeds(); err != nil {
		return err
	}
	raw, _ := json.Marshal(w.ip.value)
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		return fmt.Errorf("returned %s: %w", raw, err)
	}
	if got["os"] != runtime.GOOS || got["arch"] != runtime.GOARCH || got["go"] != strings.TrimPrefix(runtime.Version(), "go") {
		return fmt.Errorf("returned %s", raw)
	}
	for _, k := range []string{"go", "wails", "os", "arch", "user"} {
		if _, ok := got[k]; !ok {
			return fmt.Errorf("no %q in %s", k, raw)
		}
	}
	return nil
}
