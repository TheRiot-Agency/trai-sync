package main

import (
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The example "GET Object" of the AWS Signature Version 4 documents (header form).
func TestSignAWSExample(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	now, _ := time.Parse("20060102T150405Z", "20130524T000000Z")
	c := Creds{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
	signRequest(req, c, "us-east-1", now, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
	got := req.Header.Get("Authorization")
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got != want {
		t.Fatalf("Authorization\n got %s\nwant %s", got, want)
	}
}

func TestSignKeepsKeyOnWire(t *testing.T) {
	req, _ := http.NewRequest("PUT", "https://acct.r2.cloudflarestorage.com/", nil)
	req.URL.Path = "/bucket/work/editor/s/u/My clip (final)+1.mov"
	req.URL.RawQuery = "partNumber=2&uploadId=a%2Fb"
	signRequest(req, Creds{AccessKeyID: "k", Secret: "s", Session: "tok"}, "auto", time.Now(), unsignedPayload)
	if got := req.URL.EscapedPath(); got != "/bucket/work/editor/s/u/My%20clip%20%28final%29%2B1.mov" {
		t.Fatalf("path on the wire: %s", got)
	}
	if req.URL.RawQuery != "partNumber=2&uploadId=a%2Fb" {
		t.Fatalf("query: %s", req.URL.RawQuery)
	}
	if !strings.Contains(req.Header.Get("Authorization"), "x-amz-security-token") {
		t.Fatal("the session token is not signed")
	}
}

func TestWinName(t *testing.T) {
	cases := map[string]string{
		"clip.mov":       "clip.mov",
		`a:b*c?.mov`:     "a_b_c_.mov",
		"name. ":         "name",
		"CON":            "_CON",
		"con.txt":        "_con.txt",
		"LPT1":           "_LPT1",
		"CONSOLE.txt":    "CONSOLE.txt",
		"...":            "_",
		"tab\there":      "tab_here",
		"Ünïcödé 名前.mp4": "Ünïcödé 名前.mp4",
	}
	for in, want := range cases {
		if got := winName(in); got != want {
			t.Errorf("winName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLocalPathRefusesEscape(t *testing.T) {
	for _, bad := range [][]string{{}, {".."}, {"a", ".."}, {"a/b"}, {`a\b`}, {""}, {"."}} {
		if _, err := localPath(bad); err == nil {
			t.Errorf("localPath(%q) gave no error", bad)
		}
	}
	got, err := localPath([]string{"Shoot 1", "A001.mov"})
	if err != nil || got != filepath.Join("Shoot 1", "A001.mov") {
		t.Fatalf("got %q %v", got, err)
	}
	if runtime.GOOS == "windows" {
		// A drive name cannot be a part: ":" becomes "_".
		if got, err := localPath([]string{"C:", "x"}); err != nil || got != filepath.Join("C_", "x") {
			t.Errorf("a drive name: %q %v", got, err)
		}
	}
}

func TestSkips(t *testing.T) {
	for _, d := range []string{"Media Cache Files", "Peak Files", "CacheClip", "Render Files", "Adobe Premiere Pro Video Previews", ".Spotlight-V100", "$RECYCLE.BIN"} {
		if !skipDir(d) {
			t.Errorf("folder %q is sent", d)
		}
	}
	for _, d := range []string{"Exports", "Graphics", "Project", "Footage"} {
		if skipDir(d) {
			t.Errorf("folder %q is left out", d)
		}
	}
	for _, f := range []string{".DS_Store", "Thumbs.db", "._clip.mov", "~$notes.docx", "audio.cfa", "audio.PEK", "x.trai-part", "a.tmp"} {
		if !skipFile(f) {
			t.Errorf("file %q is sent", f)
		}
	}
	for _, f := range []string{"Edit v3.prproj", "Timeline.drp", "final.mp4", "logo.psd", "Project.aep"} {
		if skipFile(f) {
			t.Errorf("file %q is left out", f)
		}
	}
}

func TestInside(t *testing.T) {
	base := filepath.Join(t.TempDir(), "TRAi Sync")
	if !inside(filepath.Join(base, "x"), base) || !inside(base, base) {
		t.Fatal("inside is false for a child")
	}
	if inside(base+"2", base) || inside(filepath.Dir(base), base) {
		t.Fatal("inside is true for a folder that is not a child")
	}
	if checkFolders(filepath.Join(base, "F"), filepath.Join(base, "F", "P")) == nil {
		t.Fatal("a project folder inside the footage folder is accepted")
	}
}

func TestSafeFolder(t *testing.T) {
	if got := safeFolder("Spring promo: cut/2"); got != "Spring promo_ cut_2" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("é", 100)
	if got := []rune(safeFolder(long)); len(got) != 80 {
		t.Fatalf("length %d", len(got))
	}
}

func TestBesideName(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "clip.mov")
	if got := besideName(full, "2026-12-11"); got != filepath.Join(dir, "clip (TRA 2026-12-11).mov") {
		t.Fatalf("got %q", got)
	}
}

func TestBadName(t *testing.T) {
	for _, bad := range [][]string{{"a\\b.mov"}, {"x", "tab\there"}, {"   "}, {strings.Repeat("a", 256)}} {
		if badName(bad) == "" {
			t.Errorf("badName(%q) is empty", bad)
		}
	}
	if b := badName([]string{"Exports", "final (v2) é.mp4"}); b != "" {
		t.Errorf("a good name is refused: %q", b)
	}
}
