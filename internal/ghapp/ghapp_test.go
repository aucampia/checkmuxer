package ghapp_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
)

func newPEM(t *testing.T) []byte {
	t.Helper()

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
}

func TestParseKeyFingerprintMatchesOpenSSL(t *testing.T) {
	t.Parallel()

	data := newPEM(t)

	key, err := ghapp.ParseKey(data, "")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("no openssl")
	}

	path := filepath.Join(t.TempDir(), "k.pem")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), "sh", "-c",
		`openssl rsa -in "$1" -pubout -outform DER 2>/dev/null | openssl sha256 -binary | openssl base64`, "sh", path)

	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}

	if want := "SHA256:" + strings.TrimSpace(string(out)); key.Fingerprint != want {
		t.Errorf("fingerprint = %s, want %s", key.Fingerprint, want)
	}
}

func TestParseKeyRefusesWhatIsntAKey(t *testing.T) {
	t.Parallel()

	if _, err := ghapp.ParseKey([]byte("nope"), "/x.pem"); err == nil || !strings.Contains(err.Error(), "/x.pem isn't a private key") {
		t.Errorf("err = %v", err)
	}

	if _, err := ghapp.ParseKey([]byte("nope"), ""); err == nil || !strings.Contains(err.Error(), "not a private key") {
		t.Errorf("err = %v", err)
	}
}

func TestKeyDescribe(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		key           ghapp.Key
		desc, onStdin string
	}{
		{ghapp.Key{}, "the new key", "(the new private key on stdin)"},
		{ghapp.Key{Fingerprint: "SHA256:a"}, "SHA256:a (in memory)", "(private key SHA256:a on stdin)"},
		{ghapp.Key{Fingerprint: "SHA256:a", Path: "/k"}, "SHA256:a (/k)", "(private key SHA256:a on stdin)"},
	} {
		if got := tt.key.Describe(); got != tt.desc {
			t.Errorf("Describe() = %q, want %q", got, tt.desc)
		}

		if got := tt.key.OnStdin(); got != tt.onStdin {
			t.Errorf("OnStdin() = %q, want %q", got, tt.onStdin)
		}
	}
}

func TestKeyFiles(t *testing.T) {
	t.Parallel()

	data := newPEM(t)
	path := ghapp.DefaultKeyFile(t.TempDir(), "github.com", "octo")

	if err := ghapp.WriteNewKeyFile(path, data); err != nil {
		t.Fatal(err)
	}

	if mode := perm(t, path); mode != 0o600 {
		t.Errorf("mode = %v", mode)
	}

	if err := ghapp.WriteNewKeyFile(path, []byte("other")); err == nil {
		t.Error("wrote over a key file")
	}

	first := parse(t, data)
	other := parse(t, newPEM(t))
	third := parse(t, newPEM(t))

	// Only the key it replaces, or the new key itself, is replaced.
	if err := ghapp.ReplaceKeyFile(path, other, third.Fingerprint); !isSlotTaken(err, first.Fingerprint) {
		t.Errorf("ReplaceKeyFile over another key = %v", err)
	}

	if err := ghapp.ReplaceKeyFile(path, other, first.Fingerprint); err != nil {
		t.Fatal(err)
	}

	if err := ghapp.ReplaceKeyFile(path, other, first.Fingerprint); err != nil {
		t.Errorf("ReplaceKeyFile again = %v", err)
	}

	key, err := ghapp.ReadKeyFile(path)
	if err != nil || !bytes.Equal(key.PEM, other.PEM) || string(key.Path) != path {
		t.Errorf("ghapp.ReadKeyFile = %+v, %v", key, err)
	}

	if err := ghapp.ReplaceKeyFile(path+".new", third, ""); err != nil {
		t.Errorf("ReplaceKeyFile with nothing there = %v", err)
	}

	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ghapp.ReplaceKeyFile(path, third, other.Fingerprint); !isSlotTaken(err, "") {
		t.Errorf("ReplaceKeyFile over what isn't a key = %v", err)
	}

	if got, err := os.ReadFile(path); err != nil || string(got) != "not a key" {
		t.Errorf("wrote over what isn't a key: %q, %v", got, err)
	}

	// Nor is a key with more around it, which a write would lose.
	for name, data := range moreThanAKey(first.PEM, other.PEM) {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}

		if err := ghapp.ReplaceKeyFile(path, third, first.Fingerprint); !isSlotTaken(err, "") {
			t.Errorf("ReplaceKeyFile over %s = %v", name, err)
		}

		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			t.Errorf("wrote over %s: %q, %v", name, got, err)
		}
	}

	// A key with only space around it is a key.
	if err := os.WriteFile(path, append(append([]byte("\n"), first.PEM...), "\n\n"...), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ghapp.ReplaceKeyFile(path, third, first.Fingerprint); err != nil {
		t.Errorf("ReplaceKeyFile over a key with space around it = %v", err)
	}

	// A link to nothing isn't a key either.
	link := path + ".link"
	if err := os.Symlink(path+".nowhere", link); err != nil {
		t.Fatal(err)
	}

	if err := ghapp.ReplaceKeyFile(link, third, ""); !isSlotTaken(err, "") {
		t.Errorf("ReplaceKeyFile over a link to nothing = %v", err)
	}

	if got, err := os.Readlink(link); err != nil || got != path+".nowhere" {
		t.Errorf("wrote over a link to nothing: %q, %v", got, err)
	}

	// Nor is a FIFO, which isn't read: with no writer, that would hang.
	fifo := path + ".fifo"
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ghapp.ReplaceKeyFile(fifo, third, ""); !isSlotTaken(err, "") {
		t.Errorf("ReplaceKeyFile over a FIFO = %v", err)
	}

	if info, err := os.Lstat(fifo); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("wrote over a FIFO: %v, %v", info, err)
	}

	if _, err := ghapp.ReadKeyFile(path + ".missing"); err == nil {
		t.Error("read a missing key file")
	}
}

// moreThanAKey is slots holding key with something else, which a write
// would lose.
func moreThanAKey(key, other []byte) map[string][]byte {
	return map[string][]byte{
		"a key and another":          append(append([]byte{}, key...), other...),
		"a key with text after it":   append(append([]byte{}, key...), "notes\n"...),
		"a key with text before it":  append([]byte("notes\n"), key...),
		"a key after a broken block": append([]byte("-----BEGIN NOTES-----\n!\n-----END NOTES-----\nnotes\n"), key...),
	}
}

func parse(t *testing.T, pem []byte) *ghapp.Key {
	t.Helper()

	key, err := ghapp.ParseKey(pem, "")
	if err != nil {
		t.Fatal(err)
	}

	return key
}

// isSlotTaken says whether err is a slot found holding the key found, or
// what isn't a key when found is empty.
func isSlotTaken(err error, found string) bool {
	taken, ok := errors.AsType[*ghapp.SlotTakenError](err)

	return ok && taken.Found == found
}

func TestKeyring(t *testing.T) {
	keyring.MockInit()

	kr := ghapp.Keyring{}
	account := ghapp.KeyringAccount("github.com", "octo")

	if err := kr.CheckSlot(account); err != nil {
		t.Fatal(err)
	}

	if _, err := kr.Get(account); err == nil {
		t.Error("got a key that isn't there")
	}

	key, err := ghapp.ParseKey(newPEM(t), "")
	if err != nil {
		t.Fatal(err)
	}

	if err := kr.Put(account, key, ""); err != nil {
		t.Fatal(err)
	}

	got, err := kr.Get(account)
	if err != nil || got.Fingerprint != key.Fingerprint {
		t.Errorf("Get = %+v, %v", got, err)
	}

	// A key there already is never written over by a new app's, or by a
	// key that doesn't replace it.
	if err := kr.CheckSlot(account); !isSlotTaken(err, key.Fingerprint) {
		t.Errorf("CheckSlot with a key there = %v", err)
	}

	other := parse(t, newPEM(t))

	if err := kr.Put(account, other, ""); !isSlotTaken(err, key.Fingerprint) {
		t.Errorf("Put over a key = %v", err)
	}

	if err := kr.Put(account, other, "SHA256:another"); !isSlotTaken(err, key.Fingerprint) {
		t.Errorf("Put over a key it doesn't replace = %v", err)
	}

	if err := kr.Put(account, other, key.Fingerprint); err != nil {
		t.Errorf("Put in place of the key = %v", err)
	}

	if got, err := kr.Get(account); err != nil || got.Fingerprint != other.Fingerprint {
		t.Errorf("Get after replacing = %+v, %v", got, err)
	}

	for name, data := range moreThanAKey(other.PEM, key.PEM) {
		if err := keyring.Set(ghapp.KeyringService, account, string(data)); err != nil {
			t.Fatal(err)
		}

		if err := kr.Put(account, key, other.Fingerprint); !isSlotTaken(err, "") {
			t.Errorf("Put over %s = %v", name, err)
		}

		if got, err := keyring.Get(ghapp.KeyringService, account); err != nil || got != string(data) {
			t.Errorf("wrote over %s: %q, %v", name, got, err)
		}
	}

	for range 2 {
		if err := kr.Delete(account); err != nil {
			t.Error(err)
		}
	}

	if err := keyring.Set(ghapp.KeyringService, account, "not a key"); err != nil {
		t.Fatal(err)
	}

	if _, err := kr.Get(account); err == nil {
		t.Error("got a key that isn't one")
	}

	if err := kr.Put(account, key, other.Fingerprint); !isSlotTaken(err, "") {
		t.Errorf("Put over what isn't a key = %v", err)
	}

	keyring.MockInitWithError(errors.New("no dbus"))

	if err := kr.CheckSlot(account); err == nil || !strings.Contains(err.Error(), "doesn't work") {
		t.Errorf("CheckSlot = %v", err)
	}

	if err := kr.Put(account, key, ""); err == nil {
		t.Error("Put worked without a keyring")
	}

	if err := kr.Delete(account); err == nil {
		t.Error("Delete worked without a keyring")
	}
}

func TestKeyWaitTakesTheDownload(t *testing.T) {
	t.Parallel()

	dir, into := t.TempDir(), t.TempDir()
	stale := filepath.Join(dir, "app.2026-01-01.private-key.pem")

	if err := os.WriteFile(stale, newPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	data := newPEM(t)

	go func() {
		time.Sleep(100 * time.Millisecond)

		if err := os.WriteFile(filepath.Join(dir, "other.2026-01-02.private-key.pem"), newPEM(t), 0o600); err != nil {
			t.Error(err)
		}

		if err := os.WriteFile(filepath.Join(dir, "app.2026-01-02.private-key.pem"), data, 0o644); err != nil { //nolint:gosec // As a browser writes it.
			t.Error(err)
		}
	}()

	key, err := ghapp.KeyWait{Dir: dir, Prefix: "app", Into: into}.Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(key.PEM, data) || filepath.Dir(string(key.Path)) != into {
		t.Errorf("key = %+v", key)
	}

	if mode := perm(t, string(key.Path)); mode != 0o600 {
		t.Errorf("mode = %v", mode)
	}

	if _, err := os.Stat(filepath.Join(dir, "app.2026-01-02.private-key.pem")); !os.IsNotExist(err) {
		t.Error("the download is still there")
	}

	if _, err := os.Stat(stale); err != nil {
		t.Error("took a key from before the wait")
	}
}

func TestKeyWaitTakesADownloadMadeBetweenBeginAndWait(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	waiting, err := ghapp.KeyWait{Dir: dir, Prefix: "app", Into: t.TempDir()}.Begin()
	if err != nil {
		t.Fatal(err)
	}

	// The browser downloads the key before the wait polls.
	if err := os.WriteFile(filepath.Join(dir, "app.2026-01-02.private-key.pem"), newPEM(t), 0o644); err != nil { //nolint:gosec // As a browser writes it.
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if _, err := waiting.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestKeyWaitTakesADownloadIntoADirectoryMadeAfterBegin(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "Downloads")

	waiting, err := ghapp.KeyWait{Dir: dir, Prefix: "app", Into: t.TempDir()}.Begin()
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "app.2026-01-02.private-key.pem"), newPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if _, err := waiting.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestKeyWaitFailsOnADownloadDirectoryItCantList(t *testing.T) {
	t.Parallel()

	// A file in place of the directory can't be listed, even by root.
	dir := filepath.Join(t.TempDir(), "Downloads")
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := (ghapp.KeyWait{Dir: dir, Prefix: "app", Into: t.TempDir()}).Begin(); err == nil {
		t.Fatal("Begin took an unlistable directory as empty")
	}
}

func TestKeyWaitKeepsAKeyKeptFromAnEarlierRun(t *testing.T) {
	t.Parallel()

	dir, into := t.TempDir(), t.TempDir()
	kept := filepath.Join(into, "app.2026-01-02.private-key.pem")

	if err := os.WriteFile(kept, newPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}

	waiting, err := ghapp.KeyWait{Dir: dir, Prefix: "app", Into: into}.Begin()
	if err != nil {
		t.Fatal(err)
	}

	data := newPEM(t)
	download := filepath.Join(dir, "app.2026-01-02.private-key.pem")

	if err := os.WriteFile(download, data, 0o644); err != nil { //nolint:gosec // As a browser writes it.
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	key, err := waiting.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if string(key.Path) == kept || !bytes.Equal(key.PEM, data) || filepath.Dir(string(key.Path)) != into {
		t.Errorf("key = %+v", key)
	}

	if _, err := os.Stat(download); !os.IsNotExist(err) {
		t.Error("the download is still there")
	}
}

func TestKeyWaitTakesATypedPath(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "typed.pem")
	if err := os.WriteFile(path, newPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}

	key, err := ghapp.KeyWait{Dir: t.TempDir(), Typed: strings.NewReader(path + "\n"), Into: t.TempDir()}.Wait(t.Context())
	if err != nil || string(key.Path) != path {
		t.Fatalf("key = %+v, %v", key, err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Error("moved a key given by path")
	}

	if _, err := (ghapp.KeyWait{Dir: t.TempDir(), Typed: strings.NewReader("\n")}).Wait(t.Context()); err == nil {
		t.Error("took an empty path")
	}
}

func TestKeyWaitStopsWithItsContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := (ghapp.KeyWait{Dir: t.TempDir()}).Wait(ctx); err == nil {
		t.Error("no error")
	}
}

func TestDownloadDir(t *testing.T) {
	t.Parallel()

	env := map[string]string{"HOME": "/home/u"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }

	if got := ghapp.DownloadDir(lookup); got != "/home/u/Downloads" {
		t.Errorf("ghapp.DownloadDir = %s", got)
	}

	env["XDG_DOWNLOAD_DIR"] = "/dl"
	if got := ghapp.DownloadDir(lookup); got != "/dl" {
		t.Errorf("ghapp.DownloadDir = %s", got)
	}
}

func TestOpenBrowserSplitsBROWSERAsAShellDoes(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		`echo`:                        "https://x",
		`  echo -n "Google Chrome"  `: "Google Chrome https://x",
		`echo 'a b' c\ d "e\"f"`:      `a b c d e"f https://x`,
		`printf '%s|' ''`:             "|https://x|",
	} {
		var out bytes.Buffer
		if err := ghapp.OpenBrowser(t.Context(), in, "https://x", &out, &out); err != nil || strings.TrimSpace(out.String()) != want {
			t.Errorf("BROWSER=%q printed %q, %v, want %q", in, out.String(), err, want)
		}
	}

	for _, in := range []string{`x 'a`, `x \`} {
		if err := ghapp.OpenBrowser(t.Context(), in, "https://x", io.Discard, io.Discard); err == nil {
			t.Errorf("BROWSER=%q ran", in)
		}
	}
}

func TestOpenBrowserRunsBROWSER(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := ghapp.OpenBrowser(t.Context(), "echo 'a b'", "https://x", &out, &out); err != nil {
		t.Fatal(err)
	}

	if out.String() != "a b https://x\n" {
		t.Errorf("out = %q", out.String())
	}

	if err := ghapp.OpenBrowser(t.Context(), "x 'a", "https://x", &out, &out); err == nil {
		t.Error("ran an unfinished BROWSER")
	}
}

func TestRecordLocking(t *testing.T) {
	t.Parallel()

	path := ghapp.RecordPath(t.TempDir())

	f, err := ghapp.ReadRecord(path)
	if err != nil || len(f.Record.Apps) != 0 {
		t.Fatalf("ghapp.ReadRecord = %+v, %v", f, err)
	}

	locked, err := ghapp.LockRecord(t.Context(), path, nil)
	if err != nil {
		t.Fatal(err)
	}

	locked.Record.Apps = append(locked.Record.Apps, &ghapp.App{ServerURL: "https://github.com", Owner: "Octo", ID: 1})
	if err := locked.Save(); err != nil {
		t.Fatal(err)
	}

	waited := make(chan struct{})
	done := make(chan *ghapp.LockedRecord)

	go func() {
		second, err := ghapp.LockRecord(t.Context(), path, func() { close(waited) })
		if err != nil {
			t.Error(err)
		}

		done <- second
	}()

	<-waited

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := ghapp.LockRecord(ctx, path, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("ghapp.LockRecord with its context ended = %v", err)
	}

	if err := locked.Close(); err != nil {
		t.Fatal(err)
	}

	if err := locked.Save(); err == nil {
		t.Error("saved after the lock was released")
	}

	second := <-done
	defer second.Close()

	if second.Record.Find("https://github.com", "octo") == nil {
		t.Errorf("record = %+v", second.Record)
	}

	if mode := perm(t, path); mode != 0o600 {
		t.Errorf("mode = %v", mode)
	}

	if err := os.WriteFile(path, []byte("apps: {"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := ghapp.ReadRecord(path); err == nil {
		t.Error("read a broken record")
	}
}

func TestOpenBrowserFromSeveralGoroutinesAtOnce(t *testing.T) {
	// No browser to find, so each call fails at once, after setting up
	// cli/browser's output.
	t.Setenv("PATH", t.TempDir())

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := ghapp.OpenBrowser(t.Context(), "", "https://example.com/", io.Discard, io.Discard); err == nil {
				t.Error("OpenBrowser found a browser on an empty PATH")
			}
		})
	}

	wg.Wait()
}

func TestAppClientFailsOnAnAnswerCutShort(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// The connection closes before any of the body arrives.
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	key, err := ghapp.ParseKey(newPEM(t), "")
	if err != nil {
		t.Fatal(err)
	}

	c := &ghapp.AppClient{APIURL: srv.URL, Issuer: "Iv23test", Key: key}

	if inst, _, err := c.Installation(t.Context(), "octo", "tools"); err == nil {
		t.Errorf("Installation = %+v, with no error", inst)
	}
}

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	return info.Mode().Perm()
}

func TestAppClientRefusesEveryCallAfterARateLimit(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)

		w.Header().Set("X-Ratelimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)

	key, err := ghapp.ParseKey(newPEM(t), "")
	if err != nil {
		t.Fatal(err)
	}

	ctx, limits := github.NewRateLimits(t.Context())
	c := &ghapp.AppClient{APIURL: srv.URL, Issuer: "Iv23test", Key: key, Limits: limits}

	_, first := c.GetApp(ctx)
	if _, ok := errors.AsType[*github.RateLimitError](first); !ok {
		t.Fatalf("GetApp = %v, want a rate limit", first)
	}

	if !errors.Is(limits.Err(), first) || !errors.Is(context.Cause(ctx), first) {
		t.Errorf("kept %v, cancelled with %v; want %v", limits.Err(), context.Cause(ctx), first)
	}

	// The next call is refused with the first rate limit, without being made.
	if _, _, err := c.Installation(ctx, "octo", "tools"); !errors.Is(err, first) {
		t.Errorf("Installation = %v, want %v", err, first)
	}

	if n := calls.Load(); n != 1 {
		t.Errorf("GitHub got %d calls, want 1", n)
	}
}

func TestAppClientKeepsARateLimitWhoseAnswerBreaksOff(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		header map[string]string
		body   string
	}{
		{name: "said by the headers", header: map[string]string{"X-Ratelimit-Remaining": "0"}},
		{name: "said by the part of the body that came", body: `{"message": "You have exceeded a secondary rate limit`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				// The connection closes before the whole body arrives.
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}

				w.Header().Set("Content-Length", "1000")
				w.WriteHeader(http.StatusForbidden)
				if _, err := io.WriteString(w, tt.body); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(srv.Close)

			key, err := ghapp.ParseKey(newPEM(t), "")
			if err != nil {
				t.Fatal(err)
			}

			_, limits := github.NewRateLimits(t.Context())
			c := &ghapp.AppClient{APIURL: srv.URL, Issuer: "Iv23test", Key: key, Limits: limits}

			_, err = c.GetApp(t.Context())
			if _, ok := errors.AsType[*github.RateLimitError](err); !ok {
				t.Errorf("GetApp = %v, want a rate limit", err)
			}

			if limits.Err() == nil {
				t.Error("the rate limit isn't kept")
			}
		})
	}
}
