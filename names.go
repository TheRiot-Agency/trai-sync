package main

// File names and paths on this computer, and the files that are not sent.

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

// winName makes a name that Windows accepts: no <>:"/\|?* and no control character, no space
// or dot at the end, and not a device name such as CON or LPT1.
func winName(n string) string {
	var b strings.Builder
	for _, r := range n {
		if r < 32 || r == 127 || strings.ContainsRune(`<>:"/\|?*`, r) {
			b.WriteRune('_')
		} else {
			b.WriteRune(r)
		}
	}
	out := strings.TrimRight(b.String(), " .")
	if out == "" {
		out = "_"
	}
	base := strings.ToUpper(out)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimRight(base, " ")
	switch base {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		out = "_" + out
	}
	return out
}

func localName(n string) string {
	if runtime.GOOS == "windows" {
		return winName(n)
	}
	return n
}

var errBadPath = errors.New("the path is not valid")

// localPath turns a path from the server (a list of names) into a path below a folder on this
// computer. A name that could leave the folder is refused, also when the server sends it.
func localPath(parts []string) (string, error) {
	if len(parts) == 0 {
		return "", errBadPath
	}
	out := make([]string, len(parts))
	for i, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "/\\\x00") || !utf8.ValidString(p) {
			return "", errBadPath
		}
		n := localName(p)
		if n == "." || n == ".." || filepath.VolumeName(n) != "" {
			return "", errBadPath
		}
		out[i] = n
	}
	return filepath.Join(out...), nil
}

// The folders that are not sent: caches and previews that the editing programs make again, and
// system folders. Compared without case.
var skipDirs = map[string]bool{
	// Premiere Pro and Media Encoder
	"media cache files":                  true,
	"media cache":                        true,
	"peak files":                         true,
	"adobe premiere pro video previews":  true,
	"adobe premiere pro audio previews":  true,
	"adobe premiere pro preview files":   true,
	// After Effects
	"adobe after effects disk cache": true,
	"ae disk cache":                  true,
	// DaVinci Resolve
	"cacheclip":      true,
	"optimizedmedia": true,
	".gallery":       true,
	// Final Cut Pro (inside a library)
	"render files":     true,
	"analysis files":   true,
	"peaks data":       true,
	"transcoded media": true,
	"proxy media":      true,
	// System
	".spotlight-v100":           true,
	".trashes":                  true,
	".fseventsd":                true,
	".temporaryitems":           true,
	".documentrevisions-v100":   true,
	"$recycle.bin":              true,
	"system volume information": true,
	".git":                      true,
}

var skipFiles = map[string]bool{
	".ds_store":   true,
	"thumbs.db":   true,
	"desktop.ini": true,
	"icon\r":      true,
	".localized":  true,
}

var skipExts = map[string]bool{
	".cfa":        true, // Premiere conformed audio
	".pek":        true, // Premiere peak file
	".ims":        true, // Premiere media cache index
	".mcdb":       true,
	".prmdc":      true,
	".tmp":        true,
	".temp":       true,
	".partial":    true,
	".crdownload": true,
	".trai-part":  true,
}

func skipDir(name string) bool { return skipDirs[strings.ToLower(name)] }

func skipFile(name string) bool {
	low := strings.ToLower(name)
	if skipFiles[low] || strings.HasPrefix(name, "._") || strings.HasPrefix(name, "~$") || strings.HasPrefix(name, ".~lock.") {
		return true
	}
	return skipExts[strings.ToLower(filepath.Ext(name))]
}

// safeFolder makes a folder name from a sync title.
func safeFolder(title string) string {
	n := winName(strings.TrimSpace(title))
	if r := []rune(n); len(r) > 80 {
		n = strings.TrimRight(string(r[:80]), " .")
	}
	if n == "" || n == "_" {
		return "Editor sync"
	}
	return n
}

// inside is true when child is the folder parent or a folder below it.
func inside(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
