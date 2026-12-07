//go:build cqlai_public

package aisettings

import (
	"testing"

	"github.com/axonops/cqlai/pkg/ai"
)

// The table here is cqlai's, copied so that the settings do not pull in
// cqlai's dependencies; this keeps the two in step.
func TestProviders_MatchCQLAI(t *testing.T) {
	theirs := ai.Providers()
	if len(theirs) != len(providers) {
		t.Fatalf("cqlai has %d providers, this table %d", len(theirs), len(providers))
	}
	for _, p := range theirs {
		mine, ok := lookup(p.Name)
		if !ok {
			t.Errorf("cqlai provider %q is missing", p.Name)
			continue
		}
		if mine.DefaultModel != p.DefaultModel || mine.DefaultURL != p.DefaultURL || mine.NeedsKey != p.NeedsKey || mine.NeedsURL != p.NeedsURL {
			t.Errorf("%s = %+v, cqlai has %+v", p.Name, mine, p)
		}
	}
}
