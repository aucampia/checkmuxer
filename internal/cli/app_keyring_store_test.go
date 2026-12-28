package cli

import (
	"bytes"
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
