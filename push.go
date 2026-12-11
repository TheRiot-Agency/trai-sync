package main

// push: the project folder goes to the send folder in TRAi Files.
//
// - A file is sent when it is new or changed (size or time), and when nothing wrote to it for a
//   short time (settle), so a render or a save that is still going does not go half done.
// - Caches and system files are not sent (names.go).
// - Each file gets a new upload from the broker. Large files go in parts; the state is saved after
//   each part, so a stop continues at the next run (6 days at most).
// - When TRAi Files records the file, a file that had the name goes to the trash there (the old
//   version). Nothing is deleted on this computer.

import (
	"context"
	"unicode/utf16"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxFileSize = 10000 * 64 * 1024 * 1024 // the broker's limit: 10,000 parts of 64 MiB
	maxParts    = 32
	batchSize   = 25
)

type pushReport struct {
	Sent, Unchanged, Waiting, Skipped, Failed int
	Bytes                                     int64
}

type candidate struct {
	rel   string // with "/"
	full  string
	parts []string
	size  int64
	mtime time.Time
}

func (a *App) scanProject(sc *SyncConfig, st *State, rep *pushReport) ([]candidate, error) {
	if _, err := os.Stat(sc.Project); err != nil {
		return nil, fmt.Errorf("the project folder %s is not there: %w", sc.Project, err)
	}
	var out []candidate
	now := a.now()
	err := filepath.WalkDir(sc.Project, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			a.say("  Cannot read %s: %v", p, err)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if p == sc.Project {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipDir(name) || inside(p, sc.Footage) || strings.HasSuffix(strings.ToLower(name), ".trai-part") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || skipFile(name) {
			return nil
		}
		rel, err := filepath.Rel(sc.Project, p)
		if err != nil {
			return nil
		}
		rel = toSlash(rel)
		parts := strings.Split(rel, "/")
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if bad := badName(parts); bad != "" {
			rep.Skipped++
			a.say("  Not sent (TRAi Files does not accept the name %q): %s", bad, rel)
			return nil
		}
		if len(parts) > maxParts {
			rep.Skipped++
			a.say("  Not sent (more than %d folders deep): %s", maxParts, rel)
			return nil
		}
		if info.Size() > maxFileSize {
			rep.Skipped++
			a.say("  Not sent (larger than %s): %s", human(maxFileSize), rel)
			return nil
		}
		if s := st.Sent[rel]; s != nil && s.Size == info.Size() && s.ModTime == info.ModTime().UnixNano() {
			rep.Unchanged++
			return nil
		}
		// A time in the future (a wrong clock) does not wait: it would never go.
		if age := now.Sub(info.ModTime()); age >= 0 && age < a.settle {
			rep.Waiting++
			return nil
		}
		out = append(out, candidate{rel: rel, full: p, parts: parts, size: info.Size(), mtime: info.ModTime()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, err
}

func (a *App) push(ctx context.Context, sc *SyncConfig, st *State, api *API) (*pushReport, error) {
	rep := &pushReport{}
	cands, err := a.scanProject(sc, st, rep)
	if err != nil {
		return rep, err
	}
	// An open upload of a file that changed since is not continued: the file goes as new.
	for rel, op := range st.Open {
		info, err := os.Stat(filepath.Join(sc.Project, filepath.FromSlash(rel)))
		if err != nil || info.Size() != op.Size || info.ModTime().UnixNano() != op.ModTime {
			st.update(func() { delete(st.Open, rel) })
		}
	}
	if len(cands) > 0 {
		var total int64
		for _, c := range cands {
			total += c.size
		}
		a.say("Sending %d file(s), %s.", len(cands), human(total))
	}
	for i := 0; i < len(cands); i += batchSize {
		end := i + batchSize
		if end > len(cands) {
			end = len(cands)
		}
		if err := a.pushBatch(ctx, st, api, cands[i:end], i, len(cands), rep); err != nil {
			return rep, err
		}
	}
	st.update(func() { st.LastPush = a.now().UTC().Format(time.RFC3339) })
	return rep, nil
}

func (a *App) pushBatch(ctx context.Context, st *State, api *API, batch []candidate, done, total int, rep *pushReport) error {
	var files []KeyFile
	var resume []string
	var fresh []candidate
	for _, c := range batch {
		if op := st.Open[c.rel]; op != nil {
			resume = append(resume, op.UploadID)
			continue
		}
		files = append(files, KeyFile{Path: c.parts, Size: c.size, Modified: c.mtime.UTC().Format(time.RFC3339)})
		fresh = append(fresh, c)
	}
	keys, err := api.Keys(ctx, files, resume)
	if err != nil {
		return err
	}
	if len(keys.Uploads) < len(fresh) {
		return errors.New("the server gave fewer uploads than asked")
	}
	now := a.now().UTC().Format(time.RFC3339)
	// The new uploads come first, in the order asked. Save them before any byte goes.
	st.update(func() {
		for i, c := range fresh {
			u := keys.Uploads[i]
			st.Open[c.rel] = &OpenUpload{UploadID: u.ID, Key: u.Key, Size: c.size, ModTime: c.mtime.UnixNano(), Created: now}
		}
		for _, id := range keys.NotOpen {
			for rel, op := range st.Open {
				if op.UploadID == id {
					delete(st.Open, rel)
				}
			}
		}
	})
	known := map[string]bool{}
	for _, u := range keys.Uploads {
		known[u.ID] = true
	}
	ids := []string{}
	for _, c := range batch {
		if op := st.Open[c.rel]; op != nil && known[op.UploadID] {
			ids = append(ids, op.UploadID)
		}
	}
	kh := &keyHolder{api: api, ids: ids}
	kh.set(keys)
	for n, c := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		op := st.Open[c.rel]
		if op == nil || !known[op.UploadID] {
			// The upload ended on the server (older than 6 days): the next run sends it as new.
			rep.Failed++
			a.say("  [%d/%d] %s: the upload ended; it goes again at the next run.", done+n+1, total, c.rel)
			continue
		}
		a.say("  [%d/%d] %s (%s)", done+n+1, total, c.rel, human(c.size))
		res, err := a.sendFile(ctx, st, kh, c, op)
		if err != nil {
			if syncEnded(err) || ctx.Err() != nil {
				return err
			}
			rep.Failed++
			st.update(func() { op.LastError = err.Error() })
			a.say("    Not sent: %v. The next run tries again.", err)
			continue
		}
		rep.Sent++
		rep.Bytes += c.size
		if res.Replaced != "" {
			a.say("    In TRAi Files; the older version went to the trash there.")
		}
		st.update(func() {
			delete(st.Open, c.rel)
			st.Sent[c.rel] = &SentFile{Size: c.size, ModTime: c.mtime.UnixNano(), NodeID: res.NodeID, At: a.now().UTC().Format(time.RFC3339)}
		})
	}
	return nil
}

// keyHolder keeps the upload key of a batch and gets a new one before it ends.
type keyHolder struct {
	api *API
	ids []string

	mu       sync.Mutex
	s3       S3
	partSize int64
	expires  time.Time
}

func (k *keyHolder) set(r *KeysResult) {
	k.s3 = S3{Endpoint: r.Endpoint, Bucket: r.Bucket, HTTP: k.api.HTTP, UA: k.api.UA}
	if r.Credentials != nil {
		k.s3.Creds = Creds{AccessKeyID: r.Credentials.AccessKeyID, Secret: r.Credentials.SecretAccessKey, Session: r.Credentials.SessionToken}
		k.expires, _ = time.Parse(time.RFC3339, r.Credentials.ExpiresAt)
	}
	k.partSize = r.PartSize
	if k.partSize <= 0 {
		k.partSize = 64 * 1024 * 1024
	}
}

// get gives the client with a key that lasts 5 more minutes or more. force: get a new key now.
func (k *keyHolder) get(ctx context.Context, force bool) (*S3, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if force || k.expires.IsZero() || time.Until(k.expires) < 5*time.Minute {
		r, err := k.api.Keys(ctx, nil, k.ids)
		if err != nil {
			return nil, err
		}
		if r.Credentials == nil {
			return nil, errors.New("the server gave no upload key")
		}
		k.set(r)
	}
	s := k.s3
	return &s, nil
}

// withKey runs f with the upload key; a refused key gets one new key and one more try.
func (k *keyHolder) withKey(ctx context.Context, f func(*S3) error) error {
	s, err := k.get(ctx, false)
	if err != nil {
		return err
	}
	err = f(s)
	if !keyRefused(err) {
		return err
	}
	if s, err = k.get(ctx, true); err != nil {
		return err
	}
	return f(s)
}

func (a *App) sendFile(ctx context.Context, st *State, kh *keyHolder, c candidate, op *OpenUpload) (*ArrivedResult, error) {
	f, err := os.Open(c.full)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if c.size <= kh.partSize {
		err = kh.withKey(ctx, func(s *S3) error {
			return retry(ctx, a, func() error { return s.PutObject(ctx, op.Key, io.NewSectionReader(f, 0, c.size), c.size) })
		})
	} else {
		err = a.sendParts(ctx, st, kh, f, c, op)
	}
	if err != nil {
		return nil, err
	}
	// Record the file. The store is complete, so a 409 here is a short wait or a name problem.
	var res *ArrivedResult
	for attempt := 0; attempt < 4; attempt++ {
		res, err = kh.api.Arrived(ctx, op.UploadID)
		if err == nil {
			return res, nil
		}
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != 409 || attempt == 3 {
			break
		}
		sleepCtx(ctx, a.apiWait(attempt+1))
	}
	return nil, err
}

func (a *App) sendParts(ctx context.Context, st *State, kh *keyHolder, f *os.File, c candidate, op *OpenUpload) error {
	for restart := 0; restart < 2; restart++ {
		if op.S3UploadID == "" || op.PartSize != kh.partSize {
			var id string
			err := kh.withKey(ctx, func(s *S3) error {
				return retry(ctx, a, func() (e error) { id, e = s.CreateMultipart(ctx, op.Key); return e })
			})
			if err != nil {
				return err
			}
			st.update(func() { op.S3UploadID = id; op.PartSize = kh.partSize; op.Parts = map[int]string{} })
		}
		count := int((c.size + op.PartSize - 1) / op.PartSize)
		todo := make(chan int)
		workers := a.workers
		if workers <= 0 {
			workers = 4
		}
		errs := make(chan error, workers)
		var wg sync.WaitGroup
		var doneBytes int64
		var dmu sync.Mutex
		pctx, cancel := context.WithCancel(ctx)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for n := range todo {
					offset := int64(n-1) * op.PartSize
					size := op.PartSize
					if offset+size > c.size {
						size = c.size - offset
					}
					var etag string
					err := kh.withKey(pctx, func(s *S3) error {
						return retry(pctx, a, func() (e error) {
							etag, e = s.UploadPart(pctx, op.Key, op.S3UploadID, n, io.NewSectionReader(f, offset, size), size)
							return e
						})
					})
					if err != nil {
						errs <- err
						cancel()
						return
					}
					st.update(func() { op.Parts[n] = etag })
					dmu.Lock()
					doneBytes += size
					a.say("    part %d of %d (%s of %s)", n, count, human(doneBytes), human(c.size))
					dmu.Unlock()
				}
			}()
		}
	feed:
		for n := 1; n <= count; n++ {
			st.mu.Lock()
			_, have := op.Parts[n]
			st.mu.Unlock()
			if have {
				continue
			}
			select {
			case todo <- n:
			case <-pctx.Done():
				break feed
			}
		}
		close(todo)
		wg.Wait()
		cancel()
		var partErr error
		select {
		case partErr = <-errs:
		default:
		}
		if partErr == nil && ctx.Err() != nil {
			partErr = ctx.Err()
		}
		if partErr != nil {
			if noSuchUpload(partErr) && restart == 0 {
				// The store ended this upload (7 days, or it was aborted): start the parts again.
				st.update(func() { op.S3UploadID = ""; op.Parts = nil })
				continue
			}
			return partErr
		}
		parts := map[int]string{}
		st.mu.Lock()
		for n, e := range op.Parts {
			parts[n] = e
		}
		st.mu.Unlock()
		err := kh.withKey(ctx, func(s *S3) error {
			return retry(ctx, a, func() error { return s.CompleteMultipart(ctx, op.Key, op.S3UploadID, parts) })
		})
		if err == nil {
			return nil
		}
		if noSuchUpload(err) {
			// Maybe an earlier run completed it and stopped before it saved: check the store.
			var size int64
			herr := kh.withKey(ctx, func(s *S3) (e error) { size, e = s.HeadObject(ctx, op.Key); return e })
			if herr == nil && size == c.size {
				return nil
			}
			if restart == 0 {
				st.update(func() { op.S3UploadID = ""; op.Parts = nil })
				continue
			}
		}
		return err
	}
	return errors.New("the upload could not complete")
}

// badName gives the first name that the server refuses (files-broker cleanName): empty after
// the spaces are removed, longer than 255 (UTF-16), or with "\\" or a control character.
func badName(parts []string) string {
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" || t == "." || t == ".." || len(utf16.Encode([]rune(t))) > 255 || strings.ContainsAny(t, "/\\") {
			return p
		}
		for _, r := range t {
			if r < 32 || r == 127 {
				return p
			}
		}
	}
	return ""
}

// retry tries a store call again after a network error or a 5xx; a 4xx goes back at once.
func retry(ctx context.Context, a *App, f func() error) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			if e := sleepCtx(ctx, a.apiWait(attempt)); e != nil {
				return e
			}
		}
		err = f()
		if err == nil || ctx.Err() != nil {
			return err
		}
		var se *S3Error
		if errors.As(err, &se) && se.Status < 500 && se.Status != 429 {
			return err
		}
	}
	return err
}
