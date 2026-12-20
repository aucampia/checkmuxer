package ghapp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
	"github.com/aucampia/checkmuxer/internal/lockfile"
)

// The key stores, as the App record's key_store gives them.
const (
	StoreNone    = "none"
	StoreOrg     = "org"
	StoreFile    = "file"
	StoreKeyring = "keyring"
)

// The owner types, as the App record's owner_type gives them.
const (
	OwnerUser         = "user"
	OwnerOrganization = "organization"
)

// Record is the App record, apps.yaml.
type Record struct {
	Apps []*App `yaml:"apps"`
}

// App is one app in the record.
type App struct {
	ServerURL string  `yaml:"server_url"`
	Owner     string  `yaml:"owner"`
	OwnerType string  `yaml:"owner_type"`
	ID        int64   `yaml:"id"`
	Slug      string  `yaml:"slug"`
	ClientID  string  `yaml:"client_id"`
	KeyStore  string  `yaml:"key_store"`
	KeyFile   KeyPath `yaml:"key_file,omitempty"`
	// Unfinished is the key store create was putting the key in when it
	// stopped, with the key left in KeyFile, until create run again puts it
	// there.
	Unfinished string      `yaml:"unfinished,omitempty"`
	Keys       []*KeyEntry `yaml:"keys"`
}

// KeyEntry is one of an app's keys.
type KeyEntry struct {
	Fingerprint string   `yaml:"fingerprint"`
	Stored      bool     `yaml:"stored,omitempty"`
	Orphaned    bool     `yaml:"orphaned,omitempty"`
	Holders     []string `yaml:"holders"`
}

// Find returns the app of owner on serverURL, or nil.
func (r *Record) Find(serverURL, owner string) *App {
	for _, a := range r.Apps {
		if a.ServerURL == serverURL && strings.EqualFold(a.Owner, owner) {
			return a
		}
	}

	return nil
}

// OnServer lists the apps on serverURL.
func (r *Record) OnServer(serverURL string) []*App {
	var out []*App

	for _, a := range r.Apps {
		if a.ServerURL == serverURL {
			out = append(out, a)
		}
	}

	return out
}

// Remove drops app from the record.
func (r *Record) Remove(app *App) {
	r.Apps = slices.DeleteFunc(r.Apps, func(a *App) bool { return a == app })
}

// Key returns the entry for fingerprint, or nil.
func (a *App) Key(fingerprint string) *KeyEntry {
	for _, k := range a.Keys {
		if k.Fingerprint == fingerprint {
			return k
		}
	}

	return nil
}

// StoredKey returns the entry of the key in the key store, or nil.
func (a *App) StoredKey() *KeyEntry {
	for _, k := range a.Keys {
		if k.Stored {
			return k
		}
	}

	return nil
}

// EnsureKey returns the entry for fingerprint, adding it when it is new.
func (a *App) EnsureKey(fingerprint string) *KeyEntry {
	if k := a.Key(fingerprint); k != nil {
		return k
	}

	k := &KeyEntry{Fingerprint: fingerprint, Holders: []string{}}
	a.Keys = append(a.Keys, k)

	return k
}

// DropKey removes the entry for fingerprint.
func (a *App) DropKey(fingerprint string) {
	a.Keys = slices.DeleteFunc(a.Keys, func(k *KeyEntry) bool { return k.Fingerprint == fingerprint })
}

// AddHolder records holder as holding fingerprint, and takes it off every
// other key, since a holder holds one key.
func (a *App) AddHolder(fingerprint, holder string) {
	a.RemoveHolder(holder)

	k := a.EnsureKey(fingerprint)
	k.Holders = append(k.Holders, holder)
	k.Orphaned = false
}

// RemoveHolder takes holder off every key.
func (a *App) RemoveHolder(holder string) {
	for _, k := range a.Keys {
		k.Holders = slices.DeleteFunc(k.Holders, func(h string) bool { return strings.EqualFold(h, holder) })
	}
}

// RecordSnapshot is the App record read without its lock, for a command
// that doesn't write it. It has no Save: what a command writes is decided
// from a LockedRecord.
type RecordSnapshot struct {
	Path   string
	Record Record
}

// LockedRecord is the App record read under its lock, held until Close, so
// what a command decides from it is still so when it saves it.
type LockedRecord struct {
	Path   string
	Record Record
	lock   *os.File
}

// RecordPath is apps.yaml in dataDir, $XDG_DATA_HOME/checkmuxer.
func RecordPath(dataDir string) string { return filepath.Join(dataDir, "apps.yaml") }

// ReadRecord reads the record at path without locking it. A record that
// isn't there is empty.
func ReadRecord(path string) (*RecordSnapshot, error) {
	f := &RecordSnapshot{Path: path}

	return f, readRecord(path, &f.Record)
}

// lockPoll is how often LockRecord tries the lock again while another
// command holds it.
const lockPoll = 200 * time.Millisecond

// LockRecord takes the record's lock, held until Close, then reads it.
// waiting is called when another command holds the lock; it then tries
// again until it gets it, or ctx ends.
func LockRecord(ctx context.Context, path string, waiting func()) (*LockedRecord, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	lock, err := lockfile.Open(path + ".lock")
	if err != nil {
		return nil, err
	}

	for first := true; ; first = false {
		err := lockfile.Flock(lock, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}

		if !errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errors.Join(&os.PathError{Op: "flock", Path: lock.Name(), Err: err}, lock.Close())
		}

		if first && waiting != nil {
			waiting()
		}

		select {
		case <-ctx.Done():
			return nil, errors.Join(fmt.Errorf("waiting for the App record's lock: %w", ctx.Err()), lock.Close())
		case <-time.After(lockPoll):
		}
	}

	f := &LockedRecord{Path: path, lock: lock}
	if err := readRecord(path, &f.Record); err != nil {
		return nil, errors.Join(err, f.Close())
	}

	return f, nil
}

// CheckWritable checks that Save can write the record, by making and
// removing a temporary file beside it, as Save does.
func (f *LockedRecord) CheckWritable() error {
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), "."+filepath.Base(f.Path)+".*")
	if err != nil {
		return err
	}

	return errors.Join(tmp.Close(), os.Remove(tmp.Name()))
}

// Close releases the lock.
func (f *LockedRecord) Close() error {
	if f.lock == nil {
		return nil
	}

	err := f.lock.Close()
	f.lock = nil

	return err
}

// Save writes the record, mode 0600, to a temporary file renamed into
// place. It refuses once the lock is released.
func (f *LockedRecord) Save() error {
	if f.lock == nil {
		return errors.New("saving the App record after its lock was released")
	}

	data, err := yaml.Marshal(&f.Record)
	if err != nil {
		return err
	}

	return atomicfile.WriteFile(f.Path, data)
}

func readRecord(path string, rec *Record) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	if err := yaml.Unmarshal(data, rec); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}

	return nil
}
