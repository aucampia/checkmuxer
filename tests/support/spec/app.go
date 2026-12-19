package spec

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"sync"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/githubfake/githubfaketest"
)

// AppClientID is the client id of the GitHub App tests report as.
const AppClientID = "Iv23spec"

// InstallationToken is the token the fake mints for the GitHub App.
const InstallationToken = "ghs_spec_installation" //nolint:gosec // A fake token.

// App is a GitHub App's private key.
type App struct {
	Key    *rsa.PrivateKey
	KeyPEM string
}

var (
	appKeys     [4]App
	appKeysOnce sync.Once
)

// Apps returns two GitHub App keys, made once per process, since making an
// RSA key is slow.
func Apps(t *testing.T) (App, App) {
	t.Helper()

	makeKeys()

	return appKeys[0], appKeys[1]
}

// Keys returns four GitHub App keys, the first two those Apps returns.
func Keys(t *testing.T) [4]App {
	t.Helper()

	makeKeys()

	return appKeys
}

func makeKeys() {
	appKeysOnce.Do(func() {
		for i := range appKeys {
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				panic(err)
			}

			block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
			appKeys[i] = App{Key: key, KeyPEM: string(pem.EncodeToMemory(block))}
		}
	})
}

// AppFake starts the fake GitHub API, accepting JWTs signed by app and
// minting InstallationToken, which alone its repository endpoints accept.
func AppFake(t *testing.T, app App) *githubfake.Server {
	t.Helper()

	return githubfaketest.New(t, githubfake.Config{
		Token:             InstallationToken,
		InstallationToken: InstallationToken,
		AppClientID:       AppClientID,
		AppKey:            &app.Key.PublicKey,
	})
}

// AppActionsEnv is ActionsEnv with app's credentials in place of
// GITHUB_TOKEN.
func AppActionsEnv(t *testing.T, fake *githubfake.Server, app App) Env {
	t.Helper()

	env := ActionsEnv(t, fake)
	delete(env, "GITHUB_TOKEN")
	env["CHECKMUXER_APP_CLIENT_ID"] = AppClientID
	env["CHECKMUXER_APP_PRIVATE_KEY"] = app.KeyPEM

	return env
}
