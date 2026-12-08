package cqlai

import (
	"math"
	"strconv"
)

// maxSafeInt is the largest integer a JavaScript number holds exactly.
const maxSafeInt = 1<<53 - 1

// safeJSON makes a value from cqlai's JSON conversion fit what the webview
// can read back: json.Marshal cannot write NaN and infinities, and a
// JavaScript number loses integers beyond 2^53, so those become text. It
// walks the arrays and objects the conversion produces.
func safeJSON(v any) any {
	switch x := v.(type) {
	case float64:
		return safeFloat(x)
	case float32:
		if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
			return safeFloat(f)
		}
	case int64:
		if x > maxSafeInt || x < -maxSafeInt {
			return strconv.FormatInt(x, 10)
		}
	case int:
		if x > maxSafeInt || x < -maxSafeInt {
			return strconv.FormatInt(int64(x), 10)
		}
	case uint64:
		if x > maxSafeInt {
			return strconv.FormatUint(x, 10)
		}
	case uint:
		if uint64(x) > maxSafeInt {
			return strconv.FormatUint(uint64(x), 10)
		}
	case []any:
		for i := range x {
			x[i] = safeJSON(x[i])
		}
	case map[string]any:
		for k, e := range x {
			x[k] = safeJSON(e)
		}
	}
	return v
}

func safeFloat(f float64) any {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return f
}
