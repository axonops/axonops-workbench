package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

const imagesDir = "../../../renderer/assets/images/"

func realIcons(t *testing.T) [][]byte {
	t.Helper()
	var out [][]byte
	for _, n := range []string{"axonops-icon-128x128.ico", "axonops-icon-256x256.ico"} {
		b, err := os.ReadFile(imagesDir + n)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

func writeObj(t *testing.T, arch, version string) (string, [][]byte) {
	t.Helper()
	icos := realIcons(t)
	v, err := ParseVersion(version)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := Build(arch, icos, v)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "rsrc.syso")
	if err := os.WriteFile(p, obj, 0o644); err != nil {
		t.Fatal(err)
	}
	return p, icos
}

type vnode struct {
	key      string
	text     bool
	valueLen int
	value    []byte
	kids     []vnode
}

// walkVersion parses VS_VERSIONINFO records, checking every length.
func walkVersion(t *testing.T, b []byte) vnode {
	t.Helper()
	if len(b) < 6 {
		t.Fatal("version record too short")
	}
	length := int(binary.LittleEndian.Uint16(b))
	if length > len(b) || length < 6 {
		t.Fatalf("record length %d, available %d", length, len(b))
	}
	n := vnode{valueLen: int(binary.LittleEndian.Uint16(b[2:])), text: binary.LittleEndian.Uint16(b[4:]) == 1}
	var u []uint16
	pos := 6
	for ; pos+1 < length; pos += 2 {
		c := binary.LittleEndian.Uint16(b[pos:])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	n.key = string(utf16.Decode(u))
	pos = (pos + 2 + 3) &^ 3
	vbytes := n.valueLen
	if n.text {
		vbytes *= 2
	}
	if pos+vbytes > length {
		t.Fatalf("%s: value overruns the record", n.key)
	}
	n.value = b[pos : pos+vbytes]
	pos = (pos + vbytes + 3) &^ 3
	for pos < length {
		k := walkVersion(t, b[pos:length])
		kl := int(binary.LittleEndian.Uint16(b[pos:]))
		n.kids = append(n.kids, k)
		pos = (pos + kl + 3) &^ 3
	}
	return n
}

func collectStrings(n vnode, m map[string]string) {
	if n.text && n.valueLen > 0 {
		m[n.key] = string(utf16.Decode(u16(n.value[:len(n.value)-2])))
	}
	for _, k := range n.kids {
		collectStrings(k, m)
	}
}

func u16(b []byte) []uint16 {
	out := make([]uint16, len(b)/2)
	for i := range out {
		out[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return out
}

func checkResources(t *testing.T, r Resources, icos [][]byte, wantFile, wantProduct string) {
	t.Helper()
	var imgs []iconImage
	for _, raw := range icos {
		is, err := parseICO(raw)
		if err != nil {
			t.Fatal(err)
		}
		imgs = append(imgs, is...)
	}
	// Group icon: header plus one 14-byte entry per image, each naming an RT_ICON.
	g := r[rtGroupIcon][1]
	if len(g) != 6+14*len(imgs) || binary.LittleEndian.Uint16(g[2:]) != 1 || int(binary.LittleEndian.Uint16(g[4:])) != len(imgs) {
		t.Fatalf("group icon malformed: %d bytes for %d images", len(g), len(imgs))
	}
	for i, im := range imgs {
		e := g[6+14*i:]
		id := binary.LittleEndian.Uint16(e[12:])
		if e[0] != im.width || e[1] != im.height {
			t.Errorf("entry %d size %dx%d, want %dx%d", i, e[0], e[1], im.width, im.height)
		}
		if int(binary.LittleEndian.Uint32(e[8:])) != len(im.data) {
			t.Errorf("entry %d byte count differs from the image", i)
		}
		if !bytes.Equal(r[rtIcon][id], im.data) {
			t.Errorf("RT_ICON %d is not the image of entry %d", id, i)
		}
	}
	if len(r[rtIcon]) != len(imgs) {
		t.Errorf("%d RT_ICON resources, want %d", len(r[rtIcon]), len(imgs))
	}

	// Version.
	root := walkVersion(t, r[rtVersion][1])
	if root.key != "VS_VERSION_INFO" || len(root.value) != 52 || binary.LittleEndian.Uint32(root.value) != 0xFEEF04BD {
		t.Fatalf("bad fixed file info under %q", root.key)
	}
	if int(binary.LittleEndian.Uint16(r[rtVersion][1])) != len(r[rtVersion][1]) {
		t.Error("root length differs from the resource size")
	}
	strs := map[string]string{}
	collectStrings(root, strs)
	for k, want := range map[string]string{
		"ProductName": "AxonOps Workbench", "CompanyName": "AxonOps Limited", "FileDescription": "AxonOps Workbench",
		"LegalCopyright": "©2025 AxonOps Limited", "FileVersion": wantFile, "ProductVersion": wantProduct,
		"OriginalFilename": "workbench.exe",
	} {
		if strs[k] != want {
			t.Errorf("%s = %q, want %q", k, strs[k], want)
		}
	}
	var trans []byte
	var find func(vnode)
	find = func(n vnode) {
		if n.key == "Translation" {
			trans = n.value
		}
		for _, k := range n.kids {
			find(k)
		}
	}
	find(root)
	if !bytes.Equal(trans, []byte{0x09, 0x04, 0xB0, 0x04}) {
		t.Errorf("translation %x", trans)
	}

	// Manifest: well-formed XML with the settings that matter.
	m := r[rtManifest][1]
	if err := xml.Unmarshal(m, new(struct{})); err != nil && !strings.Contains(err.Error(), "expected element") {
		t.Errorf("manifest is not XML: %v", err)
	}
	dec := xml.NewDecoder(bytes.NewReader(m))
	for {
		if _, err := dec.Token(); err != nil {
			if err.Error() != "EOF" {
				t.Fatalf("manifest: %v", err)
			}
			break
		}
	}
	for _, want := range []string{
		`level="asInvoker"`, `{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}`, `PerMonitorV2`, `>true</longPathAware>`,
		`Microsoft.Windows.Common-Controls" version="6.0.0.0"`, `version="` + wantFile + `"`,
	} {
		if !strings.Contains(string(m), want) {
			t.Errorf("manifest lacks %s", want)
		}
	}
}

func TestSysoStructure(t *testing.T) {
	for arch, want := range map[string]struct {
		machine uint16
		reloc   uint16
	}{"amd64": {pe.IMAGE_FILE_MACHINE_AMD64, 3}, "arm64": {pe.IMAGE_FILE_MACHINE_ARM64, 2}} {
		t.Run(arch, func(t *testing.T) {
			p, icos := writeObj(t, arch, "v1.2.3-beta.1")
			f, err := pe.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if f.Machine != want.machine || len(f.Sections) != 1 || f.Sections[0].Name != ".rsrc" {
				t.Fatalf("machine %#x, %d sections", f.Machine, len(f.Sections))
			}
			if f.Sections[0].NumberOfRelocations != relocCount(t, icos) {
				t.Errorf("relocations %d", f.Sections[0].NumberOfRelocations)
			}
			if len(f.COFFSymbols) != 1 || f.COFFSymbols[0].StorageClass != 3 {
				t.Errorf("symbols %+v", f.COFFSymbols)
			}
			raw, _ := os.ReadFile(p)
			rel := raw[f.Sections[0].PointerToRelocations:]
			if binary.LittleEndian.Uint16(rel[8:]) != want.reloc {
				t.Errorf("relocation type %d, want %d", binary.LittleEndian.Uint16(rel[8:]), want.reloc)
			}
			r, err := ReadResources(p)
			if err != nil {
				t.Fatal(err)
			}
			checkResources(t, r, icos, "1.2.3.0", "1.2.3-beta.1")
		})
	}
}

// relocCount is one per resource: an RT_ICON per image, then group, version and manifest.
func relocCount(t *testing.T, icos [][]byte) uint16 {
	n := 0
	for _, raw := range icos {
		is, err := parseICO(raw)
		if err != nil {
			t.Fatal(err)
		}
		n += len(is)
	}
	return uint16(n + 3)
}

func TestDeterministic(t *testing.T) {
	a, _ := writeObj(t, "amd64", "1.0.0")
	b, _ := writeObj(t, "amd64", "1.0.0")
	x, _ := os.ReadFile(a)
	y, _ := os.ReadFile(b)
	if !bytes.Equal(x, y) {
		t.Error("two runs differ")
	}
}

func TestParseVersion(t *testing.T) {
	good := map[string][4]uint16{"1.2.3": {1, 2, 3, 0}, "v2.0.1-rc.1": {2, 0, 1, 0}, "0.0.0-dryrun.7": {0, 0, 0, 0}, "1.2.3.4": {1, 2, 3, 4}, "7": {7, 0, 0, 0}}
	for in, want := range good {
		v, err := ParseVersion(in)
		if err != nil || v.Parts != want {
			t.Errorf("%q: %v %v", in, v.Parts, err)
		}
	}
	for _, in := range []string{"", "x", "1.2.3.4.5", "1.2.", "70000.1.1", "1.2.3 beta", "-1"} {
		if _, err := ParseVersion(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	if v, _ := ParseVersion("v1.2.3-beta"); v.Product != "1.2.3-beta" {
		t.Errorf("product %q", v.Product)
	}
}

func TestBadIcoRejected(t *testing.T) {
	good := realIcons(t)[1]
	v, _ := ParseVersion("1.0.0")
	trunc := good[:len(good)/2]
	zero := make([]byte, 6)
	binary.LittleEndian.PutUint16(zero[2:], 1)
	cursor := append([]byte(nil), good...)
	binary.LittleEndian.PutUint16(cursor[2:], 2)
	junk := append([]byte(nil), good...)
	copy(junk[22:], "not an image")
	cases := map[string][]byte{
		"empty": nil, "short": {0, 0, 1}, "no images": zero, "truncated": trunc,
		"cursor type": cursor, "garbage image": junk, "text": []byte("this is not an icon at all, just text"),
		"zero byte file": {},
	}
	for name, b := range cases {
		if _, err := Build("amd64", [][]byte{b}, v); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Build("amd64", nil, v); err == nil {
		t.Error("no icons accepted")
	}
	if _, err := Build("386", [][]byte{good}, v); err == nil {
		t.Error("unsupported arch accepted")
	}
}

// The Go linker has to accept the object and carry the resources into the
// image; a tiny program stands in for the real one.
func TestLinkedExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("links an executable")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			syso, icos := writeObj(t, arch, "3.4.5")
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module tiny\n\ngo 1.21\n"), 0o644)
			os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)
			data, _ := os.ReadFile(syso)
			os.WriteFile(filepath.Join(dir, "rsrc_windows_"+arch+".syso"), data, 0o644)
			exe := filepath.Join(dir, "tiny.exe")
			cmd := exec.Command(goBin, "build", "-o", exe, ".")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH="+arch, "CGO_ENABLED=0", "GOFLAGS=", "GOPROXY=off")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go build: %v\n%s", err, out)
			}
			r, err := ReadResources(exe)
			if err != nil {
				t.Fatal(err)
			}
			checkResources(t, r, icos, "3.4.5.0", "3.4.5")
			if err := Check(exe); err != nil {
				t.Error(err)
			}
			// The image's data directory entry 2 points at the section.
			f, _ := pe.Open(exe)
			defer f.Close()
			var dd []pe.DataDirectory
			switch oh := f.OptionalHeader.(type) {
			case *pe.OptionalHeader64:
				dd = oh.DataDirectory[:]
			case *pe.OptionalHeader32:
				dd = oh.DataDirectory[:]
			}
			if len(dd) < 3 || dd[2].VirtualAddress == 0 || dd[2].Size == 0 {
				t.Errorf("resource data directory empty: %+v", dd)
			}
		})
	}
}

func TestCheckRejectsBareExecutable(t *testing.T) {
	if testing.Short() || runtime.GOOS == "plan9" {
		t.Skip()
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module tiny\n\ngo 1.21\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)
	cmd := exec.Command(goBin, "build", "-o", filepath.Join(dir, "bare.exe"), ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if err := Check(filepath.Join(dir, "bare.exe")); err == nil {
		t.Error("an exe without resources passed the check")
	}
}
