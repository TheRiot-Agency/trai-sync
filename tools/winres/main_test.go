package main

import (
	"bytes"
	"debug/pe"
	"os"
	"path/filepath"
	"testing"
)

func TestParseVersion(t *testing.T) {
	for in, want := range map[string][4]uint16{"v0.2.0": {0, 2, 0, 0}, "1.20.300": {1, 20, 300, 0}, "v1.2.3-rc1": {1, 2, 3, 0}} {
		got, err := parseVersion(in)
		if err != nil || got != want {
			t.Errorf("%s: got %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "dev", "v1.2", "v1.2.3.4", "v1.2.99999"} {
		if _, err := parseVersion(in); err == nil {
			t.Errorf("%q must be refused", in)
		}
	}
}

func TestIconResourcesRefusesBadFiles(t *testing.T) {
	for _, in := range [][]byte{nil, []byte("not an icon"), {0, 0, 1, 0, 0, 0}, {0, 0, 1, 0, 1, 0, 16, 16}} {
		if _, err := iconResources(in); err == nil {
			t.Errorf("%v must be refused", in)
		}
	}
}

// The files must be object files that the linker can read, with the TRA details in them.
func TestSysoFiles(t *testing.T) {
	dir := t.TempDir()
	if err := run("v1.2.3", filepath.Join("..", "..", "install", "windows", "trai-sync.ico"), dir); err != nil {
		t.Fatal(err)
	}
	for arch, machine := range map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64} {
		name := filepath.Join(dir, "rsrc_windows_"+arch+".syso")
		f, err := pe.Open(name)
		if err != nil {
			t.Fatal(arch, err)
		}
		s := f.Section(".rsrc")
		if f.Machine != machine || s == nil || len(s.Relocs) != 10 {
			t.Errorf("%s: the object file is not correct", arch)
		}
		f.Close()
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"TRAi Sync", "TheRiot Agency", "v1.2.3"} {
			if !bytes.Contains(b, wide(want)) {
				t.Errorf("%s: %q is missing", arch, want)
			}
		}
	}
}
