package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// keyringSession is a session that changes things, with its output in the
// returned buffer. The spec tests have no working keyring, so these check
// store keyring here, against a mock one.
func keyringSession(t *testing.T) (*appSession, *ghapp.Key, *bytes.Buffer) {
	t.Helper()

	s, key := signingSession(t.Context(), t, "")

	out := &bytes.Buffer{}
	s.env = &Env{Stdout: out, Stderr: io.Discard}
	s.echo = echoer{w: out, paint: func(v string) string { return v }}
	s.apply = true
	s.dataDir = t.TempDir()

	return s, key, out
}

func TestKeyStoreKeyring(t *testing.T) {
	keyring.MockInit()

	s, key, out := keyringSession(t)
	app := &ghapp.App{Owner: "someone", Slug: "app", KeyStore: ghapp.StoreKeyring}
	reg := &registration{store: ghapp.StoreKeyring, owner: app.Owner, name: app.Slug}

	if err := s.checkStore(reg, "", false); err != nil {
		t.Fatalf("an empty keyring: %v", err)
	}

	s.apply = false

	if err := s.describeRegistration(reg); err != nil {
		t.Fatal(err)
	}

	if want := "put the key in the system keyring as " + ghapp.KeyringService; !strings.Contains(out.String(), want) {
		t.Errorf("dry run = %s", out)
	}

	if got, err := s.storedKey(app); err == nil {
		t.Errorf("read %v from an empty keyring", got)
	}

	s.apply = true

	if err := s.putInStore(reg, app, key); err != nil {
		t.Fatal(err)
	}

	if got, err := s.storedKey(app); err != nil || got.Fingerprint != key.Fingerprint {
		t.Errorf("stored key = %v, %v", got, err)
	}

	// Another app's key is never written over.
	_, other := signingSession(t.Context(), t, "")

	err := s.putInStore(reg, app, other)
	if err == nil || !strings.Contains(err.Error(), "which a new app's key would write over") {
		t.Errorf("writing over a key: %v", err)
	}

	if got, err := s.storedKey(app); err != nil || got.Fingerprint != key.Fingerprint {
		t.Errorf("the stored key after that = %v, %v", got, err)
	}

	if err := s.checkStore(reg, "", false); err == nil || !strings.Contains(err.Error(), "pick another key store") {
		t.Errorf("checking a taken slot: %v", err)
	}

	if err := s.deleteStoredKey(app); err != nil {
		t.Fatal(err)
	}

	if got, err := s.storedKey(app); err == nil {
		t.Errorf("still read %v", got)
	}
}

func TestKeyStoreKeyringThatFails(t *testing.T) {
	broken := errors.New("the keyring is locked")
	keyring.MockInitWithError(broken)
	t.Cleanup(keyring.MockInit)

	s, key, _ := keyringSession(t)
	app := &ghapp.App{Owner: "someone", Slug: "app", KeyStore: ghapp.StoreKeyring}

	err := s.putInStore(&registration{store: ghapp.StoreKeyring, owner: app.Owner}, app, key)
	if !errors.Is(err, broken) {
		t.Errorf("error = %v", err)
	}

	if k := app.Key(key.Fingerprint); k != nil && k.Stored {
		t.Error("recorded the key as stored")
	}
}

// Once a second interrupt stopped a wait for the keyring, a new key goes to a
// file instead, so it isn't lost.
func TestStoreKeyWritesTheKeyAfterAKeyringWaitWasStopped(t *testing.T) {
	keyring.MockInit()

	s, key, _ := keyringSession(t)
	s.env.Lookup = func(string) (string, bool) { return "", false }

	abandoned := make(chan struct{})
	close(abandoned)
	s.abandoned = abandoned

	app := &ghapp.App{Owner: "someone", Slug: "app", KeyStore: ghapp.StoreKeyring}

	rec, err := s.lockRecord()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := rec.Close(); err != nil {
			t.Error(err)
		}
	})

	s.plan(registrationSteps...)

	err = s.storeKey(&registration{store: ghapp.StoreKeyring, owner: app.Owner}, app, key, rec)
	if err == nil || !strings.Contains(err.Error(), "didn't ask the system keyring after a second interrupt") {
		t.Errorf("err = %v", err)
	}

	if got, err := ghapp.ReadKeyFile(s.defaultKeyFile(app.Owner)); err != nil || got.Fingerprint != key.Fingerprint {
		t.Errorf("the key file = %v, %v", got, err)
	}

	if app.KeyStore != ghapp.StoreFile || app.Unfinished != ghapp.StoreKeyring {
		t.Errorf("app = %+v", app)
	}
}

// A step that goes on past an interrupted read, as keyAtHand's callers do,
// still says where to go, but opens no browser there.
func TestOpenPageAfterAnInterruptOpensNoBrowser(t *testing.T) {
	s, _, out := keyringSession(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.ctx, s.browse = ctx, true

	s.openPage("the page", "act", "https://github.example/page")

	if got := out.String(); !strings.Contains(got, "go to the page: https://github.example/page") || strings.Contains(got, "Opening") {
		t.Errorf("out = %s", got)
	}
}

// After a hangup, which counts for neither interrupt, it takes two more.
func TestWaitForTheKeyringAfterAHangupAsksForTwoInterrupts(t *testing.T) {
	stderr := make(written, 8)
	interrupted, abandoned := make(chan struct{}), make(chan struct{})
	close(interrupted)

	s := &appSession{env: &Env{Stderr: stderr}, interrupted: interrupted, abandoned: abandoned, hungUp: true}
	release := make(chan struct{})

	t.Cleanup(func() { close(release) })

	go func() {
		if got := <-stderr; !strings.Contains(got, "Interrupt twice to stop waiting") {
			t.Errorf("the warning = %q", got)
		}

		close(abandoned)
	}()

	_, err := waitLocal(s, "the system keyring", func() (bool, error) {
		<-release

		return true, nil
	})
	if !errors.Is(err, errSecondInterrupt) {
		t.Errorf("err = %v", err)
	}
}

// A command that goes on past a wait a second interrupt ended, as keyAtHand's
// callers do, still fails.
func TestACommandThatGoesOnAfterAStoppedWaitFails(t *testing.T) {
	abandoned := make(chan struct{})
	close(abandoned)
	s := &appSession{abandoned: abandoned}

	if _, err := s.keyringGet("account"); !errors.Is(err, errSecondInterrupt) {
		t.Fatalf("err = %v", err)
	}

	if err := s.withGivenUp(nil); !errors.Is(err, errSecondInterrupt) {
		t.Errorf("err = %v", err)
	}
}

// A keyring that isn't asked isn't reported as changed.
func TestAKeyringChangeThatIsNotAskedForIsNotCounted(t *testing.T) {
	s, key, out := keyringSession(t)
	abandoned := make(chan struct{})
	close(abandoned)
	s.abandoned = abandoned

	if err := s.keyringPut("put the key", "account", key, ""); !errors.Is(err, errSecondInterrupt) {
		t.Errorf("err = %v", err)
	}

	if s.changes != 0 || out.Len() != 0 {
		t.Errorf("changes = %d, out = %s", s.changes, out)
	}
}

func TestAStoppedKeyReadPromisesNoBrowserSteps(t *testing.T) {
	stderr := &bytes.Buffer{}
	s := &appSession{env: &Env{Stderr: stderr}}

	s.warnUnreadKey(errSecondInterrupt)

	if got := stderr.String(); strings.Contains(got, "browser") {
		t.Errorf("stderr = %s", got)
	}
}

// go-github gives a cancelled context's error in place of the token source's.
func TestAStoppedWaitForGHsTokenIsNamed(t *testing.T) {
	abandoned := make(chan struct{})
	close(abandoned)
	s := &appSession{abandoned: abandoned}

	if _, err := s.waitForGHToken(func() ([]byte, error) { return nil, nil }); err == nil {
		t.Fatal("gh was asked")
	}

	err := s.withGivenUp(context.Canceled)
	if !errors.Is(err, errSecondInterrupt) || !strings.Contains(err.Error(), "gh auth token") {
		t.Errorf("err = %v", err)
	}
}
