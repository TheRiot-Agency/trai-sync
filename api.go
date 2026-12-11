package main

// The broker (share.theriot.agency/e/v1/*). The device token goes as a Bearer token. The broker
// keeps only the SHA-256 of the token.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type API struct {
	Base  string
	Token string
	UA    string
	HTTP  *http.Client
	// Wait is the pause before a retry; tests make it short.
	Wait func(attempt int) time.Duration
}

// APIError is an answer of the broker that is not a success. Message is for the person.
type APIError struct {
	Status  int
	Message string
	State   string
}

func (e *APIError) Error() string { return e.Message }

// syncEnded is true when the broker says that the sync is stopped or ended, or that this
// computer is not set up: going on cannot help.
func syncEnded(err error) bool {
	var e *APIError
	return errors.As(err, &e) && (e.Status == 410 || e.Status == 401)
}

func defaultWait(attempt int) time.Duration { return time.Duration(attempt*attempt) * 2 * time.Second }

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// call sends one request. A network error, a 5xx or a 429 is tried again 3 times.
func (a *API) call(ctx context.Context, method, path string, in, out any) error {
	wait := a.Wait
	if wait == nil {
		wait = defaultWait
	}
	var payload []byte
	if in != nil {
		var err error
		if payload, err = json.Marshal(in); err != nil {
			return err
		}
	}
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			if err := sleepCtx(ctx, wait(attempt)); err != nil {
				return err
			}
		}
		var body io.Reader = http.NoBody
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.Base, "/")+path, body)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if a.Token != "" {
			req.Header.Set("Authorization", "Bearer "+a.Token)
		}
		if a.UA != "" {
			req.Header.Set("User-Agent", a.UA)
		}
		resp, err := a.HTTP.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			last = fmt.Errorf("cannot reach %s: %w", a.Base, err)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if err != nil {
			last = err
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("the answer of the server is not valid: %w", err)
			}
			return nil
		}
		var e struct {
			Error string `json:"error"`
			State string `json:"state"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.Error
		if msg == "" {
			msg = "the server answered " + strconv.Itoa(resp.StatusCode)
			if strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
				msg += " (a web page, not the sync service: a network filter or a proxy can cause this)"
			}
		}
		ae := &APIError{Status: resp.StatusCode, Message: msg, State: e.State}
		if resp.StatusCode >= 500 || resp.StatusCode == 429 {
			last = ae
			continue
		}
		return ae
	}
	return last
}

type SyncInfo struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	EndsAt     string `json:"ends_at"`
	Editor     string `json:"editor"`
	SendFolder string `json:"send_folder"`
}

type RedeemResult struct {
	Token    string   `json:"token"`
	DeviceID string   `json:"device_id"`
	Sync     SyncInfo `json:"sync"`
}

func (a *API) Redeem(ctx context.Context, code, name, platform string) (*RedeemResult, error) {
	var r RedeemResult
	if err := a.call(ctx, http.MethodPost, "/e/v1/redeem", map[string]string{"code": code, "name": name, "platform": platform}, &r); err != nil {
		return nil, err
	}
	if r.Token == "" || r.Sync.ID == "" {
		return nil, errors.New("the server did not give a device token")
	}
	return &r, nil
}

type StatusResult struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Message    string `json:"message"`
	Editor     string `json:"editor"`
	EndsAt     string `json:"ends_at"`
	State      string `json:"state"`
	SendFolder string `json:"send_folder"`
	FilesSent  int64  `json:"files_sent"`
	BytesSent  int64  `json:"bytes_sent"`
}

func (a *API) Status(ctx context.Context) (*StatusResult, error) {
	var r StatusResult
	return &r, a.call(ctx, http.MethodGet, "/e/v1/status", nil, &r)
}

type ManifestItem struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Path     []string `json:"path"`
	Size     int64    `json:"size"`
	ETag     string   `json:"etag"`
	MD5      string   `json:"md5"`
	Modified string   `json:"modified"`
}

type manifestPage struct {
	Items []ManifestItem `json:"items"`
	More  bool           `json:"more"`
	Next  int            `json:"next"`
}

// Manifest reads each page of the footage list.
func (a *API) Manifest(ctx context.Context) ([]ManifestItem, error) {
	var all []ManifestItem
	off := 0
	for page := 0; page < 1000; page++ {
		var p manifestPage
		if err := a.call(ctx, http.MethodGet, "/e/v1/manifest?offset="+strconv.Itoa(off), nil, &p); err != nil {
			return nil, err
		}
		all = append(all, p.Items...)
		if !p.More || p.Next <= off {
			return all, nil
		}
		off = p.Next
	}
	return nil, errors.New("the footage list has too many pages")
}

type Link struct {
	ID   string `json:"id"`
	Size int64  `json:"size"`
	ETag string `json:"etag"`
	URL  string `json:"url"`
}

type linksResult struct {
	Links     []Link   `json:"links"`
	Missing   []string `json:"missing"`
	ExpiresAt string   `json:"expires_at"`
}

// Links gives signed download links (1 hour) for up to 200 files.
func (a *API) Links(ctx context.Context, ids []string) (*linksResult, error) {
	var r linksResult
	return &r, a.call(ctx, http.MethodPost, "/e/v1/links", map[string]any{"ids": ids}, &r)
}

type KeyFile struct {
	Path     []string `json:"path"`
	Size     int64    `json:"size"`
	Modified string   `json:"modified,omitempty"`
}

type Upload struct {
	ID   string   `json:"id"`
	Key  string   `json:"key"`
	Path []string `json:"path"`
	Size int64    `json:"size"`
}

type KeyCreds struct {
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	SessionToken    string `json:"session_token"`
	ExpiresAt       string `json:"expires_at"`
}

type KeysResult struct {
	Endpoint    string    `json:"endpoint"`
	Bucket      string    `json:"bucket"`
	PartSize    int64     `json:"part_size"`
	Credentials *KeyCreds `json:"credentials"`
	Uploads     []Upload  `json:"uploads"`
	NotOpen     []string  `json:"not_open"`
}

// Keys makes new uploads for files, and gives one upload key (1 hour) for those and for the
// open uploads in resume. At most 25 in all.
func (a *API) Keys(ctx context.Context, files []KeyFile, resume []string) (*KeysResult, error) {
	if files == nil {
		files = []KeyFile{}
	}
	if resume == nil {
		resume = []string{}
	}
	var r KeysResult
	return &r, a.call(ctx, http.MethodPost, "/e/v1/keys", map[string]any{"files": files, "resume": resume}, &r)
}

type ArrivedResult struct {
	NodeID   string `json:"node_id"`
	Name     string `json:"name"`
	Replaced string `json:"replaced"`
	Already  bool   `json:"already"`
}

func (a *API) Arrived(ctx context.Context, uploadID string) (*ArrivedResult, error) {
	var r ArrivedResult
	return &r, a.call(ctx, http.MethodPost, "/e/v1/arrived", map[string]string{"upload_id": uploadID}, &r)
}
