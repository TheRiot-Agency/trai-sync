// winres writes the Windows resource files of TRAi Sync: the icon and the version details that
// Windows shows for trai-sync.exe (Properties > Details, Task Manager, the taskbar).
//
//	go run ./tools/winres -version v0.2.0
//
// It makes rsrc_windows_amd64.syso and rsrc_windows_arm64.syso in the current folder. "go build"
// links the file of its own system by itself. A build with no .syso file works too, with no icon.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"unicode/utf16"
)

const (
	typeIcon      = 3
	typeGroupIcon = 14
	typeVersion   = 16
	langEnglishUS = 0x0409
)

type resource struct {
	kind, id uint32
	data     []byte
}

func main() {
	version := flag.String("version", "v0.0.0", "the version tag, such as v0.2.0")
	icon := flag.String("icon", filepath.Join("install", "windows", "trai-sync.ico"), "the icon file")
	out := flag.String("out", ".", "the folder for the .syso files")
	flag.Parse()
	if err := run(*version, *icon, *out); err != nil {
		fmt.Fprintln(os.Stderr, "winres:", err)
		os.Exit(1)
	}
}

func run(version, icon, out string) error {
	nums, err := parseVersion(version)
	if err != nil {
		return err
	}
	ico, err := os.ReadFile(icon)
	if err != nil {
		return err
	}
	res, err := iconResources(ico)
	if err != nil {
		return err
	}
	res = append(res, resource{typeVersion, 1, versionInfo(version, nums)})
	// The machine type, and the type of a relocation to an address relative to the image base.
	for arch, m := range map[string][2]uint16{"amd64": {0x8664, 3}, "arm64": {0xAA64, 2}} {
		name := filepath.Join(out, "rsrc_windows_"+arch+".syso")
		if err := os.WriteFile(name, coff(m[0], m[1], res), 0o644); err != nil {
			return err
		}
	}
	return nil
}

var versionTag = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:[-+].*)?$`)

func parseVersion(s string) ([4]uint16, error) {
	var n [4]uint16
	m := versionTag.FindStringSubmatch(s)
	if m == nil {
		return n, fmt.Errorf("the version %q is not in the form v1.2.3", s)
	}
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseUint(m[i+1], 10, 16)
		if err != nil {
			return n, err
		}
		n[i] = uint16(v)
	}
	return n, nil
}

// iconResources splits an .ico file into one resource for each picture and one for the group.
func iconResources(ico []byte) ([]resource, error) {
	le := binary.LittleEndian
	if len(ico) < 6 || le.Uint16(ico[2:]) != 1 {
		return nil, errors.New("not an icon file")
	}
	count := int(le.Uint16(ico[4:]))
	if count == 0 || len(ico) < 6+16*count {
		return nil, errors.New("the icon file is not complete")
	}
	var res []resource
	group := append([]byte{}, ico[:6]...)
	for i := 0; i < count; i++ {
		e := ico[6+16*i : 6+16*(i+1)]
		size, at := uint64(le.Uint32(e[8:])), uint64(le.Uint32(e[12:]))
		if at+size > uint64(len(ico)) {
			return nil, errors.New("the icon file is not complete")
		}
		res = append(res, resource{typeIcon, uint32(i + 1), ico[at : at+size]})
		group = append(group, e[:12]...)
		group = le.AppendUint16(group, uint16(i+1))
	}
	return append(res, resource{typeGroupIcon, 1, group}), nil
}

func pad4(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func wide(s string) []byte {
	var b []byte
	for _, c := range append(utf16.Encode([]rune(s)), 0) {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return b
}

// block makes one block of a VERSIONINFO resource. valueLen counts words for text, bytes for data.
func block(key string, text bool, valueLen int, value []byte, children ...[]byte) []byte {
	le := binary.LittleEndian
	kind := uint16(0)
	if text {
		kind = 1
	}
	b := []byte{0, 0}
	b = le.AppendUint16(b, uint16(valueLen))
	b = le.AppendUint16(b, kind)
	b = pad4(append(b, wide(key)...))
	b = append(b, value...)
	for _, c := range children {
		b = append(pad4(b), c...)
	}
	le.PutUint16(b, uint16(len(b)))
	return b
}

func versionInfo(version string, n [4]uint16) []byte {
	le := binary.LittleEndian
	var fixed []byte
	hi, lo := uint32(n[0])<<16|uint32(n[1]), uint32(n[2])<<16|uint32(n[3])
	for _, v := range []uint32{0xFEEF04BD, 0x00010000, hi, lo, hi, lo, 0x3F, 0, 0x00040004, 1, 0, 0, 0} {
		fixed = le.AppendUint32(fixed, v)
	}
	var strs [][]byte
	for _, kv := range [][2]string{
		{"CompanyName", "TheRiot Agency"},
		{"FileDescription", "TRAi Sync"},
		{"FileVersion", version},
		{"InternalName", "trai-sync"},
		{"LegalCopyright", "© TheRiot Agency"},
		{"OriginalFilename", "trai-sync.exe"},
		{"ProductName", "TRAi Sync"},
		{"ProductVersion", version},
	} {
		v := wide(kv[1])
		strs = append(strs, block(kv[0], true, len(v)/2, v))
	}
	table := block("040904B0", true, 0, nil, strs...) // US English, Unicode
	translation := block("Translation", false, 4, []byte{0x09, 0x04, 0xB0, 0x04})
	return block("VS_VERSION_INFO", false, len(fixed), fixed,
		block("StringFileInfo", true, 0, nil, table),
		block("VarFileInfo", true, 0, nil, translation))
}

// coff writes an object file with one .rsrc section: the three levels of the resource tree (type,
// id, language), the data entries and the data. res must be in the order of type, then id.
func coff(machine, relType uint16, res []resource) []byte {
	le := binary.LittleEndian
	var kinds [][]resource
	for _, r := range res {
		if n := len(kinds); n > 0 && kinds[n-1][0].kind == r.kind {
			kinds[n-1] = append(kinds[n-1], r)
		} else {
			kinds = append(kinds, []resource{r})
		}
	}
	const dirSize, entrySize, dataEntrySize = 16, 8, 16
	idDirs := dirSize + entrySize*len(kinds)
	langDirs := idDirs
	for _, k := range kinds {
		langDirs += dirSize + entrySize*len(k)
	}
	dataEntries := langDirs + (dirSize+entrySize)*len(res)
	dataAt := dataEntries + dataEntrySize*len(res)

	var tree bytes.Buffer
	put := func(v uint32) { binary.Write(&tree, le, v) }
	dir := func(count int) { put(0); put(0); put(0); put(uint32(count) << 16) }
	const sub = 0x80000000

	dir(len(kinds))
	at := idDirs
	for _, k := range kinds {
		put(k[0].kind)
		put(sub | uint32(at))
		at += dirSize + entrySize*len(k)
	}
	i := 0
	for _, k := range kinds {
		dir(len(k))
		for _, r := range k {
			put(r.id)
			put(sub | uint32(langDirs+(dirSize+entrySize)*i))
			i++
		}
	}
	for i := range res {
		dir(1)
		put(langEnglishUS)
		put(uint32(dataEntries + dataEntrySize*i))
	}
	var data, relocs []byte
	for i, r := range res {
		relocs = le.AppendUint32(relocs, uint32(dataEntries+dataEntrySize*i))
		relocs = le.AppendUint32(relocs, 0) // symbol 0: the section
		relocs = le.AppendUint16(relocs, relType)
		put(uint32(dataAt + len(data)))
		put(uint32(len(r.data)))
		put(0)
		put(0)
		data = append(data, r.data...)
		for len(data)%8 != 0 {
			data = append(data, 0)
		}
	}
	section := append(tree.Bytes(), data...)

	const headers = 20 + 40
	b := le.AppendUint16(nil, machine)
	b = le.AppendUint16(b, 1) // sections
	b = le.AppendUint32(b, 0) // no date, so that the same input gives the same file
	b = le.AppendUint32(b, uint32(headers+len(section)+len(relocs)))
	b = le.AppendUint32(b, 1) // symbols
	b = le.AppendUint16(b, 0)
	b = le.AppendUint16(b, 0)

	b = append(b, ".rsrc\x00\x00\x00"...)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint32(b, uint32(len(section)))
	b = le.AppendUint32(b, headers)
	b = le.AppendUint32(b, uint32(headers+len(section)))
	b = le.AppendUint32(b, 0)
	b = le.AppendUint16(b, uint16(len(res)))
	b = le.AppendUint16(b, 0)
	b = le.AppendUint32(b, 0x40000040) // initialized data, readable

	b = append(b, section...)
	b = append(b, relocs...)

	b = append(b, ".rsrc\x00\x00\x00"...)
	b = le.AppendUint32(b, 0)
	b = le.AppendUint16(b, 1)    // section 1
	b = le.AppendUint16(b, 0)    // no type
	b = append(b, 3, 0)          // static, no auxiliary records
	return le.AppendUint32(b, 4) // an empty string table
}
