package main

import "testing"

func TestWebviewTitle_MarksPlainHTTPOffThisMachine(t *testing.T) {
	const base = "AxonOps Workbench"
	for in, want := range map[string]string{
		"https://dash.axonops.cloud/x":  base,
		"https://lab.example.org:9000/": base,
		"http://lab.example.org:9000/x": base + " (not secure)",
		"http://10.0.0.5:9000/":         base + " (not secure)",
		"http://LAB.example.org/":       base + " (not secure)",
		"http://localhost:3000/":        base,
		"http://127.0.0.1:3000/":        base,
		"not a url \x7f":                base,
	} {
		if got := webviewTitle(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
