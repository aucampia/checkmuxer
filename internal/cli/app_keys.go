package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

func asRateLimit(err error) (*ghapp.RateLimitError, bool) {
	var rl *ghapp.RateLimitError

	ok := errors.As(err, &rl)

	return rl, ok
}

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

// storedKey reads the key in the app's store, file or keyring; nil for
// stores that keep none on this computer.
func (s *appSession) storedKey(app *ghapp.App) (*ghapp.Key, error) {
	switch app.KeyStore {
	case ghapp.StoreFile:
		key, err := ghapp.ReadKeyFile(app.KeyFile)
		if err != nil {
			return nil, err
		}

		s.trace("Read the stored key " + key.Describe() + ".")

		return key, nil
	case ghapp.StoreKeyring:
		key, err := ghapp.Keyring{}.Get(s.keyringAccount(app))
		if err != nil {
			return nil, err
		}

		s.trace("Read the stored key " + key.Fingerprint + " from the system keyring.")

		return key, nil
	}

	return nil, nil
}

// keyAtHand reads the stored key, warning rather than failing when it
// can't, since the key only saves browser steps.
func (s *appSession) keyAtHand(app *ghapp.App) *ghapp.Key {
	key, err := s.storedKey(app)
	if err != nil {
		s.warnf("can't read the stored key, so the steps that need it are done in the browser: %v", err)

		return nil
	}

	return key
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

	return s.local(desc+", which only the secret is to hold", func() error {
		return os.Remove(key.Path)
	})
}

// writeFallbackKey writes a key that would otherwise be lost to the
// default file path, or one beside it when that is taken.
func (s *appSession) writeFallbackKey(owner string, key *ghapp.Key) (string, error) {
	path := s.defaultKeyFile(owner)

	for i := 1; ; i++ {
		err := ghapp.WriteNewKeyFile(path, key.PEM)
		if err == nil {
			key.Path = path
			fmt.Fprintf(s.env.Stderr, "Wrote the private key %s to %s, so it isn't lost.\n", key.Fingerprint, path)

			return path, nil
		}

		if !errors.Is(err, os.ErrExist) || i > 100 {
			return "", err
		}

		path = s.defaultKeyFile(owner) + "." + strconv.Itoa(i)
	}
}

// sameFile says whether a and b name one file, also through an alias such
// as a/./b or a symbolic link; paths that can't be read are compared
// cleaned.
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}

	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)

	if aerr == nil && berr == nil {
		return os.SameFile(ai, bi)
	}

	return filepath.Clean(a) == filepath.Clean(b)
}
