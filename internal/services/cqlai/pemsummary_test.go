package cqlai

import (
	"strings"
	"testing"
)

func TestPEMSummary_NamesBlockTypesOnly(t *testing.T) {
	cert := "-----BEGIN CERTIFICATE-----\nQUJD\n-----END CERTIFICATE-----\n"
	key := "-----BEGIN RSA PRIVATE KEY-----\nc2VjcmV0\n-----END RSA PRIVATE KEY-----\n"
	tests := map[string]string{
		"":                       "none",
		"not a pem file":         "not PEM",
		cert:                     "[CERTIFICATE]",
		cert + cert:              "[CERTIFICATE, CERTIFICATE]",
		key:                      "[RSA PRIVATE KEY]",
		strings.Repeat(cert, 10): "[CERTIFICATE, CERTIFICATE, CERTIFICATE, CERTIFICATE, CERTIFICATE, CERTIFICATE, CERTIFICATE, CERTIFICATE, ...]",
	}
	for in, want := range tests {
		got := pemSummary([]byte(in))
		if got != want {
			t.Errorf("pemSummary(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(got, "QUJD") || strings.Contains(got, "c2VjcmV0") {
			t.Errorf("pemSummary leaked content: %q", got)
		}
	}
}
