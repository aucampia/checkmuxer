package github

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	gh "github.com/google/go-github/v93/github"
	"golang.org/x/crypto/nacl/box"
)

// EncryptSecret seals value to a holder's Actions public key, as GitHub's
// encrypted_value takes it: a libsodium sealed box, base64 encoded.
func EncryptSecret(key *gh.PublicKey, value []byte) (string, error) {
	if key.GetKeyID() == "" {
		return "", errors.New("GitHub gave a public key without its id")
	}

	raw, err := base64.StdEncoding.DecodeString(key.GetKey())
	if err != nil || len(raw) != 32 {
		return "", fmt.Errorf("GitHub's public key %s isn't a base64 Curve25519 key", key.GetKeyID())
	}

	sealed, err := box.SealAnonymous(nil, value, (*[32]byte)(raw), rand.Reader)
	if err != nil {
		return "", fmt.Errorf("encrypting with the public key %s: %w", key.GetKeyID(), err)
	}

	return base64.StdEncoding.EncodeToString(sealed), nil
}
