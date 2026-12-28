package ghapp_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// bounded ends a wait that a regression would otherwise leave hanging.
func bounded(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)

	return ctx
}

func put(t *testing.T, path string, data []byte) string {
	t.Helper()

	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestOpenBrowserSplitsOnAnySpaceAndKeepsBackslashesInSingleQuotes(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := ghapp.OpenBrowser(t.Context(), "echo\t'a\\b'\nc", "https://x", &out, &out); err != nil {
		t.Fatal(err)
	}

	if want := "a\\b c https://x\n"; out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
}

func TestAppJWTIsDatedFromItsClock(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_000_000, 0)

	token, err := ghapp.AppJWT{Issuer: "Iv1.x", Key: parse(t, newPEM(t)), Now: func() time.Time { return now }}.Token(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token = %q", token)
	}

	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}

	var claims struct {
		Issuer  string `json:"iss"`
		Issued  int64  `json:"iat"`
		Expires int64  `json:"exp"`
	}
	if err := json.Unmarshal(data, &claims); err != nil {
		t.Fatal(err)
	}

	// Backdated a minute, and good for nine.
	if claims.Issuer != "Iv1.x" || claims.Issued != now.Unix()-60 || claims.Expires != now.Unix()+8*60 {
		t.Errorf("claims = %+v", claims)
	}
}

func TestSameFileOfPathsThatCantBeRead(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "k")
	there := ghapp.KeyPath(put(t, filepath.Join(t.TempDir(), "there"), nil))

	for _, tt := range []struct {
		p, q ghapp.KeyPath
		want bool
	}{
		{"", "", true},
		{"", there, false},
		{there, "", false},
		{ghapp.KeyPath(missing), ghapp.KeyPath(missing + "/./"), true},
		{there, ghapp.KeyPath(missing), false},
	} {
		if got := tt.p.SameFile(tt.q); got != tt.want {
			t.Errorf("SameFile(%q, %q) = %v", tt.p, tt.q, got)
		}
	}
}

func TestKeyFilesThatCantBeRead(t *testing.T) {
	t.Parallel()

	file := put(t, filepath.Join(t.TempDir(), "file"), nil)

	if err := ghapp.CheckKeyFile(filepath.Join(file, "k")); !errors.Is(err, unix.ENOTDIR) {
		t.Errorf("CheckKeyFile under a file = %v", err)
	}

	block := []byte("-----BEGIN NOTES-----\nYQ==\n-----END NOTES-----\n")
	if err := ghapp.CheckKeyFile(put(t, filepath.Join(t.TempDir(), "k"), block), "SHA256:a"); !isSlotTaken(err, "") {
		t.Errorf("CheckKeyFile of a block that isn't a key = %v", err)
	}

	_, err := ghapp.ReadKeyFile(file + ".missing")
	if !ghapp.IsKeyMissing(err) {
		t.Errorf("IsKeyMissing(%v) = false", err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 0 file")
	}

	locked := put(t, filepath.Join(t.TempDir(), "locked"), newPEM(t))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}

	if err := ghapp.CheckKeyFile(locked); !errors.Is(err, os.ErrPermission) || ghapp.IsKeyMissing(err) {
		t.Errorf("CheckKeyFile of a file that can't be read = %v", err)
	}
}

func begin(t *testing.T, w ghapp.KeyWait) *ghapp.KeyWaiting {
	t.Helper()

	waiting, err := w.Begin()
	if err != nil {
		t.Fatal(err)
	}

	return waiting
}

func TestKeyWaitLeavesWhatIsntItsDownload(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	put(t, filepath.Join(dir, "notes.txt"), nil)
	waiting := begin(t, ghapp.KeyWait{Dir: dir, Prefix: "app", Into: t.TempDir()})

	others := []string{
		put(t, filepath.Join(dir, "app.txt"), nil),
		put(t, filepath.Join(dir, "other.2026-01-02.private-key.pem"), newPEM(t)),
	}
	if err := os.Mkdir(filepath.Join(dir, "app.dir.private-key.pem"), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	if key, err := waiting.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Wait = %+v, %v", key, err)
	}

	for _, path := range others {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
}

func TestKeyWaitTakesADownloadWrittenOverAnOldOne(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := put(t, filepath.Join(dir, "app.2026-01-02.private-key.pem"), newPEM(t))

	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}

	waiting := begin(t, ghapp.KeyWait{Dir: dir, Into: t.TempDir()})
	data := newPEM(t)
	put(t, path, data)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if key, err := waiting.Wait(ctx); err != nil || !bytes.Equal(key.PEM, data) {
		t.Errorf("Wait = %+v, %v", key, err)
	}
}

func TestKeyWaitTypedPathWithoutANewline(t *testing.T) {
	t.Parallel()

	path := put(t, filepath.Join(t.TempDir(), "typed.pem"), newPEM(t))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	key, err := ghapp.KeyWait{Dir: t.TempDir(), Typed: strings.NewReader(path)}.Wait(ctx)
	if err != nil || string(key.Path) != path {
		t.Errorf("Wait = %+v, %v", key, err)
	}

	// A terminal that closes without a line gives no path: the wait goes on.
	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	if _, err := (ghapp.KeyWait{Dir: t.TempDir(), Typed: strings.NewReader("")}).Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Wait with a closed terminal = %v", err)
	}
}

func TestKeyWaitFailures(t *testing.T) {
	t.Parallel()

	const name = "app.2026-01-02.private-key.pem"

	notADir := put(t, filepath.Join(t.TempDir(), "file"), nil)

	if _, err := (ghapp.KeyWait{Dir: notADir}).Wait(bounded(t)); !errors.Is(err, unix.ENOTDIR) {
		t.Errorf("Wait without a directory to list = %v", err)
	}

	gone := filepath.Join(t.TempDir(), "Downloads")
	waiting := begin(t, ghapp.KeyWait{Dir: gone})
	put(t, gone, nil)

	if _, err := waiting.Wait(bounded(t)); !errors.Is(err, unix.ENOTDIR) {
		t.Errorf("Wait with the directory replaced by a file = %v", err)
	}

	for _, tt := range []struct {
		name string
		data []byte
		into string
		want string
	}{
		{"not a key", []byte("nope"), t.TempDir(), "isn't a private key"},
		{"nowhere to move it", newPEM(t), notADir, "not a directory"},
	} {
		dir := t.TempDir()
		waiting := begin(t, ghapp.KeyWait{Dir: dir, Into: tt.into})
		download := put(t, filepath.Join(dir, name), tt.data)

		key, err := waiting.Wait(bounded(t))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: Wait = %+v, %v", tt.name, key, err)
		}

		if got, err := os.ReadFile(download); err != nil || !bytes.Equal(got, tt.data) {
			t.Errorf("%s: the download is lost: %v", tt.name, err)
		}
	}
}

func TestKeyWaitGivesUpOnAHundredKeysOfOneName(t *testing.T) {
	t.Parallel()

	dir, into := t.TempDir(), t.TempDir()
	waiting := begin(t, ghapp.KeyWait{Dir: dir, Into: into})

	put(t, filepath.Join(into, "app.private-key.pem"), nil)

	for i := 2; i <= 100; i++ {
		put(t, filepath.Join(into, "app-"+strconv.Itoa(i)+".private-key.pem"), nil)
	}

	download := put(t, filepath.Join(dir, "app.private-key.pem"), newPEM(t))

	if _, err := waiting.Wait(bounded(t)); !errors.Is(err, os.ErrExist) {
		t.Errorf("Wait = %v", err)
	}

	if _, err := os.Stat(download); err != nil {
		t.Error(err)
	}
}

func TestKeyWaitSaysWhenTheDownloadStays(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root deletes from a read-only directory")
	}

	dir := t.TempDir()
	waiting := begin(t, ghapp.KeyWait{Dir: dir, Into: t.TempDir()})
	put(t, filepath.Join(dir, "app.private-key.pem"), newPEM(t))

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})

	if _, err := waiting.Wait(bounded(t)); err == nil || !strings.Contains(err.Error(), "deleting the download") {
		t.Errorf("Wait = %v", err)
	}
}

func TestRecordLookups(t *testing.T) {
	t.Parallel()

	const server = "https://github.com"

	rec := ghapp.Record{}
	if got := rec.OnServer(server); len(got) != 0 {
		t.Errorf("OnServer of no apps = %v", got)
	}

	mine := &ghapp.App{ServerURL: server, Owner: "octo"}
	rec.Apps = []*ghapp.App{{ServerURL: "https://ghe.example", Owner: "octo"}, {ServerURL: server, Owner: "other"}, mine}

	if got := rec.Find(server, "octo"); got != mine {
		t.Errorf("Find = %+v", got)
	}

	if got := rec.Find(server, "nobody"); got != nil {
		t.Errorf("Find of an owner without an app = %+v", got)
	}

	if got := rec.OnServer(server); len(got) != 2 || got[1] != mine {
		t.Errorf("OnServer = %+v", got)
	}

	if got := mine.StoredKey(); got != nil {
		t.Errorf("StoredKey without keys = %+v", got)
	}

	mine.Keys = []*ghapp.KeyEntry{{Fingerprint: "a"}, {Fingerprint: "b", Stored: true}}
	if got := mine.StoredKey(); got == nil || got.Fingerprint != "b" {
		t.Errorf("StoredKey = %+v", got)
	}
}

func TestRecordThatCantBeRead(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := put(t, filepath.Join(dir, "file"), nil)

	if _, err := ghapp.ReadRecord(dir); !errors.Is(err, unix.EISDIR) {
		t.Errorf("ReadRecord of a directory = %v", err)
	}

	if _, err := ghapp.LockRecord(bounded(t), filepath.Join(file, "apps.yaml"), nil); !errors.Is(err, unix.ENOTDIR) {
		t.Errorf("LockRecord under a file = %v", err)
	}

	path := ghapp.RecordPath(t.TempDir())
	if err := os.Mkdir(path+".lock", 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := ghapp.LockRecord(bounded(t), path, nil); !errors.Is(err, unix.EISDIR) {
		t.Errorf("LockRecord with a lock that can't be opened = %v", err)
	}

	broken := ghapp.RecordPath(t.TempDir())
	put(t, broken, []byte("apps: {"))

	// The lock is released, so the second attempt fails on the record too,
	// rather than waiting until its context ends.
	for range 2 {
		if _, err := ghapp.LockRecord(bounded(t), broken, nil); err == nil || !strings.Contains(err.Error(), "reading "+broken) {
			t.Errorf("LockRecord of a broken record = %v", err)
		}
	}
}

func TestRecordSaysOnceThatItIsWaiting(t *testing.T) {
	t.Parallel()

	path := ghapp.RecordPath(t.TempDir())

	held, err := ghapp.LockRecord(bounded(t), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	// Long enough to try the lock several times over.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	waits := 0
	if _, err := ghapp.LockRecord(ctx, path, func() { waits++ }); !errors.Is(err, context.DeadlineExceeded) || waits != 1 {
		t.Errorf("LockRecord = %v after saying %d times that it waits", err, waits)
	}
}

func TestRecordClosesOnce(t *testing.T) {
	t.Parallel()

	locked, err := ghapp.LockRecord(bounded(t), ghapp.RecordPath(t.TempDir()), nil)
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := locked.Close(); err != nil {
			t.Error(err)
		}
	}
}
