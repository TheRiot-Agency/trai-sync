package main

// pull: the footage comes from TRAi Files to the footage folder on this computer.
//
// - A download goes to "<name>.<etag>.trai-part" and continues from where it stopped (HTTP
//   Range). A link lasts 1 hour; the helper asks for a new one when it ends.
// - A file that changed on TRA's side replaces the local copy only when the editor did not change
//   that copy. Else the new version goes beside it, as "<name> (TRA <date>)<ext>".
// - A file that TRA removed stays on this computer. The helper says so one time.

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type pullReport struct {
	Downloaded, Unchanged, Adopted, Moved, Beside, Failed int
	Bytes                                                 int64
	Gone                                                  []string
}

type pullJob struct {
	item   ManifestItem
	target string // full local path
	rel    string // below the footage folder, with "/"
}

func toSlash(p string) string { return filepath.ToSlash(p) }

// sameAsState is true when the local file is the copy that the helper wrote.
func sameAsState(full string, p *PulledFile) bool {
	st, err := os.Stat(full)
	return err == nil && st.Mode().IsRegular() && st.Size() == p.Size && st.ModTime().UnixNano() == p.ModTime
}

// besideName: "clip.mov" -> "clip (TRA 2026-12-11).mov"; a number is added when that name is taken.
func besideName(full string, day string) string {
	ext := filepath.Ext(full)
	base := strings.TrimSuffix(full, ext)
	for i := 1; ; i++ {
		n := fmt.Sprintf("%s (TRA %s)%s", base, day, ext)
		if i > 1 {
			n = fmt.Sprintf("%s (TRA %s %d)%s", base, day, i, ext)
		}
		if _, err := os.Lstat(n); errors.Is(err, os.ErrNotExist) {
			return n
		}
	}
}

func (a *App) pull(ctx context.Context, sc *SyncConfig, st *State, api *API) (*pullReport, error) {
	rep := &pullReport{}
	items, err := api.Manifest(ctx)
	if err != nil {
		return rep, err
	}
	if err := os.MkdirAll(sc.Footage, 0o755); err != nil {
		return rep, err
	}
	day := a.now().Format("2006-01-02")
	seen := map[string]bool{}
	var jobs []pullJob
	for _, it := range items {
		rel, err := localPath(it.Path)
		if err != nil {
			a.say("  Not copied (the name is not valid here): %s", strings.Join(it.Path, "/"))
			continue
		}
		full := filepath.Join(sc.Footage, rel)
		if it.Kind == "folder" {
			if err := os.MkdirAll(full, 0o755); err != nil {
				a.say("  Cannot make the folder %s: %v", rel, err)
			}
			continue
		}
		if it.Kind != "file" {
			continue
		}
		seen[it.ID] = true
		prev := st.Pulled[it.ID]
		if prev != nil && prev.ETag == it.ETag && prev.Size == it.Size {
			if prev.Gone {
				st.update(func() { prev.Gone = false })
			}
			// The copy that we wrote is still there (maybe beside a file that the editor changed).
			old := filepath.Join(sc.Footage, filepath.FromSlash(prev.Path))
			if sameAsState(old, prev) {
				if prev.Path == toSlash(rel) || exists(full) {
					rep.Unchanged++
					continue
				}
				// TRA moved or renamed the file: move the local copy, do not download it again.
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err == nil && os.Rename(old, full) == nil {
					if info, err := os.Stat(full); err == nil {
						st.update(func() { prev.Path = toSlash(rel); prev.ModTime = info.ModTime().UnixNano() })
					}
					rep.Moved++
					continue
				}
			}
			// Only the time of the file changed.
			if prev.Path == toSlash(rel) && fileSize(full) == it.Size {
				rep.Unchanged++
				continue
			}
		}
		target := full
		if exists(full) {
			switch {
			case prev != nil && sameAsState(full, prev):
				// The local copy is the one we wrote: the new version replaces it.
			case prev == nil && fileSize(full) == it.Size:
				// A copy that the editor put there (for example from a share link): keep it.
				if info, err := os.Stat(full); err == nil {
					st.update(func() {
						st.Pulled[it.ID] = &PulledFile{Path: toSlash(rel), ETag: it.ETag, Size: it.Size, ModTime: info.ModTime().UnixNano()}
					})
					rep.Adopted++
					continue
				}
			default:
				target = besideName(full, day)
				rep.Beside++
			}
		}
		relTarget, _ := filepath.Rel(sc.Footage, target)
		jobs = append(jobs, pullJob{item: it, target: target, rel: toSlash(relTarget)})
	}

	for id, p := range st.Pulled {
		if !seen[id] && !p.Gone {
			rep.Gone = append(rep.Gone, p.Path)
			p := p
			st.update(func() { p.Gone = true })
		}
	}

	if len(jobs) > 0 {
		var total int64
		for _, j := range jobs {
			total += j.item.Size
		}
		a.say("Downloading %d file(s), %s.", len(jobs), human(total))
	}
	d := &downloader{app: a, api: api}
	for i, j := range jobs {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		a.say("  [%d/%d] %s (%s)", i+1, len(jobs), j.rel, human(j.item.Size))
		info, err := d.fetch(ctx, j.item, j.target)
		if err != nil {
			if syncEnded(err) || ctx.Err() != nil {
				return rep, err
			}
			rep.Failed++
			a.say("    Not complete: %v. The next run continues it.", err)
			continue
		}
		rep.Downloaded++
		rep.Bytes += j.item.Size
		st.update(func() {
			st.Pulled[j.item.ID] = &PulledFile{Path: j.rel, ETag: j.item.ETag, Size: j.item.Size, ModTime: info.ModTime().UnixNano()}
		})
	}
	st.update(func() { st.LastPull = a.now().UTC().Format(time.RFC3339) })
	return rep, nil
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func fileSize(p string) int64 {
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return -1
	}
	return st.Size()
}

type downloader struct {
	app *App
	api *API
}

var errGoneFromServer = errors.New("the file is no longer in the footage")

// link gets a new signed link for one file.
func (d *downloader) link(ctx context.Context, id string) (string, error) {
	r, err := d.api.Links(ctx, []string{id})
	if err != nil {
		return "", err
	}
	if len(r.Links) != 1 {
		return "", errGoneFromServer
	}
	return r.Links[0].URL, nil
}

func partName(target, etag string) string {
	tag := strings.Trim(etag, `"`)
	if len(tag) > 12 {
		tag = tag[:12]
	}
	if tag == "" {
		tag = "new"
	}
	return target + "." + tag + ".trai-part"
}

// fetch downloads one file to target and gives the file info of the result.
func (d *downloader) fetch(ctx context.Context, it ManifestItem, target string) (os.FileInfo, error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, err
	}
	part := partName(target, it.ETag)
	// A part file of an older version of this file is ours and is not needed now.
	if olds, _ := filepath.Glob(globEscape(target) + ".*.trai-part"); len(olds) > 0 {
		for _, o := range olds {
			if o != part {
				os.Remove(o)
			}
		}
	}
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	off, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	if off > it.Size {
		if err := f.Truncate(0); err != nil {
			return nil, err
		}
		off = 0
	}

	var url string
	var linkAt time.Time
	failures := 0
	lastShow := time.Now()
	for off < it.Size {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if url == "" || time.Since(linkAt) > 50*time.Minute {
			if url, err = d.link(ctx, it.ID); err != nil {
				return nil, err
			}
			linkAt = time.Now()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Range", "bytes="+strconv.FormatInt(off, 10)+"-")
		req.Header.Set("User-Agent", d.api.UA)
		resp, err := d.api.HTTP.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			failures++
			if failures > 8 {
				return nil, err
			}
			sleepCtx(ctx, d.api.wait(failures))
			continue
		}
		switch {
		case resp.StatusCode == http.StatusPartialContent:
		case resp.StatusCode == http.StatusOK:
			// The store sent the whole file: start again at 0.
			if off > 0 {
				if err := f.Truncate(0); err != nil {
					resp.Body.Close()
					return nil, err
				}
				off = 0
			}
		case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			f.Truncate(0)
			off = 0
			failures++
			if failures > 8 {
				return nil, errors.New("the store refused the range")
			}
			continue
		case resp.StatusCode == 401 || resp.StatusCode == 403:
			// The link ended: get a new one.
			drain(resp)
			url = ""
			failures++
			if failures > 8 {
				return nil, fmt.Errorf("the store refused the link (%d)", resp.StatusCode)
			}
			continue
		case resp.StatusCode == 404:
			drain(resp)
			return nil, errGoneFromServer
		default:
			drain(resp)
			failures++
			if failures > 8 {
				return nil, fmt.Errorf("the store answered %d", resp.StatusCode)
			}
			sleepCtx(ctx, d.api.wait(failures))
			continue
		}
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			resp.Body.Close()
			return nil, err
		}
		w := &countWriter{w: f}
		_, cerr := io.Copy(w, &progressReader{r: resp.Body, every: 15 * time.Second, last: &lastShow, show: func() {
			d.app.say("    %s of %s", human(off+w.n), human(it.Size))
		}})
		resp.Body.Close()
		if w.n > 0 {
			failures = 0
		}
		off += w.n
		if cerr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			failures++
			if failures > 8 {
				return nil, cerr
			}
			sleepCtx(ctx, d.api.wait(failures))
		}
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	if size, _ := f.Seek(0, io.SeekEnd); size != it.Size {
		f.Truncate(0)
		return nil, fmt.Errorf("the size is %d, not %d", size, it.Size)
	}
	if it.MD5 != "" {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		h := md5.New()
		if _, err := io.Copy(h, f); err != nil {
			return nil, err
		}
		if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), it.MD5) {
			f.Truncate(0)
			return nil, errors.New("the check sum is not correct; the next run downloads it again")
		}
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if t, err := time.Parse(time.RFC3339, it.Modified); err == nil {
		os.Chtimes(part, t, t)
	}
	if err := os.Rename(part, target); err != nil {
		return nil, err
	}
	return os.Stat(target)
}

// globEscape escapes the characters that filepath.Glob reads as a pattern.
func globEscape(p string) string {
	if os.PathSeparator == '\\' {
		// On Windows "\" is the separator, so Glob has no escape: put [ ] round each special.
		r := strings.NewReplacer("[", "[[]", "*", "[*]", "?", "[?]")
		return r.Replace(p)
	}
	r := strings.NewReplacer(`\`, `\\`, "[", `\[`, "*", `\*`, "?", `\?`)
	return r.Replace(p)
}

func (a *API) wait(n int) time.Duration {
	if a.Wait != nil {
		return a.Wait(n)
	}
	return defaultWait(n)
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

type progressReader struct {
	r     io.Reader
	every time.Duration
	last  *time.Time
	show  func()
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if time.Since(*p.last) >= p.every {
		*p.last = time.Now()
		p.show()
	}
	return n, err
}

func human(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}
