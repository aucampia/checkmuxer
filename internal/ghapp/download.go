package ghapp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const downloadPoll = 500 * time.Millisecond

// DownloadDir is where the browser saves the key GitHub generates:
// XDG_DOWNLOAD_DIR, or ~/Downloads.
func DownloadDir(lookup func(string) (string, bool)) string {
	if dir, _ := lookup("XDG_DOWNLOAD_DIR"); dir != "" {
		return dir
	}

	home, _ := lookup("HOME")

	return filepath.Join(home, "Downloads")
}

// KeyWait waits for a key GitHub generates.
type KeyWait struct {
	// Dir is the download directory.
	Dir string
	// Prefix, when set, is the slug the download's name starts with, as in
	// SLUG.YYYY-MM-DD.private-key.pem; otherwise any *.private-key.pem new
	// since the wait began is taken.
	Prefix string
	// Typed, when set, is the terminal, where the operator can give the
	// key's path instead.
	Typed io.Reader
	// Into is the private directory the download is moved to as soon as it
	// appears, since the browser writes it readable by everyone.
	Into string
}

// KeyWaiting is a wait for the key, begun with the downloads there before
// it.
type KeyWaiting struct {
	w      KeyWait
	before map[string]time.Time
}

// Begin notes the downloads there already. Call it before opening the
// browser, so a key downloaded as soon as the page opens still counts as
// new. A directory that doesn't exist yet has none; one that can't be read
// is an error, since every key already in it would count as new.
func (w KeyWait) Begin() (*KeyWaiting, error) {
	before, err := w.existing()
	if err != nil {
		return nil, err
	}

	return &KeyWaiting{w: w, before: before}, nil
}

// Wait is Begin, then Wait.
func (w KeyWait) Wait(ctx context.Context) (*Key, error) {
	waiting, err := w.Begin()
	if err != nil {
		return nil, err
	}

	return waiting.Wait(ctx)
}

// Wait waits for the key until ctx ends, and returns it moved into Into,
// mode 0600.
func (k *KeyWaiting) Wait(ctx context.Context) (*Key, error) {
	w, before := k.w, k.before

	typed := make(chan string, 1)
	if w.Typed != nil {
		go func() {
			line, err := bufio.NewReader(w.Typed).ReadString('\n')
			if err == nil || line != "" {
				typed <- strings.TrimSpace(line)
			}
		}()
	}

	tick := time.NewTicker(downloadPoll)
	defer tick.Stop()

	for {
		path, err := w.appeared(before)
		if err != nil {
			return nil, err
		}

		if path != "" {
			return w.take(path)
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for the private key in %s: %w", w.Dir, ctx.Err())
		case path := <-typed:
			if path == "" {
				return nil, errors.New("no path given for the private key")
			}

			return ReadKeyFile(path)
		case <-tick.C:
		}
	}
}

func (w KeyWait) matches(name string) bool {
	return strings.HasSuffix(name, ".private-key.pem") && (w.Prefix == "" || strings.HasPrefix(name, w.Prefix+"."))
}

func (w KeyWait) existing() (map[string]time.Time, error) {
	seen := map[string]time.Time{}

	entries, err := w.downloads()
	for _, e := range entries {
		if info, err := e.Info(); err == nil && w.matches(e.Name()) {
			seen[e.Name()] = info.ModTime()
		}
	}

	return seen, err
}

// downloads lists the download directory, which has nothing in it while it
// doesn't exist.
func (w KeyWait) downloads() ([]os.DirEntry, error) {
	entries, err := os.ReadDir(w.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("listing the downloads: %w", err)
	}

	return entries, nil
}

func (w KeyWait) appeared(before map[string]time.Time) (string, error) {
	entries, err := w.downloads()
	if err != nil {
		return "", err
	}

	for _, e := range entries {
		if !e.Type().IsRegular() || !w.matches(e.Name()) {
			continue
		}

		info, err := e.Info()
		if err != nil {
			continue
		}

		if old, ok := before[e.Name()]; !ok || info.ModTime().After(old) {
			return filepath.Join(w.Dir, e.Name()), nil
		}
	}

	return "", nil
}

// writeInto writes pem into Into as name, or, when a key kept from an
// earlier run has that name, as name with -2, -3 and so on before its
// .private-key.pem.
func (w KeyWait) writeInto(name string, pem []byte) (string, error) {
	base := strings.TrimSuffix(name, ".private-key.pem")

	for i := 1; ; i++ {
		dst := filepath.Join(w.Into, name)
		if i > 1 {
			dst = filepath.Join(w.Into, fmt.Sprintf("%s-%d.private-key.pem", base, i))
		}

		err := WriteNewKeyFile(dst, pem)
		if err == nil || !errors.Is(err, os.ErrExist) || i >= 100 {
			return dst, err
		}
	}
}

// take reads the key at path, writes it into Into mode 0600, and deletes
// path.
func (w KeyWait) take(path string) (*Key, error) {
	key, err := ReadKeyFile(path)
	if err != nil {
		return nil, err
	}

	dst, err := w.writeInto(filepath.Base(path), key.PEM)
	if err != nil {
		return nil, err
	}

	if err := os.Remove(path); err != nil {
		return nil, fmt.Errorf("deleting the download %s: %w", path, err)
	}

	key.Path = KeyPath(dst)

	return key, nil
}
