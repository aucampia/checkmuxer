package ghapp

import (
	"bytes"
	"encoding/pem"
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
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("the key file %s is there already, and a key file is never written over: %w", path, err)
	}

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

// ReplaceKeyFile puts key at path, mode 0600, in place of the key
// replaces, or of nothing. Anything else there, another key or what isn't a
// key, it refuses with a *SlotTakenError.
func ReplaceKeyFile(path string, key *Key, replaces string) error {
	empty, err := checkKeyFile(path, replaces, key.Fingerprint)
	if err != nil {
		return err
	}

	if empty {
		err := WriteNewKeyFile(path, key.PEM)
		if !errors.Is(err, os.ErrExist) {
			return err
		}

		// Something got there after the check: check it as well.
		if _, err := checkKeyFile(path, replaces, key.Fingerprint); err != nil {
			return err
		}
	}

	if err := atomicfile.WriteFile(path, key.PEM); err != nil {
		return fmt.Errorf("writing the private key: %w", err)
	}

	return nil
}

// CheckKeyFile says whether path may take a key: when nothing is there, or a
// key whose fingerprint is one of may. Anything else there is a
// *SlotTakenError.
func CheckKeyFile(path string, may ...string) error {
	_, err := checkKeyFile(path, may...)

	return err
}

// checkKeyFile is CheckKeyFile, saying too whether nothing is there.
func checkKeyFile(path string, may ...string) (bool, error) {
	where := "the key file " + path

	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		// A link to nothing reads as nothing, yet is there to be lost.
		if _, lerr := os.Lstat(path); lerr == nil {
			return false, &SlotTakenError{Where: where}
		}

		return true, nil
	}

	if err != nil {
		return false, fmt.Errorf("reading %s, which a key would be written over: %w", path, err)
	}

	// Reading a FIFO, say, could wait for ever.
	if !info.Mode().IsRegular() {
		return false, &SlotTakenError{Where: where}
	}

	pem, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("reading %s, which a key would be written over: %w", path, err)
	}

	return false, checkSlot(where, pem, may)
}

// SlotTakenError is a key store's slot holding what a write would lose: a
// key other than the one it replaces, or what isn't a key.
type SlotTakenError struct {
	// Where names the slot, as in "the key file PATH".
	Where string
	// Found is the fingerprint of the key there, or empty when what is
	// there isn't a key.
	Found string
}

func (e *SlotTakenError) Error() string {
	if e.Found == "" {
		return e.Where + " holds something that isn't a key"
	}

	return e.Where + " holds the key " + e.Found + " already"
}

// checkSlot says whether a slot holding data may take a key: when data is
// one key, and nothing else, whose fingerprint is one of may.
func checkSlot(where string, data []byte, may []string) error {
	// ParseKey reads the first PEM block alone, and pem.Decode skips what it
	// can't decode, yet a write loses it all: one block, and only that.
	data = bytes.TrimSpace(data)
	begin := []byte("-----BEGIN ")

	if block, rest := pem.Decode(data); block == nil || len(rest) > 0 ||
		!bytes.HasPrefix(data, begin) || bytes.Count(data, begin) != 1 {
		return &SlotTakenError{Where: where}
	}

	key, err := ParseKey(data, "")
	if err != nil {
		return &SlotTakenError{Where: where}
	}

	for _, fp := range may {
		if fp != "" && fp == key.Fingerprint {
			return nil
		}
	}

	return &SlotTakenError{Where: where, Found: key.Fingerprint}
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

// CheckSlot says whether the keyring works, and may take a key as account:
// when it holds none there, or a key whose fingerprint is one of may.
// Anything else there is a *SlotTakenError.
func (Keyring) CheckSlot(account string, may ...string) error {
	pem, err := keyring.Get(KeyringService, account)

	switch {
	case errors.Is(err, keyring.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("the system keyring doesn't work: %w", err)
	}

	return checkSlot("the system keyring, as "+KeyringService+" "+account+",", []byte(pem), may)
}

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

// Put puts key in the keyring as account, in place of the key replaces,
// or of nothing. Anything else there it refuses with a *SlotTakenError.
func (kr Keyring) Put(account string, key *Key, replaces string) error {
	if err := kr.CheckSlot(account, replaces, key.Fingerprint); err != nil {
		return err
	}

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
