package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fake is the broker (/e/v1/*), the store (/bkt/<key>) and the download links (/dl/<id>), with
// the response shapes of files-broker (src/editor.js).
type fake struct {
	t   *testing.T
	srv *httptest.Server
	mu  sync.Mutex

	token   string
	files   map[string]*fakeFile // node id -> footage file
	folders map[string][]string

	linkN      int
	cutOnce    map[string]bool // id -> cut the next download in the middle
	refuseOnce map[string]bool // id -> refuse the first link

	uploads   map[string]*fakeUpload // upload id
	objects   map[string][]byte      // key -> bytes
	multis    map[string]map[int][]byte
	multiKey  map[string]string
	partPuts  map[string]int // "<key>#<n>" -> count
	failPart  int            // fail this part number with 500 while failLeft > 0
	failLeft  int
	arrived   []string // paths
	session   int
	partSize  int64
	nodeCount int
}

type fakeFile struct {
	path []string
	data []byte
	etag string
	md5  string
}

type fakeUpload struct {
	key  string
	path []string
	size int64
	done bool
}

func newFake(t *testing.T) *fake {
	f := &fake{t: t, token: "tse_" + strings.Repeat("a", 43), files: map[string]*fakeFile{}, folders: map[string][]string{},
		cutOnce: map[string]bool{}, refuseOnce: map[string]bool{}, uploads: map[string]*fakeUpload{}, objects: map[string][]byte{},
		multis: map[string]map[int][]byte{}, multiKey: map[string]string{}, partPuts: map[string]int{}, partSize: 1000}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func hexID(n int) string { return fmt.Sprintf("%032x", n) }

func (f *fake) putFile(id string, path []string, data []byte, withMD5 bool) {
	sum := md5.Sum(data)
	ff := &fakeFile{path: path, data: data, etag: hex.EncodeToString(sum[:])[:20] + "-" + strconv.Itoa(len(data))}
	if withMD5 {
		ff.md5 = hex.EncodeToString(sum[:])
	}
	f.files[id] = ff
}

func writeJSONResp(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.HasPrefix(r.URL.Path, "/e/v1/"):
		f.broker(w, r)
	case strings.HasPrefix(r.URL.Path, "/dl/"):
		f.download(w, r)
	case strings.HasPrefix(r.URL.Path, "/bkt/"):
		f.store(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fake) broker(w http.ResponseWriter, r *http.Request) {
	var b map[string]json.RawMessage
	if r.Method == "POST" {
		json.NewDecoder(r.Body).Decode(&b)
	}
	if r.URL.Path == "/e/v1/redeem" {
		var code string
		json.Unmarshal(b["code"], &code)
		if code != "ABCD-EFGH-JKMN" {
			writeJSONResp(w, 400, map[string]string{"error": "The setup code is not valid."})
			return
		}
		writeJSONResp(w, 200, map[string]any{"token": f.token, "device_id": hexID(900), "sync": map[string]string{
			"id": hexID(1), "title": "Spring promo", "ends_at": "2027-01-10T00:00:00.000Z", "editor": "Ed Itor", "send_folder": "Spring promo - from Ed Itor"}})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		writeJSONResp(w, 401, map[string]string{"error": "This computer is not set up for an editor sync."})
		return
	}
	switch r.URL.Path {
	case "/e/v1/status":
		writeJSONResp(w, 200, map[string]any{"id": hexID(1), "title": "Spring promo", "state": "open", "ends_at": "2027-01-10", "files_sent": len(f.arrived)})
	case "/e/v1/manifest":
		var items []map[string]any
		for name, p := range f.folders {
			items = append(items, map[string]any{"id": name, "kind": "folder", "path": p})
		}
		for id, ff := range f.files {
			items = append(items, map[string]any{"id": id, "kind": "file", "path": ff.path, "size": len(ff.data), "etag": ff.etag, "md5": nilIfEmpty(ff.md5), "modified": "2026-12-01T10:00:00.000Z"})
		}
		sort.Slice(items, func(i, j int) bool { return fmt.Sprint(items[i]["path"]) < fmt.Sprint(items[j]["path"]) })
		off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		// Pages of 2, to test the pages.
		end := off + 2
		if end > len(items) {
			end = len(items)
		}
		if off > len(items) {
			off = len(items)
		}
		writeJSONResp(w, 200, map[string]any{"items": items[off:end], "more": end < len(items), "next": end})
	case "/e/v1/links":
		var ids []string
		json.Unmarshal(b["ids"], &ids)
		links := []map[string]any{}
		missing := []string{}
		for _, id := range ids {
			ff := f.files[id]
			if ff == nil {
				missing = append(missing, id)
				continue
			}
			f.linkN++
			links = append(links, map[string]any{"id": id, "size": len(ff.data), "etag": ff.etag, "url": f.srv.URL + "/dl/" + id + "?v=" + strconv.Itoa(f.linkN)})
		}
		writeJSONResp(w, 200, map[string]any{"links": links, "missing": missing, "expires_at": "2026-12-11T18:00:00.000Z"})
	case "/e/v1/keys":
		var files []KeyFile
		var resume []string
		json.Unmarshal(b["files"], &files)
		json.Unmarshal(b["resume"], &resume)
		if len(files)+len(resume) == 0 || len(files)+len(resume) > 25 {
			writeJSONResp(w, 400, map[string]string{"error": "Ask for 1 to 25 files at a time."})
			return
		}
		var ups []map[string]any
		for _, k := range files {
			f.nodeCount++
			id := hexID(5000 + f.nodeCount)
			key := "work/editor/" + hexID(1) + "/" + id + "/" + k.Path[len(k.Path)-1]
			f.uploads[id] = &fakeUpload{key: key, path: k.Path, size: k.Size}
			ups = append(ups, map[string]any{"id": id, "key": key, "path": k.Path, "size": k.Size})
		}
		notOpen := []string{}
		for _, id := range resume {
			u := f.uploads[id]
			if u == nil || u.done {
				notOpen = append(notOpen, id)
				continue
			}
			ups = append(ups, map[string]any{"id": id, "key": u.key, "path": u.path, "size": u.size})
		}
		f.session++
		writeJSONResp(w, 200, map[string]any{"endpoint": f.srv.URL, "bucket": "bkt", "part_size": f.partSize,
			"credentials": map[string]string{"access_key_id": "AK", "secret_access_key": "SK", "session_token": "sess" + strconv.Itoa(f.session),
				"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)},
			"uploads": ups, "not_open": notOpen})
	case "/e/v1/arrived":
		var id string
		json.Unmarshal(b["upload_id"], &id)
		u := f.uploads[id]
		if u == nil {
			writeJSONResp(w, 404, map[string]string{"error": "The upload is not in this sync."})
			return
		}
		if u.done {
			writeJSONResp(w, 200, map[string]any{"node_id": id, "already": true})
			return
		}
		obj, ok := f.objects[u.key]
		if !ok {
			writeJSONResp(w, 409, map[string]string{"error": "The file is not in the store yet."})
			return
		}
		if int64(len(obj)) != u.size {
			writeJSONResp(w, 409, map[string]string{"error": "The stored file does not have the size of the upload."})
			return
		}
		u.done = true
		f.arrived = append(f.arrived, strings.Join(u.path, "/"))
		writeJSONResp(w, 200, map[string]any{"node_id": id, "name": u.path[len(u.path)-1]})
	default:
		writeJSONResp(w, 404, map[string]string{"error": "Not found"})
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (f *fake) download(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/dl/")
	ff := f.files[id]
	if ff == nil {
		w.WriteHeader(404)
		return
	}
	if f.refuseOnce[id] {
		f.refuseOnce[id] = false
		w.WriteHeader(403)
		return
	}
	start := int64(0)
	if rg := r.Header.Get("Range"); rg != "" {
		start, _ = strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"), 10, 64)
	}
	if start >= int64(len(ff.data)) {
		w.WriteHeader(416)
		return
	}
	rest := ff.data[start:]
	w.Header().Set("Content-Length", strconv.Itoa(len(rest)))
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(ff.data)-1, len(ff.data)))
	w.WriteHeader(206)
	if f.cutOnce[id] {
		f.cutOnce[id] = false
		w.Write(rest[:len(rest)/2])
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	w.Write(rest)
}

func (f *fake) store(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AK/") || !strings.HasPrefix(r.Header.Get("X-Amz-Security-Token"), "sess") {
		w.WriteHeader(403)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/bkt/")
	q := r.URL.Query()
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == "PUT" && q.Get("partNumber") != "":
		n, _ := strconv.Atoi(q.Get("partNumber"))
		if n == f.failPart && f.failLeft > 0 {
			f.failLeft--
			w.WriteHeader(500)
			return
		}
		m := f.multis[q.Get("uploadId")]
		if m == nil {
			w.WriteHeader(404)
			io.WriteString(w, "<Error><Code>NoSuchUpload</Code></Error>")
			return
		}
		m[n] = body
		f.partPuts[key+"#"+strconv.Itoa(n)]++
		sum := md5.Sum(body)
		w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
	case r.Method == "PUT":
		f.objects[key] = body
		w.Header().Set("ETag", `"x"`)
	case r.Method == "POST" && q.Has("uploads"):
		id := "mp" + strconv.Itoa(len(f.multis)+1)
		f.multis[id] = map[int][]byte{}
		f.multiKey[id] = key
		fmt.Fprintf(w, "<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>", id)
	case r.Method == "POST" && q.Get("uploadId") != "":
		m := f.multis[q.Get("uploadId")]
		if m == nil {
			w.WriteHeader(404)
			io.WriteString(w, "<Error><Code>NoSuchUpload</Code></Error>")
			return
		}
		var c struct {
			Parts []struct {
				N int `xml:"PartNumber"`
			} `xml:"Part"`
		}
		xml.Unmarshal(body, &c)
		var all []byte
		for i, p := range c.Parts {
			if p.N != i+1 {
				w.WriteHeader(400)
				return
			}
			all = append(all, m[p.N]...)
		}
		f.objects[key] = all
		delete(f.multis, q.Get("uploadId"))
		io.WriteString(w, "<CompleteMultipartUploadResult/>")
	case r.Method == "HEAD":
		obj, ok := f.objects[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(obj)))
	default:
		w.WriteHeader(405)
	}
}

func testApp(t *testing.T, home string) (*App, *bytes.Buffer) {
	var out bytes.Buffer
	return &App{Out: &out, Err: &out, Home: home, HTTP: &http.Client{}, Wait: func(int) time.Duration { return time.Millisecond }, workers: 1}, &out
}

func mustRun(t *testing.T, a *App, out *bytes.Buffer, args ...string) string {
	t.Helper()
	out.Reset()
	if code := a.run(context.Background(), args); code != 0 {
		t.Fatalf("trai-sync %v: exit %d\n%s", args, code, out.String())
	}
	return out.String()
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFlow(t *testing.T) {
	f := newFake(t)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	footage := filepath.Join(dir, "Footage")
	project := filepath.Join(dir, "Project")
	a, out := testApp(t, home)

	big := bytes.Repeat([]byte("0123456789abcdef"), 5000) // 80,000 bytes
	f.folders["f1"] = []string{"Shoot 1", "Empty"}
	f.putFile(hexID(11), []string{"Shoot 1", "A001.mov"}, big, false)
	f.putFile(hexID(12), []string{"Shoot 1", "A002.mov"}, []byte("second clip"), false)
	f.putFile(hexID(13), []string{"notes.txt"}, []byte("version one"), true)
	f.cutOnce[hexID(11)] = true
	f.refuseOnce[hexID(12)] = true

	// A wrong code.
	out.Reset()
	if code := a.run(context.Background(), []string{"setup", "WRONG-CODE-1234", "--server", f.srv.URL}); code != 1 || !strings.Contains(out.String(), "not valid") {
		t.Fatalf("a wrong code: exit %d\n%s", code, out.String())
	}

	s := mustRun(t, a, out, "setup", "--server", f.srv.URL, "ABCD-EFGH-JKMN", "--footage", footage, "--project", project)
	if !strings.Contains(s, "Spring promo") {
		t.Fatalf("setup output:\n%s", s)
	}
	if info, err := os.Stat(filepath.Join(home, "config.json")); err != nil || (os.PathSeparator == '/' && info.Mode().Perm() != 0o600) {
		t.Fatalf("config file: %v %v", info, err)
	}

	// Pull: a download cut in the middle continues; a refused link is asked for again.
	mustRun(t, a, out, "pull")
	if !bytes.Equal(readFile(t, filepath.Join(footage, "Shoot 1", "A001.mov")), big) {
		t.Fatal("A001 is not correct")
	}
	if string(readFile(t, filepath.Join(footage, "Shoot 1", "A002.mov"))) != "second clip" {
		t.Fatal("A002 is not correct")
	}
	if string(readFile(t, filepath.Join(footage, "notes.txt"))) != "version one" {
		t.Fatal("notes is not correct")
	}
	if st, err := os.Stat(filepath.Join(footage, "Shoot 1", "Empty")); err != nil || !st.IsDir() {
		t.Fatal("the empty folder is not made")
	}
	if parts, _ := filepath.Glob(filepath.Join(footage, "*", "*.trai-part")); len(parts) != 0 {
		t.Fatalf("part files left: %v", parts)
	}

	// A second pull downloads nothing.
	before := f.linkN
	mustRun(t, a, out, "pull")
	if f.linkN != before {
		t.Fatalf("a second pull asked for %d links", f.linkN-before)
	}

	// TRA changes notes (the local copy is ours: replaced) and A002 (the editor changed it: beside);
	// TRA removes A001 (it stays here).
	f.putFile(hexID(13), []string{"notes.txt"}, []byte("version two, longer"), true)
	f.putFile(hexID(12), []string{"Shoot 1", "A002.mov"}, []byte("second clip, new grade"), false)
	os.WriteFile(filepath.Join(footage, "Shoot 1", "A002.mov"), []byte("edited by the editor"), 0o644)
	delete(f.files, hexID(11))
	s = mustRun(t, a, out, "pull")
	if string(readFile(t, filepath.Join(footage, "notes.txt"))) != "version two, longer" {
		t.Fatal("notes is not replaced")
	}
	if string(readFile(t, filepath.Join(footage, "Shoot 1", "A002.mov"))) != "edited by the editor" {
		t.Fatal("the editor's file was written over")
	}
	beside, _ := filepath.Glob(filepath.Join(footage, "Shoot 1", "A002 (TRA *).mov"))
	if len(beside) != 1 || string(readFile(t, beside[0])) != "second clip, new grade" {
		t.Fatalf("the new version is not beside: %v", beside)
	}
	if !strings.Contains(s, "removed") || !bytes.Equal(readFile(t, filepath.Join(footage, "Shoot 1", "A001.mov")), big) {
		t.Fatalf("the removed file is not kept or not reported:\n%s", s)
	}
	// No new copy on the next pull.
	before = f.linkN
	mustRun(t, a, out, "pull")
	if f.linkN != before {
		t.Fatal("a pull after a beside copy downloads again")
	}

	// Push: a small file, a file in parts, and files that are left out.
	a.settle = 0
	os.MkdirAll(filepath.Join(project, "Exports"), 0o755)
	os.MkdirAll(filepath.Join(project, "Media Cache Files"), 0o755)
	edit := []byte("<project v1/>")
	final := bytes.Repeat([]byte("frame-"), 600) // 3,600 bytes: 4 parts of 1,000
	os.WriteFile(filepath.Join(project, "Edit.prproj"), edit, 0o644)
	os.WriteFile(filepath.Join(project, "Exports", "final cut (v1).mp4"), final, 0o644)
	os.WriteFile(filepath.Join(project, "Media Cache Files", "a.cfa"), []byte("cache"), 0o644)
	os.WriteFile(filepath.Join(project, ".DS_Store"), []byte("x"), 0o644)
	f.failPart, f.failLeft = 3, 100 // part 3 fails: the upload stops after parts 1 and 2
	out.Reset()
	a.run(context.Background(), []string{"push"})
	if len(f.arrived) != 1 || f.arrived[0] != "Edit.prproj" {
		t.Fatalf("arrived after the first push: %v\n%s", f.arrived, out.String())
	}
	st, _ := loadState(home, hexID(1))
	op := st.Open["Exports/final cut (v1).mp4"]
	if op == nil || op.S3UploadID == "" || len(op.Parts) != 2 {
		t.Fatalf("the open upload is not saved: %+v", op)
	}

	// The next push continues the same upload and sends only parts 3 and 4.
	f.failLeft = 0
	mustRun(t, a, out, "push")
	if len(f.arrived) != 2 || f.arrived[1] != "Exports/final cut (v1).mp4" {
		t.Fatalf("arrived: %v", f.arrived)
	}
	key := op.Key
	if !bytes.Equal(f.objects[key], final) {
		t.Fatal("the stored file is not correct")
	}
	for n := 1; n <= 4; n++ {
		if c := f.partPuts[key+"#"+strconv.Itoa(n)]; c != 1 {
			t.Fatalf("part %d went %d times", n, c)
		}
	}
	for k := range f.objects {
		if strings.Contains(k, "cfa") || strings.Contains(k, "DS_Store") {
			t.Fatalf("a left-out file went: %s", k)
		}
	}

	// Nothing changed: nothing goes. A changed file goes again.
	mustRun(t, a, out, "push")
	if len(f.arrived) != 2 {
		t.Fatalf("an unchanged file went again: %v", f.arrived)
	}
	later := time.Now().Add(2 * time.Second)
	os.WriteFile(filepath.Join(project, "Edit.prproj"), []byte("<project v2/>"), 0o644)
	os.Chtimes(filepath.Join(project, "Edit.prproj"), later, later)
	mustRun(t, a, out, "push")
	if len(f.arrived) != 3 || f.arrived[2] != "Edit.prproj" {
		t.Fatalf("the changed file did not go: %v", f.arrived)
	}

	// A file that changed in the last minute waits.
	a.settle = time.Minute
	os.WriteFile(filepath.Join(project, "render.mov"), []byte("still writing"), 0o644)
	s = mustRun(t, a, out, "push")
	if len(f.arrived) != 3 || !strings.Contains(s, "last minute") {
		t.Fatalf("a new file did not wait:\n%s", s)
	}

	s = mustRun(t, a, out, "status")
	if !strings.Contains(s, "open") || !strings.Contains(s, "project file(s) sent") {
		t.Fatalf("status:\n%s", s)
	}

	// A second run at the same time is refused.
	lock, err := acquireLock(home, hexID(1))
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := a.run(context.Background(), []string{"push"}); code != 1 || !strings.Contains(out.String(), "already running") {
		t.Fatalf("a second run: exit %d\n%s", code, out.String())
	}
	lock.Release()
}

func TestEndedSyncStops(t *testing.T) {
	f := newFake(t)
	dir := t.TempDir()
	a, out := testApp(t, filepath.Join(dir, "home"))
	mustRun(t, a, out, "setup", "ABCD-EFGH-JKMN", "--server", f.srv.URL, "--footage", filepath.Join(dir, "F"), "--project", filepath.Join(dir, "P"))
	f.token = "tse_" + strings.Repeat("b", 43) // the server no longer knows this computer
	out.Reset()
	if code := a.run(context.Background(), []string{"watch", "--every", "10ms"}); code != 1 || !strings.Contains(out.String(), "not set up") {
		t.Fatalf("watch with a stopped sync: exit %d\n%s", code, out.String())
	}
}
