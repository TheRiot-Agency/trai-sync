package main

// The S3 calls of an upload to R2: one PUT for a small file, or a multipart upload for a large
// file. The upload key from the broker allows only these calls, and only on the object keys that
// the broker made for this run. It cannot read, list or delete.

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type S3 struct {
	Endpoint string // https://<account>.r2.cloudflarestorage.com
	Bucket   string
	Creds    Creds
	HTTP     *http.Client
	Now      func() time.Time
	UA       string
}

// S3Error is an answer of R2 that is not a success.
type S3Error struct {
	Status  int
	Code    string
	Message string
}

func (e *S3Error) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("storage answered %d %s: %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("storage answered %d", e.Status)
}

// keyRefused is true when the key ended or the store refused it: get a new key and try again.
func keyRefused(err error) bool {
	e, ok := err.(*S3Error)
	return ok && (e.Status == 401 || e.Status == 403)
}

func noSuchUpload(err error) bool {
	e, ok := err.(*S3Error)
	return ok && (e.Code == "NoSuchUpload" || (e.Status == 404 && e.Code == ""))
}

func (s *S3) call(ctx context.Context, method, key string, query url.Values, body io.Reader, size int64, header http.Header) (*http.Response, error) {
	u, err := url.Parse(strings.TrimRight(s.Endpoint, "/"))
	if err != nil {
		return nil, fmt.Errorf("the storage address is not valid: %w", err)
	}
	u.Path = "/" + s.Bucket + "/" + key
	if query != nil {
		u.RawQuery = query.Encode()
	}
	if body == nil || size == 0 {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	// NewRequest decodes the path; keep the key exactly.
	req.URL.Path = "/" + s.Bucket + "/" + key
	req.ContentLength = size
	for k, v := range header {
		req.Header[k] = v
	}
	if s.UA != "" {
		req.Header.Set("User-Agent", s.UA)
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	signRequest(req, s.Creds, "auto", now(), unsignedPayload)
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var e struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		}
		_ = xml.Unmarshal(data, &e)
		return nil, &S3Error{Status: resp.StatusCode, Code: e.Code, Message: e.Message}
	}
	return resp, nil
}

func drain(resp *http.Response) {
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
}

// PutObject sends a whole file in one request.
func (s *S3) PutObject(ctx context.Context, key string, body io.Reader, size int64) error {
	resp, err := s.call(ctx, http.MethodPut, key, nil, body, size, nil)
	if err != nil {
		return err
	}
	drain(resp)
	return nil
}

// HeadObject gives the size of a stored object.
func (s *S3) HeadObject(ctx context.Context, key string) (int64, error) {
	resp, err := s.call(ctx, http.MethodHead, key, nil, nil, 0, nil)
	if err != nil {
		return 0, err
	}
	drain(resp)
	return resp.ContentLength, nil
}

func (s *S3) CreateMultipart(ctx context.Context, key string) (string, error) {
	resp, err := s.call(ctx, http.MethodPost, key, url.Values{"uploads": {""}}, nil, 0, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var r struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil || r.UploadID == "" {
		return "", fmt.Errorf("storage did not start the upload: %v", err)
	}
	return r.UploadID, nil
}

// UploadPart sends one part and gives its ETag.
func (s *S3) UploadPart(ctx context.Context, key, uploadID string, n int, body io.Reader, size int64) (string, error) {
	q := url.Values{"partNumber": {strconv.Itoa(n)}, "uploadId": {uploadID}}
	resp, err := s.call(ctx, http.MethodPut, key, q, body, size, nil)
	if err != nil {
		return "", err
	}
	drain(resp)
	etag := resp.Header.Get("ETag")
	if etag == "" {
		return "", fmt.Errorf("storage gave no ETag for part %d", n)
	}
	return etag, nil
}

func (s *S3) CompleteMultipart(ctx context.Context, key, uploadID string, parts map[int]string) error {
	nums := make([]int, 0, len(parts))
	for n := range parts {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	var b bytes.Buffer
	b.WriteString("<CompleteMultipartUpload>")
	for _, n := range nums {
		fmt.Fprintf(&b, "<Part><PartNumber>%d</PartNumber><ETag>", n)
		xml.EscapeText(&b, []byte(parts[n]))
		b.WriteString("</ETag></Part>")
	}
	b.WriteString("</CompleteMultipartUpload>")
	h := http.Header{"Content-Type": {"application/xml"}}
	resp, err := s.call(ctx, http.MethodPost, key, url.Values{"uploadId": {uploadID}}, bytes.NewReader(b.Bytes()), int64(b.Len()), h)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// A complete can answer 200 with an error in the body.
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var e struct {
		XMLName xml.Name
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(data, &e) == nil && e.XMLName.Local == "Error" {
		return &S3Error{Status: 500, Code: e.Code, Message: e.Message}
	}
	return nil
}

func (s *S3) AbortMultipart(ctx context.Context, key, uploadID string) error {
	resp, err := s.call(ctx, http.MethodDelete, key, url.Values{"uploadId": {uploadID}}, nil, 0, nil)
	if err != nil {
		return err
	}
	drain(resp)
	return nil
}
