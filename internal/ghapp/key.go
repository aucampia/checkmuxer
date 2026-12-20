// Package ghapp holds what checkmuxer's `github app` commands share: keys
// named by fingerprint, the App record, the key stores, calls signed as the
// app, the browser, and the wait for a downloaded key.
package ghapp

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"

	"github.com/golang-jwt/jwt/v5"
)

// Key is an app's private key, named by its fingerprint.
type Key struct {
	PEM         []byte
	Private     *rsa.PrivateKey
	Fingerprint string
	// Path is where the key is on disk, or empty when it is only in memory.
	Path KeyPath
}

// KeyPath is the path of a key file. Two spellings, such as a/./b or a
// symbolic link, can name one file, so key paths are compared with
// SameFile rather than ==.
type KeyPath string

// SameFile says whether p and q name one file; paths that can't be read are
// compared cleaned.
func (p KeyPath) SameFile(q KeyPath) bool {
	a, b := string(p), string(q)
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

// ParseKey reads a PEM private key and fingerprints it.
func ParseKey(pem []byte, path string) (*Key, error) {
	priv, err := jwt.ParseRSAPrivateKeyFromPEM(pem)
	if err != nil {
		if path != "" {
			return nil, fmt.Errorf("%s isn't a private key: %w", path, err)
		}

		return nil, fmt.Errorf("not a private key: %w", err)
	}

	fp, err := Fingerprint(&priv.PublicKey)
	if err != nil {
		return nil, err
	}

	return &Key{PEM: pem, Private: priv, Fingerprint: fp, Path: KeyPath(path)}, nil
}

// Fingerprint is the SHA-256 of the key's DER public key, as GitHub lists it
// on the app's settings page and as
// `openssl rsa -in KEY.pem -pubout -outform DER | openssl sha256 -binary | openssl base64`
// gives it.
func Fingerprint(pub *rsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(der)

	return "SHA256:" + base64.StdEncoding.EncodeToString(sum[:]), nil
}

// Describe names the key by fingerprint and says where it is.
func (k *Key) Describe() string {
	if k.Fingerprint == "" {
		return "the new key"
	}

	if k.Path != "" {
		return k.Fingerprint + " (" + string(k.Path) + ")"
	}

	return k.Fingerprint + " (in memory)"
}

// Encrypted is how a command shows the key it sends sealed to a holder's
// public key, never by path or value.
func (k *Key) Encrypted() string {
	if k.Fingerprint == "" {
		return "<the new private key, encrypted>"
	}

	return "<private key " + k.Fingerprint + ", encrypted>"
}
