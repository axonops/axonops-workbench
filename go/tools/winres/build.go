package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Resource types.
const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtVersion   = 16
	rtManifest  = 24

	langEnUS = 0x0409
)

const (
	productName     = "AxonOps Workbench"
	companyName     = "AxonOps Limited"
	fileDescription = "AxonOps Workbench"
	legalCopyright  = "©2025 AxonOps Limited"
	internalName    = "workbench"
	originalName    = "workbench.exe"
	assemblyName    = "com.axonops.workbench.cassandra"
)

// Version is a release version split into the numbers Windows wants and the
// text shown in Properties > Details.
type Version struct {
	Parts   [4]uint16
	Product string // as given, without a leading v
}

var versionRe = regexp.MustCompile(`^v?([0-9]+(?:\.[0-9]+){0,3})(-[0-9A-Za-z.+-]+)?$`)

// ParseVersion accepts 1, 1.2, 1.2.3 or 1.2.3.4 with an optional leading v
// and an optional -suffix (1.2.3-beta.1).
func ParseVersion(s string) (Version, error) {
	m := versionRe.FindStringSubmatch(s)
	if m == nil {
		return Version{}, fmt.Errorf("version %q is not x.y.z[-suffix]", s)
	}
	v := Version{Product: strings.TrimPrefix(s, "v")}
	for i, p := range strings.Split(m[1], ".") {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return Version{}, fmt.Errorf("version %q: %q is not in 0..65535", s, p)
		}
		v.Parts[i] = uint16(n)
	}
	return v, nil
}

// File is the four-part number as text.
func (v Version) File() string {
	return fmt.Sprintf("%d.%d.%d.%d", v.Parts[0], v.Parts[1], v.Parts[2], v.Parts[3])
}

type arch struct {
	machine uint16
	reloc   uint16 // IMAGE_REL_*_ADDR32NB
	name    string
}

var archs = map[string]arch{
	"amd64": {0x8664, 3, "amd64"},
	"arm64": {0xAA64, 2, "arm64"},
}

// ---- icons ----

type iconImage struct {
	width, height, colors byte
	planes16, bits16      uint16
	data                  []byte
}

var pngSig = []byte("\x89PNG\r\n\x1a\n")

// parseICO reads every image of one .ico file and rejects anything that is
// not a well-formed icon directory with PNG or DIB images inside bounds.
func parseICO(b []byte) ([]iconImage, error) {
	if len(b) < 6 {
		return nil, errors.New("ico: shorter than the 6-byte header")
	}
	if r, t := binary.LittleEndian.Uint16(b[0:]), binary.LittleEndian.Uint16(b[2:]); r != 0 || t != 1 {
		return nil, fmt.Errorf("ico: bad header (reserved %d, type %d; want 0, 1)", r, t)
	}
	n := int(binary.LittleEndian.Uint16(b[4:]))
	if n == 0 {
		return nil, errors.New("ico: no images")
	}
	if len(b) < 6+16*n {
		return nil, errors.New("ico: directory runs past the end of the file")
	}
	out := make([]iconImage, 0, n)
	for i := 0; i < n; i++ {
		e := b[6+16*i:]
		size := int(binary.LittleEndian.Uint32(e[8:]))
		off := int(binary.LittleEndian.Uint32(e[12:]))
		if size <= 0 || off < 6+16*n || off > len(b) || size > len(b)-off {
			return nil, fmt.Errorf("ico: image %d lies outside the file (offset %d, size %d, file %d)", i, off, size, len(b))
		}
		img := b[off : off+size]
		switch {
		case bytes.HasPrefix(img, pngSig):
		case size >= 40 && binary.LittleEndian.Uint32(img) == 40:
		default:
			return nil, fmt.Errorf("ico: image %d is neither PNG nor a BITMAPINFOHEADER DIB", i)
		}
		out = append(out, iconImage{
			width: e[0], height: e[1], colors: e[2],
			planes16: binary.LittleEndian.Uint16(e[4:]), bits16: binary.LittleEndian.Uint16(e[6:]),
			data: img,
		})
	}
	return out, nil
}

// ---- resource tree ----

type resource struct {
	typ, id uint16
	data    []byte
}

func le16(b *bytes.Buffer, v uint16) { _ = binary.Write(b, binary.LittleEndian, v) }
func le32(b *bytes.Buffer, v uint32) { _ = binary.Write(b, binary.LittleEndian, v) }

// resourceSection lays the three-level directory (type, id, language) out as
// the .rsrc section and returns it with the offsets of the data-entry RVA
// fields, each of which needs an ADDR32NB relocation.
func resourceSection(res []resource) ([]byte, []uint32) {
	sort.Slice(res, func(i, j int) bool {
		if res[i].typ != res[j].typ {
			return res[i].typ < res[j].typ
		}
		return res[i].id < res[j].id
	})
	var types []uint16
	byType := map[uint16][]int{}
	for i, r := range res {
		if len(byType[r.typ]) == 0 {
			types = append(types, r.typ)
		}
		byType[r.typ] = append(byType[r.typ], i)
	}
	const dirHdr, entry, dataEnt = 16, 8, 16
	rootSize := dirHdr + entry*len(types)
	off := rootSize
	typeDirOff := map[uint16]int{}
	for _, t := range types {
		typeDirOff[t] = off
		off += dirHdr + entry*len(byType[t])
	}
	langDirOff := make([]int, len(res))
	for i := range res {
		langDirOff[i] = off
		off += dirHdr + entry
	}
	dataEntOff := make([]int, len(res))
	for i := range res {
		dataEntOff[i] = off
		off += dataEnt
	}
	dataOff := make([]int, len(res))
	for i, r := range res {
		dataOff[i] = off
		off += (len(r.data) + 3) &^ 3
	}

	var b bytes.Buffer
	dir := func(n int) {
		le32(&b, 0)
		le32(&b, 0)
		le16(&b, 0)
		le16(&b, 0)
		le16(&b, 0) // named entries
		le16(&b, uint16(n))
	}
	dir(len(types))
	for _, t := range types {
		le32(&b, uint32(t))
		le32(&b, 0x80000000|uint32(typeDirOff[t]))
	}
	for _, t := range types {
		dir(len(byType[t]))
		for _, i := range byType[t] {
			le32(&b, uint32(res[i].id))
			le32(&b, 0x80000000|uint32(langDirOff[i]))
		}
	}
	for i := range res {
		dir(1)
		le32(&b, langEnUS)
		le32(&b, uint32(dataEntOff[i]))
	}
	var relocs []uint32
	for i, r := range res {
		relocs = append(relocs, uint32(b.Len()))
		le32(&b, uint32(dataOff[i]))
		le32(&b, uint32(len(r.data)))
		le32(&b, 0) // code page
		le32(&b, 0)
	}
	for _, r := range res {
		b.Write(r.data)
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	return b.Bytes(), relocs
}

// ---- RT_GROUP_ICON ----

func groupIcon(imgs []iconImage, firstID uint16) []byte {
	var b bytes.Buffer
	le16(&b, 0)
	le16(&b, 1)
	le16(&b, uint16(len(imgs)))
	for i, im := range imgs {
		b.Write([]byte{im.width, im.height, im.colors, 0})
		le16(&b, im.planes16)
		le16(&b, im.bits16)
		le32(&b, uint32(len(im.data)))
		le16(&b, firstID+uint16(i))
	}
	return b.Bytes()
}

// ---- RT_VERSION ----

func utf16z(s string) []byte {
	var b bytes.Buffer
	for _, u := range utf16.Encode([]rune(s)) {
		le16(&b, u)
	}
	le16(&b, 0)
	return b.Bytes()
}

func align4(b *bytes.Buffer) {
	for b.Len()%4 != 0 {
		b.WriteByte(0)
	}
}

// verNode is one VS_VERSIONINFO-style record: length, value length, type,
// key, padding, value, padding, children. valueLen is in the unit the record
// type uses (bytes for binary, characters for text).
func verNode(key string, text bool, value []byte, valueLen int, children ...[]byte) []byte {
	var b bytes.Buffer
	le16(&b, 0) // length, patched below
	le16(&b, uint16(valueLen))
	if text {
		le16(&b, 1)
	} else {
		le16(&b, 0)
	}
	b.Write(utf16z(key))
	align4(&b)
	b.Write(value)
	for _, c := range children {
		align4(&b)
		b.Write(c)
	}
	out := b.Bytes()
	binary.LittleEndian.PutUint16(out, uint16(len(out)))
	return out
}

func versionInfo(v Version) []byte {
	var fixed bytes.Buffer
	ms := uint32(v.Parts[0])<<16 | uint32(v.Parts[1])
	ls := uint32(v.Parts[2])<<16 | uint32(v.Parts[3])
	for _, x := range []uint32{0xFEEF04BD, 0x00010000, ms, ls, ms, ls, 0x3f, 0, 0x00040004, 1, 0, 0, 0} {
		le32(&fixed, x)
	}
	strs := [][2]string{
		{"CompanyName", companyName},
		{"FileDescription", fileDescription},
		{"FileVersion", v.File()},
		{"InternalName", internalName},
		{"LegalCopyright", legalCopyright},
		{"OriginalFilename", originalName},
		{"ProductName", productName},
		{"ProductVersion", v.Product},
	}
	var kids [][]byte
	for _, kv := range strs {
		val := utf16z(kv[1])
		kids = append(kids, verNode(kv[0], true, val, len(val)/2))
	}
	table := verNode("040904B0", true, nil, 0, kids...)
	sfi := verNode("StringFileInfo", true, nil, 0, table)
	var tr bytes.Buffer
	le16(&tr, langEnUS)
	le16(&tr, 1200)
	vfi := verNode("VarFileInfo", true, nil, 0, verNode("Translation", false, tr.Bytes(), 4))
	return verNode("VS_VERSION_INFO", false, fixed.Bytes(), fixed.Len(), sfi, vfi)
}

// ---- RT_MANIFEST ----

func manifest(v Version, a arch) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="` + assemblyName + `" version="` + v.File() + `" processorArchitecture="` + a.name + `"/>
  <description>` + productName + `</description>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
      </requestedPrivileges>
    </security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2,PerMonitor</dpiAwareness>
      <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
    </windowsSettings>
  </application>
</assembly>
`)
}

// ---- COFF ----

// Build returns a COFF object with one .rsrc section holding the icons, the
// version resource and the manifest, for the Go linker to pick up as a .syso.
func Build(archName string, icos [][]byte, v Version) ([]byte, error) {
	a, ok := archs[archName]
	if !ok {
		return nil, fmt.Errorf("unsupported arch %q (want amd64 or arm64)", archName)
	}
	if len(icos) == 0 {
		return nil, errors.New("no icon given")
	}
	var imgs []iconImage
	for i, raw := range icos {
		is, err := parseICO(raw)
		if err != nil {
			return nil, fmt.Errorf("icon %d: %w", i+1, err)
		}
		imgs = append(imgs, is...)
	}
	if len(imgs) > 0xFFFE {
		return nil, errors.New("too many icon images")
	}
	var res []resource
	for i, im := range imgs {
		res = append(res, resource{rtIcon, uint16(i + 1), im.data})
	}
	res = append(res,
		resource{rtGroupIcon, 1, groupIcon(imgs, 1)},
		resource{rtVersion, 1, versionInfo(v)},
		resource{rtManifest, 1, manifest(v, a)},
	)
	sec, relocs := resourceSection(res)

	const hdr, shdr = 20, 40
	rawOff := hdr + shdr
	relOff := rawOff + len(sec)
	symOff := relOff + 10*len(relocs)
	var b bytes.Buffer
	le16(&b, a.machine)
	le16(&b, 1)
	le32(&b, 0)
	le32(&b, uint32(symOff))
	le32(&b, 1)
	le16(&b, 0)
	le16(&b, 0)
	b.WriteString(".rsrc\x00\x00\x00")
	le32(&b, 0)
	le32(&b, 0)
	le32(&b, uint32(len(sec)))
	le32(&b, uint32(rawOff))
	le32(&b, uint32(relOff))
	le32(&b, 0)
	if len(relocs) > 0xFFFF {
		return nil, errors.New("too many relocations")
	}
	le16(&b, uint16(len(relocs)))
	le16(&b, 0)
	le32(&b, 0x40000040) // initialised data, readable
	b.Write(sec)
	for _, r := range relocs {
		le32(&b, r)
		le32(&b, 0) // symbol 0: .rsrc
		le16(&b, a.reloc)
	}
	b.WriteString(".rsrc\x00\x00\x00")
	le32(&b, 0)
	le16(&b, 1)
	le16(&b, 0)
	b.WriteByte(3) // static
	b.WriteByte(0)
	le32(&b, 4) // empty string table
	return b.Bytes(), nil
}
