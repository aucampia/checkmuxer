package cli

import (
	"context"
	"io"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// The spec tests have no working keyring, so this is checked here.
func TestAnInterruptKeepsAKeyInTheKeyringAlone(t *testing.T) {
	keyring.MockInit()

	s, key := signingSession(t.Context(), t, "")
	s.env = &Env{Stdout: io.Discard, Stderr: io.Discard}
	s.apply = true
	s.dataDir = t.TempDir()

	rec, err := s.lockRecord()
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		if err := rec.Close(); err != nil {
			t.Error(err)
		}
	}()

	ctx, interrupt := context.WithCancel(s.ctx)
	interrupt()
	s.ctx = ctx
	s.plan(registrationSteps...)

	app := &ghapp.App{ServerURL: "https://github.com", Owner: "someone", Slug: "app", ID: 1, ClientID: "client", KeyStore: ghapp.StoreKeyring}

	if err := s.storeKey(&registration{store: ghapp.StoreKeyring, owner: app.Owner}, app, key, rec); err != nil {
		t.Fatal(err)
	}

	if app.Unfinished != "" || app.KeyStore != ghapp.StoreKeyring || app.KeyFile != "" || len(rec.Record.Apps) != 1 {
		t.Errorf("app = %+v", app)
	}

	if _, err := keyring.Get(ghapp.KeyringService, ghapp.KeyringAccount(s.host, app.Owner)); err != nil {
		t.Errorf("the key isn't in the keyring: %v", err)
	}
}
