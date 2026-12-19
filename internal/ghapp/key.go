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

	"github.com/golang-jwt/jwt/v5"
)

// Key is an app's private key, named by its fingerprint.
type Key struct {
	PEM         []byte
	Private     *rsa.PrivateKey
	Fingerprint string
	// Path is where the key is on disk, or empty when it is only in memory.
	Path string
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

	return &Key{PEM: pem, Private: priv, Fingerprint: fp, Path: path}, nil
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
		return k.Fingerprint + " (" + k.Path + ")"
	}

	return k.Fingerprint + " (in memory)"
}

// OnStdin is how a command shows the key it gets on stdin, never by path or
// value.
func (k *Key) OnStdin() string {
	if k.Fingerprint == "" {
		return "(the new private key on stdin)"
	}

	return "(private key " + k.Fingerprint + " on stdin)"
}
