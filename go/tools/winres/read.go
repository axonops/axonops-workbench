package main

import (
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
)

// Resources maps type, then id, to the data of the first language.
type Resources map[uint16]map[uint16][]byte

// ReadResources parses the resource directory of the .rsrc section of a PE
// image or of a COFF object (where the data RVAs are section offsets).
func ReadResources(path string) (Resources, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	for _, s := range f.Sections {
		if s.Name == ".rsrc" {
			d, err := s.Data()
			if err != nil {
				return nil, err
			}
			return parseDir(d, s.VirtualAddress)
		}
	}
	return nil, errors.New("no .rsrc section")
}

func parseDir(d []byte, base uint32) (Resources, error) {
	entries := func(off uint32) ([][2]uint32, error) {
		if uint64(off)+16 > uint64(len(d)) {
			return nil, fmt.Errorf("directory at %#x outside the section", off)
		}
		n := int(binary.LittleEndian.Uint16(d[off+12:])) + int(binary.LittleEndian.Uint16(d[off+14:]))
		if uint64(off)+16+8*uint64(n) > uint64(len(d)) {
			return nil, fmt.Errorf("directory at %#x runs past the section", off)
		}
		out := make([][2]uint32, n)
		for i := range out {
			e := d[off+16+uint32(8*i):]
			out[i] = [2]uint32{binary.LittleEndian.Uint32(e), binary.LittleEndian.Uint32(e[4:])}
		}
		return out, nil
	}
	const sub = 0x80000000
	root, err := entries(0)
	if err != nil {
		return nil, err
	}
	out := Resources{}
	for _, t := range root {
		if t[1]&sub == 0 {
			return nil, errors.New("type entry is not a directory")
		}
		ids, err := entries(t[1] &^ sub)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if id[1]&sub == 0 {
				return nil, errors.New("id entry is not a directory")
			}
			langs, err := entries(id[1] &^ sub)
			if err != nil {
				return nil, err
			}
			if len(langs) == 0 || langs[0][1]&sub != 0 {
				return nil, errors.New("language entry is not a data entry")
			}
			de := langs[0][1]
			if uint64(de)+16 > uint64(len(d)) {
				return nil, errors.New("data entry outside the section")
			}
			rva := binary.LittleEndian.Uint32(d[de:])
			size := binary.LittleEndian.Uint32(d[de+4:])
			if rva < base || uint64(rva-base)+uint64(size) > uint64(len(d)) {
				return nil, fmt.Errorf("resource data %#x+%d outside the section", rva, size)
			}
			if out[uint16(t[0])] == nil {
				out[uint16(t[0])] = map[uint16][]byte{}
			}
			out[uint16(t[0])][uint16(id[0])] = d[rva-base : rva-base+size]
		}
	}
	return out, nil
}

// Check reports what an executable lacks of the identity this tool embeds.
func Check(path string) error {
	r, err := ReadResources(path)
	if err != nil {
		return err
	}
	if len(r[rtGroupIcon]) == 0 || len(r[rtIcon]) == 0 {
		return errors.New("no icon resources")
	}
	if len(r[rtVersion]) == 0 {
		return errors.New("no version resource")
	}
	if len(r[rtManifest]) == 0 {
		return errors.New("no manifest")
	}
	return nil
}
