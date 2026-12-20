package github_test

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	gh "github.com/google/go-github/v93/github"
	"golang.org/x/crypto/nacl/box"

	"github.com/aucampia/checkmuxer/internal/github"
)

func TestEncryptSecretOpensWithThePrivateKey(t *testing.T) {
	t.Parallel()

	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	key := &gh.PublicKey{KeyID: new("568250167242549743"), Key: new(base64.StdEncoding.EncodeToString(pub[:]))}

	sealed, err := github.EncryptSecret(key, []byte("the value"))
	if err != nil {
		t.Fatal(err)
	}

	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}

	if got, ok := box.OpenAnonymous(nil, raw, pub, priv); !ok || string(got) != "the value" {
		t.Errorf("opened %q, %t", got, ok)
	}
}

func TestEncryptSecretRefusesABadKey(t *testing.T) {
	t.Parallel()

	for name, key := range map[string]*gh.PublicKey{
		"no id":         {Key: new(base64.StdEncoding.EncodeToString(make([]byte, 32)))},
		"not base64":    {KeyID: new("1"), Key: new("not base64!")},
		"too short":     {KeyID: new("1"), Key: new(base64.StdEncoding.EncodeToString(make([]byte, 31)))},
		"no key at all": {KeyID: new("1")},
	} {
		if _, err := github.EncryptSecret(key, []byte("v")); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
