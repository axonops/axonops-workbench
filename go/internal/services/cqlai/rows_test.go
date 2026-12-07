package cqlai

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func TestSafeJSON(t *testing.T) {
	tests := map[string]struct{ in, want any }{
		"small int64":    {int64(42), int64(42)},
		"safe max":       {int64(1<<53 - 1), int64(1<<53 - 1)},
		"big int64":      {int64(1<<53 + 1), "9007199254740993"},
		"big negative":   {int64(-(1<<53 + 1)), "-9007199254740993"},
		"max int64":      {int64(math.MaxInt64), "9223372036854775807"},
		"big uint64":     {uint64(math.MaxUint64), "18446744073709551615"},
		"small uint64":   {uint64(7), uint64(7)},
		"int32":          {int32(5), int32(5)},
		"NaN":            {math.NaN(), "NaN"},
		"+Inf":           {math.Inf(1), "Infinity"},
		"-Inf":           {math.Inf(-1), "-Infinity"},
		"float":          {1.5, 1.5},
		"float32 NaN":    {float32(math.NaN()), "NaN"},
		"float32 plain":  {float32(0.1), float32(0.1)},
		"string":         {"x", "x"},
		"nil":            {nil, nil},
		"list":           {[]any{int64(1 << 60), 2.5, math.NaN()}, []any{"1152921504606846976", 2.5, "NaN"}},
		"map":            {map[string]any{"a": []any{int64(1 << 60)}}, map[string]any{"a": []any{"1152921504606846976"}}},
		"nested bigints": {map[string]any{"k": map[string]any{"v": uint64(1 << 63)}}, map[string]any{"k": map[string]any{"v": "9223372036854775808"}}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := safeJSON(tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
			if _, err := json.Marshal(got); err != nil {
				t.Fatalf("not encodable: %v", err)
			}
		})
	}
}
