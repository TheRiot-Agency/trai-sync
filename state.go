package main

// The local files of the helper, in the user's config folder (TRAI_SYNC_HOME for tests):
//   config.json        each sync on this computer: its device token and its two folders (0600)
//   state-<sync>.json  what was downloaded, what was sent, and the uploads that are not complete
//   lock-<sync>        one run at a time for each sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

func homeDir() (string, error) {
	if v := os.Getenv("TRAI_SYNC_HOME"); v != "" {
		return v, nil
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "trai-sync"), nil
}

// writeJSON writes v to path through a temporary file, so a stop in the middle never leaves a
// half file.
func writeJSON(path string, v any, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type SyncConfig struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Editor     string `json:"editor"`
	SendFolder string `json:"send_folder"`
	EndsAt     string `json:"ends_at"`
	DeviceID   string `json:"device_id"`
	Token      string `json:"token"`
	Server     string `json:"server"`
	Footage    string `json:"footage"`
	Project    string `json:"project"`
}

type Config struct {
	Syncs []*SyncConfig `json:"syncs"`
}

func loadConfig(home string) (*Config, error) {
	var c Config
	data, err := os.ReadFile(filepath.Join(home, "config.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return &c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("the settings file %s is not valid: %w", filepath.Join(home, "config.json"), err)
	}
	return &c, nil
}

func (c *Config) save(home string) error {
	return writeJSON(filepath.Join(home, "config.json"), c, 0o600)
}

// pick finds the sync to use. With one sync on this computer, sel can be empty. Else sel is
// the start of the sync id or a part of its title.
func (c *Config) pick(sel string) (*SyncConfig, error) {
	if len(c.Syncs) == 0 {
		return nil, errors.New("this computer is not set up. Get a setup code in TRA Work (My Tasks), then run: trai-sync setup <code>")
	}
	if sel == "" {
		if len(c.Syncs) == 1 {
			return c.Syncs[0], nil
		}
		return nil, fmt.Errorf("this computer has %d syncs. Add --sync <name>. Run trai-sync status to see them", len(c.Syncs))
	}
	var found []*SyncConfig
	low := strings.ToLower(sel)
	for _, s := range c.Syncs {
		if strings.HasPrefix(s.ID, low) || strings.Contains(strings.ToLower(s.Title), low) {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return nil, fmt.Errorf("no sync on this computer matches %q", sel)
	default:
		return nil, fmt.Errorf("more than one sync matches %q. Use more of the name", sel)
	}
}

// PulledFile is one footage file on this computer.
type PulledFile struct {
	Path    string `json:"path"` // below the footage folder, with "/"
	ETag    string `json:"etag"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"` // of the local file after the download (Unix ns)
	Gone    bool   `json:"gone,omitempty"`
}

// SentFile is one project file that arrived in TRAi Files.
type SentFile struct {
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
	NodeID  string `json:"node_id"`
	At      string `json:"at"`
}

// OpenUpload is an upload that started and is not recorded yet.
type OpenUpload struct {
	UploadID   string         `json:"upload_id"`
	Key        string         `json:"key"`
	Size       int64          `json:"size"`
	ModTime    int64          `json:"mtime"`
	S3UploadID string         `json:"s3_upload_id,omitempty"`
	PartSize   int64          `json:"part_size,omitempty"`
	Parts      map[int]string `json:"parts,omitempty"`
	Created    string         `json:"created"`
	LastError  string         `json:"last_error,omitempty"`
}

type State struct {
	Pulled   map[string]*PulledFile `json:"pulled"`
	Sent     map[string]*SentFile   `json:"sent"`
	Open     map[string]*OpenUpload `json:"open"`
	LastPull string                 `json:"last_pull,omitempty"`
	LastPush string                 `json:"last_push,omitempty"`

	mu   sync.Mutex
	path string
}

func loadState(home, syncID string) (*State, error) {
	st := &State{path: filepath.Join(home, "state-"+syncID+".json")}
	data, err := os.ReadFile(st.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(data, st); err != nil {
			return nil, fmt.Errorf("the state file %s is not valid: %w", st.path, err)
		}
	}
	if st.Pulled == nil {
		st.Pulled = map[string]*PulledFile{}
	}
	if st.Sent == nil {
		st.Sent = map[string]*SentFile{}
	}
	if st.Open == nil {
		st.Open = map[string]*OpenUpload{}
	}
	return st, nil
}

// Save writes the state. Safe to call from more than one goroutine.
func (s *State) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeJSON(s.path, s, 0o600)
}

// update changes the state under the lock, then saves it.
func (s *State) update(f func()) error {
	s.mu.Lock()
	f()
	s.mu.Unlock()
	return s.Save()
}

// Lock is one run at a time for a sync. A running helper touches the lock file each 30 seconds;
// a lock file older than 2 minutes is from a run that stopped, and is taken over.
type Lock struct {
	path string
	stop chan struct{}
	done chan struct{}
}

func acquireLock(home, syncID string) (*Lock, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(home, "lock-"+syncID)
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.WriteString(strconv.Itoa(os.Getpid()))
			f.Close()
			l := &Lock{path: p, stop: make(chan struct{}), done: make(chan struct{})}
			go l.beat()
			return l, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) > 2*time.Minute {
			os.Remove(p)
			continue
		}
		return nil, errors.New("trai-sync is already running for this sync (maybe in another window). Wait for it to finish, or stop it with Ctrl+C")
	}
	return nil, errors.New("cannot take the lock file " + p)
}

func (l *Lock) beat() {
	defer close(l.done)
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case now := <-t.C:
			os.Chtimes(l.path, now, now)
		}
	}
}

func (l *Lock) Release() {
	close(l.stop)
	<-l.done
	os.Remove(l.path)
}
