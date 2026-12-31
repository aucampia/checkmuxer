package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

func (s *appSession) keyringAccount(app *ghapp.App) string {
	return ghapp.KeyringAccount(s.host, app.Owner)
}

func (s *appSession) defaultKeyFile(owner string) string {
	return ghapp.DefaultKeyFile(s.dataDir, s.host, owner)
}

// keysDir is the private directory downloaded keys are moved into.
func (s *appSession) keysDir() string {
	return filepath.Join(s.dataDir, "keys", s.host)
}

// errNoStoredKey is storedKey's for a key store that keeps no key on this
// computer.
var errNoStoredKey = errors.New("the App record keeps no key on this computer")

// storedKey reads the key in the app's store, file or keyring.
func (s *appSession) storedKey(app *ghapp.App) (*ghapp.Key, error) {
	switch app.KeyStore {
	case ghapp.StoreFile:
		key, err := ghapp.ReadKeyFile(string(app.KeyFile))
		if err != nil {
			return nil, err
		}

		s.trace("Read the stored key " + key.Describe() + ".")

		return key, nil
	case ghapp.StoreKeyring:
		key, err := s.keyringGet(s.keyringAccount(app))
		if err != nil {
			return nil, err
		}

		s.trace("Read the stored key " + key.Fingerprint + " from the system keyring.")

		return key, nil
	}

	return nil, errNoStoredKey
}

// acceptedStoredKey is storedKey, checked with GET /app to be the app's and
// its owner's, as B10 says.
func (s *appSession) acceptedStoredKey(app *ghapp.App) (*ghapp.Key, error) {
	key, err := s.storedKey(app)
	if err != nil {
		return nil, err
	}

	if err := s.verifyInstallKey(app, key); err != nil {
		if s.appGone || errors.Is(err, errKeyUnchecked) {
			return nil, err
		}

		return nil, fmt.Errorf("the stored key, which would go in %s's secret, doesn't work as the app: %w", app.Owner, err)
	}

	return key, nil
}

// warnUnreadKey warns that the stored key couldn't be read, and what follows,
// but for a stopped wait, after which the command fails.
func (s *appSession) warnUnreadKey(err error) {
	if errors.Is(err, errSecondInterrupt) {
		s.warnf("can't read the stored key: %v", err)

		return
	}

	s.warnf("can't read the stored key, so the steps that need it are done in the browser: %v", err)
}

// keyAtHand is the stored key that signs as app: absent with no stored key
// or with the app gone, and unknown when it can't be read or checked, which
// it warns of rather than failing, since the key only saves browser steps.
// goesOn says the caller carries on after an interrupt, so it warns then too.
func (s *appSession) keyAtHand(app *ghapp.App, goesOn bool) reading[*ghapp.Key] {
	key, err := s.storedKey(app)

	switch {
	case errors.Is(err, errNoStoredKey):
		return missing[*ghapp.Key]()
	case err != nil:
		s.warnUnreadKey(err)

		return unread[*ghapp.Key](err)
	}

	if err := s.verifyKey(app, key); err != nil {
		// A rate limit or an interrupt stops the command, which says so itself.
		if s.limits.Err() != nil || !goesOn && s.ctx.Err() != nil {
			return unread[*ghapp.Key](err)
		}

		// The caller says the app is gone.
		if errors.Is(err, ghapp.ErrAppGone) {
			s.appGone = true

			return missing[*ghapp.Key]()
		}

		s.warnf("can't use the stored key, so the steps that need it are done in the browser: %v", err)

		return unread[*ghapp.Key](err)
	}

	return found(key)
}

// issuer is what signs as app: its client id, or its id.
func issuer(app *ghapp.App) string {
	if app.ClientID != "" {
		return app.ClientID
	}

	return strconv.FormatInt(app.ID, 10)
}

// deleteKeyFile deletes a key file only the secret it went into is to
// hold, as B4 says.
func (s *appSession) deleteKeyFile(key *ghapp.Key) error {
	desc := "delete the key file " + key.Describe()
	if key.Fingerprint == "" {
		desc = "delete the new key's file"
	}

	return s.removeFile(desc+", which only the secret is to hold", string(key.Path))
}
