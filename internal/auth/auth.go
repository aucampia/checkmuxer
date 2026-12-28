// Package auth mints a GitHub App installation token for the repository
// checkmuxer reports to.
package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	gh "github.com/google/go-github/v94/github"

	"github.com/aucampia/checkmuxer/internal/github"
)

const (
	// GitHub allows at most 10 minutes; backdating covers clock drift.
	jwtLifetime = 9 * time.Minute
	jwtBackdate = time.Minute
)

// App is a GitHub App's credentials and the repository to mint a token for.
type App struct {
	APIURL     string
	ClientID   string
	PrivateKey string
	Owner      string
	Repo       string
	// Retry is the retry transport the client uses. Zero takes the defaults.
	Retry github.RetryTransport
	// Now is time.Now outside tests.
	Now func() time.Time
}

// InstallationToken mints an installation token for app's installation on
// its repository, limited to that repository.
func (app App) InstallationToken(ctx context.Context) (string, error) {
	signed, err := app.jwt()
	if err != nil {
		return "", err
	}

	client, err := github.NewClient(github.Options{APIURL: app.APIURL, Token: signed, Retry: app.Retry})
	if err != nil {
		return "", err
	}

	inst, _, err := client.Apps.GetRepositoryInstallation(ctx, app.Owner, app.Repo)
	if err != nil {
		return "", fmt.Errorf("finding the GitHub App's installation on %s/%s: %w", app.Owner, app.Repo, err)
	}

	tok, _, err := client.Apps.CreateInstallationToken(ctx, inst.GetID(), gh.CreateInstallationTokenRequest{
		Repositories: []string{app.Repo},
	})
	if err != nil {
		return "", fmt.Errorf("minting an installation token: %w", err)
	}

	if tok.GetToken() == "" {
		return "", errors.New("minting an installation token: GitHub returned none")
	}

	return tok.GetToken(), nil
}

func (app App) jwt() (string, error) {
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(normalizePEM(app.PrivateKey)))
	if err != nil {
		return "", fmt.Errorf("CHECKMUXER_APP_PRIVATE_KEY: %w", err)
	}

	now := time.Now
	if app.Now != nil {
		now = app.Now
	}

	iat := now().Add(-jwtBackdate)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    app.ClientID,
		IssuedAt:  jwt.NewNumericDate(iat),
		ExpiresAt: jwt.NewNumericDate(iat.Add(jwtLifetime)),
	})

	signed, err := token.SignedString(key)
	if err != nil {
		return "", fmt.Errorf("signing the GitHub App's JWT: %w", err)
	}

	return signed, nil
}

// normalizePEM undoes a key pasted with its newlines written as \n.
func normalizePEM(key string) string {
	if !strings.Contains(key, "\n") && strings.Contains(key, `\n`) {
		return strings.ReplaceAll(key, `\n`, "\n")
	}

	return key
}
