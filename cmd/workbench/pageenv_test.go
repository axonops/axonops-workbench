package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPageEnv_OnlyValidVaultAddressesReachThePage(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	decode := func(s string) map[string]string {
		t.Helper()
		var out map[string]string
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			t.Fatalf("not JSON: %q", s)
		}
		return out
	}
	got := decode(pageEnv(env(map[string]string{
		"BAO_ADDR": " https://bao.example.com:8200 ", "VAULT_ADDR": "http://127.0.0.1:8200",
		"VAULT_TOKEN": "s.secret", "HOME": "/home/x", "PATH": "/bin",
	})))
	if len(got) != 2 || got["BAO_ADDR"] != "https://bao.example.com:8200" || got["VAULT_ADDR"] != "http://127.0.0.1:8200" {
		t.Fatalf("got %v", got)
	}
	for _, bad := range []string{"http://vault.example.com", "https://u:p@vault.example.com", "javascript:alert(1)", "https://v.example.com/\"</script>", ""} {
		if out := pageEnv(env(map[string]string{"VAULT_ADDR": bad, "BAO_ADDR": bad})); out != "{}" {
			t.Errorf("%q reached the page: %s", bad, out)
		}
	}
	if out := pageEnv(env(map[string]string{"VAULT_ADDR": "https://v.example.com/a"})); strings.ContainsAny(out, "<>&") {
		t.Errorf("unescaped: %s", out)
	}
}

func TestServeShim_CarriesTheVaultAddressOnly(t *testing.T) {
	t.Setenv("VAULT_ADDR", "https://vault.example.com:8200")
	t.Setenv("VAULT_TOKEN", "s.never-in-the-page")
	rec := httptest.NewRecorder()
	serveShim(rec, httptest.NewRequest("GET", "/shim/ipc-shim.js", nil), shimFS, "shim/ipc-shim.js", "pkg.Service")
	body := rec.Body.String()
	if !strings.Contains(body, `"VAULT_ADDR":"https://vault.example.com:8200"`) || strings.Contains(body, "__PAGE_ENV__") || strings.Contains(body, "s.never-in-the-page") {
		t.Fatalf("shim: %s", body)
	}
}
