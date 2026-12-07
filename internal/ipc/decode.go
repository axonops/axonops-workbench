package ipc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

func isNull(b []byte) bool {
	t := bytes.TrimSpace(b)
	return len(t) == 0 || bytes.Equal(t, []byte("null"))
}

// decodeStrict decodes raw into v, refusing unknown fields and anything after
// the first value. An absent payload (undefined or null) leaves v as it is.
// The error never includes the payload.
func decodeStrict(raw json.RawMessage, v any) error {
	if _, none := v.(*None); none {
		if !isNull(raw) {
			return fmt.Errorf("%w: no payload expected", ErrBadPayload)
		}
		return nil
	}
	if isNull(raw) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %s", ErrBadPayload, shapeError(err))
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%w: trailing data", ErrBadPayload)
	}
	return nil
}

// shapeError describes a decode failure without echoing input: the standard
// messages for unknown fields and type mismatches name fields and Go types
// only, but a syntax error is reduced to a fixed text.
func shapeError(err error) string {
	switch e := err.(type) {
	case *json.SyntaxError:
		return "malformed JSON"
	case *json.UnmarshalTypeError:
		if e.Field != "" {
			return "wrong type for " + e.Field
		}
		return "wrong type"
	}
	return err.Error()
}
