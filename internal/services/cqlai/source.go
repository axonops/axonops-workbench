package cqlai

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

// GrantRef reads the reference to a file the page names in a statement or in a
// file run, 'grant:<token>', and returns the token. The page has no other way
// to name a file.
func GrantRef(s string) (string, bool) {
	m := grantRef.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// ReadSource reads the CQL file a grant stands for and splits it into its
// statements, within the limits. The grant is used up whatever the outcome.
func (t *Transfer) ReadSource(ctx context.Context, token string) ([]Statement, error) {
	b, err := t.g.ReadGrantLimit(ctx, token, t.lim.MaxSourceBytes)
	if err != nil {
		return nil, grantError(err)
	}
	text := strings.TrimPrefix(string(b), "\ufeff")
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return nil, copyFail("the file is not UTF-8 text")
	}
	st, err := SplitStatements(text, t.lim.Split)
	switch {
	case errors.Is(err, ErrTooManyStatements):
		return nil, copyFail("the file holds more than %d statements", t.lim.Split.MaxStatements)
	case errors.Is(err, ErrStatementTooLong):
		return nil, copyFail("a statement in the file is longer than %d bytes", t.lim.Split.MaxStatementBytes)
	case err != nil:
		return nil, copyFail("the file could not be read")
	}
	return st, nil
}
