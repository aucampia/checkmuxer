package ghapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/zalando/go-keyring"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

// KeyringService is the system keyring's service the keys are kept under,
// each with account HOST/OWNER.
const KeyringService = "checkmuxer"

// DefaultKeyFile is store file's default path,
// $XDG_DATA_HOME/checkmuxer/keys/HOST/OWNER.private-key.pem.
func DefaultKeyFile(dataDir, host, owner string) string {
	return filepath.Join(dataDir, "keys", host, owner+".private-key.pem")
}

// KeyringAccount is the keyring account of owner's app on host.
func KeyringAccount(host, owner string) string { return host + "/" + owner }

// WriteNewKeyFile writes pem readable by its owner alone, and never over a
// file that is there.
func WriteNewKeyFile(path string, pem []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("writing the private key: %w", err)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("writing the private key: %w", err)
	}

	if _, err := f.Write(pem); err != nil {
		return fmt.Errorf("writing the private key: %w", errors.Join(err, f.Close(), os.Remove(path)))
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("writing the private key: %w", err)
	}

	return nil
}

// ReplaceKeyFile puts pem at path, mode 0600, in place of what is there.
func ReplaceKeyFile(path string, pem []byte) error {
	if err := atomicfile.WriteFile(path, pem); err != nil {
		return fmt.Errorf("writing the private key: %w", err)
	}

	return nil
}

// ReadKeyFile reads and fingerprints the key at path.
func ReadKeyFile(path string) (*Key, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading the private key: %w", err)
	}

	return ParseKey(pem, path)
}

// IsKeyMissing says whether err is reading a stored key that isn't there,
// rather than one that is there but can't be read.
func IsKeyMissing(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, keyring.ErrNotFound)
}

// Keyring is the system keyring.
type Keyring struct{}

// Check says whether the keyring works, by reading account, and has no key
// as account yet.
func (Keyring) Check(account string) error {
	_, err := keyring.Get(KeyringService, account)

	switch {
	case errors.Is(err, keyring.ErrNotFound):
		return nil
	case err == nil:
		return fmt.Errorf("%w: %s %s", ErrKeyringHasKey, KeyringService, account)
	}

	return fmt.Errorf("the system keyring doesn't work: %w", err)
}

// ErrKeyringHasKey is Check finding a key in the keyring as the account
// already, which a new one would write over.
var ErrKeyringHasKey = errors.New("the system keyring holds a key already")

// Get reads the key of account.
func (Keyring) Get(account string) (*Key, error) {
	pem, err := keyring.Get(KeyringService, account)
	if err != nil {
		return nil, fmt.Errorf("reading the key %s/%s from the system keyring: %w", KeyringService, account, err)
	}

	key, err := ParseKey([]byte(pem), "")
	if err != nil {
		return nil, err
	}

	return key, nil
}

// Set puts key in the keyring as account, in place of what is there.
func (Keyring) Set(account string, key *Key) error {
	if err := keyring.Set(KeyringService, account, string(key.PEM)); err != nil {
		return fmt.Errorf("putting the key in the system keyring: %w", err)
	}

	return nil
}

// Delete takes account's key out of the keyring; one that isn't there is
// no error.
func (Keyring) Delete(account string) error {
	err := keyring.Delete(KeyringService, account)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("deleting the key from the system keyring: %w", err)
	}

	return nil
}
