package chanscan

import (
	"reflect"
	"testing"
)

func sitesOf(t *testing.T, rel, src string) []Site {
	t.Helper()
	return scanFile(rel, src)
}

func TestScanFile_Forms(t *testing.T) {
	src := "IPCRenderer.send('a:b', { x: 1 })\n" + // literal
		"IPCRenderer.send(`c:${id}:d`, 1)\n" + // template
		"IPCRenderer.on(\n  'multi:line',\n  () => {})\n" + // channel on the next line
		"IPCRenderer.invoke(\"dq\")\n" +
		"global.IPCMain.on('main:on', () => {})\n" +
		"IPCMain.handle(`main:handle`, async () => {})\n" +
		"IPCRenderer.send('pre:' + id, 1)\n" + // concatenation
		"IPCRenderer.send(someVar, 1)\n" + // dynamic
		"views.main.webContents.send('push:x', data)\n" +
		"IPCRenderer.removeAllListeners('gone')\n"
	got := sitesOf(t, "renderer/js/x.js", src)
	type row struct {
		verb, channel string
		args          int
	}
	var rows []row
	for _, s := range got {
		rows = append(rows, row{s.Verb, s.Channel, s.Args})
	}
	want := []row{
		{"send", "a:b", 1},
		{"send", "c:*:d", 1},
		{"on", "multi:line", 1},
		{"invoke", "dq", 0},
		{"on", "main:on", 1},
		{"handle", "main:handle", 1},
		{"send", "pre:*", 1},
		{"send", Dynamic, 1},
		{"removeAllListeners", "gone", 0},
		{"push", "push:x", 1},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %v\nwant   %v", rows, want)
	}
	if got[7].Expr != "someVar" {
		t.Errorf("dynamic expr = %q", got[7].Expr)
	}
}

func TestScanFile_CommentedCodeIsMarked(t *testing.T) {
	src := "// IPCRenderer.send('line:comment')\n" +
		"/*\n IPCRenderer.send('block:comment')\n*/\n" +
		"IPCRenderer.send('live') // trailing\n" +
		"const s = '// IPCRenderer.send(\"in:string\")'\n"
	got := sitesOf(t, "renderer/js/x.js", src)
	live := map[string]bool{}
	for _, s := range got {
		live[s.Channel] = !s.Commented
	}
	if live["line:comment"] || live["block:comment"] || !live["live"] {
		t.Fatalf("live = %v", live)
	}
}

func TestScanFile_RegexAndStringsDoNotHideCalls(t *testing.T) {
	src := "let re = /['\"`]\\//g\n" + // a regex holding quotes and an escaped slash
		"let t = `a ${ x ? 'b' : `c` } d`\n" +
		"IPCRenderer.send('after', 1)\n"
	got := sitesOf(t, "renderer/js/x.js", src)
	if len(got) != 1 || got[0].Channel != "after" || got[0].Commented || got[0].Line != 3 {
		t.Fatalf("got %+v", got)
	}
}

func TestScanFile_SidesAndWindows(t *testing.T) {
	tests := []struct {
		file, window, side string
	}{
		{"renderer/js/init.js", "main", "renderer"},
		{"renderer/js/intro.js", "intro", "renderer"},
		{"renderer/js/background_processes.js", "background", "renderer"},
		{"renderer/js/axonops/agent-webview.js", "webview", "renderer"},
	}
	for _, tt := range tests {
		got := sitesOf(t, tt.file, "IPCRenderer.send('c')")
		if len(got) != 1 || got[0].Window != tt.window || got[0].Side != tt.side {
			t.Errorf("%s: %+v", tt.file, got)
		}
	}
	got := sitesOf(t, "main/ipc.js", "IPCMain.on('c', () => {})\nviews.intro.webContents.send('p', 1)")
	if got[0].Side != "main" || got[1].Window != "intro" {
		t.Errorf("main sites: %+v", got)
	}
}

func TestScanFile_LocalNamesAreNotElectron(t *testing.T) {
	got := sitesOf(t, "renderer/js/x.js", "IPCRenderer.helper('x')\nmyIPCRenderer.send('y')\n")
	if len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}
