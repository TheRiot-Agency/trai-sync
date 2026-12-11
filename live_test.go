package main

// A check against the real R2, with a scoped upload key like the one the broker gives. It runs
// only when TRAI_SYNC_LIVE_ENDPOINT, _BUCKET, _AKID, _SECRET, _SESSION and _PREFIX are set; CI
// does not set them. The key must allow the upload actions on <prefix>small.bin and
// <prefix>multi.bin only. The objects stay; remove them with the parent key after the check.

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"os"
	"testing"
)

func TestLiveR2(t *testing.T) {
	env := func(k string) string { return os.Getenv("TRAI_SYNC_LIVE_" + k) }
	if env("ENDPOINT") == "" {
		t.Skip("no live key")
	}
	ctx := context.Background()
	s := &S3{Endpoint: env("ENDPOINT"), Bucket: env("BUCKET"), HTTP: http.DefaultClient,
		Creds: Creds{AccessKeyID: env("AKID"), Secret: env("SECRET"), Session: env("SESSION")}, UA: "trai-sync-live-test"}
	prefix := env("PREFIX")

	small := []byte("trai-sync live check, one PUT")
	if err := s.PutObject(ctx, prefix+"small.bin", bytes.NewReader(small), int64(len(small))); err != nil {
		t.Fatalf("put: %v", err)
	}
	if n, err := s.HeadObject(ctx, prefix+"small.bin"); err != nil || n != int64(len(small)) {
		t.Fatalf("head: %d %v", n, err)
	}

	// Two parts: R2 needs 5 MiB or more for each part but the last.
	part := int64(5 * 1024 * 1024)
	data := make([]byte, part+1234)
	rand.Read(data)
	key := prefix + "multi.bin"
	id, err := s.CreateMultipart(ctx, key)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	parts := map[int]string{}
	for n, off := 1, int64(0); off < int64(len(data)); n, off = n+1, off+part {
		end := off + part
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		etag, err := s.UploadPart(ctx, key, id, n, bytes.NewReader(data[off:end]), end-off)
		if err != nil {
			t.Fatalf("part %d: %v", n, err)
		}
		parts[n] = etag
	}
	if err := s.CompleteMultipart(ctx, key, id, parts); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if n, err := s.HeadObject(ctx, key); err != nil || n != int64(len(data)) {
		t.Fatalf("head multi: %d %v", n, err)
	}

	// A multipart upload that is aborted: allowed.
	id2, err := s.CreateMultipart(ctx, key)
	if err != nil {
		t.Fatalf("create 2: %v", err)
	}
	if err := s.AbortMultipart(ctx, key, id2); err != nil {
		t.Fatalf("abort: %v", err)
	}

	// The key cannot read, delete, or write another key.
	for _, c := range []struct{ method, key string }{{"GET", prefix + "small.bin"}, {"DELETE", prefix + "small.bin"}, {"PUT", prefix + "other.bin"}} {
		var body *bytes.Reader
		size := int64(0)
		if c.method == "PUT" {
			body, size = bytes.NewReader([]byte("x")), 1
		}
		var err error
		if body != nil {
			_, err = s.call(ctx, c.method, c.key, nil, body, size, nil)
		} else {
			_, err = s.call(ctx, c.method, c.key, nil, nil, 0, nil)
		}
		if !keyRefused(err) {
			t.Errorf("%s %s: want a refusal, got %v", c.method, c.key, err)
		}
	}
}
