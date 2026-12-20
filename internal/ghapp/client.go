package ghapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/golang-jwt/jwt/v5"
	gh "github.com/google/go-github/v93/github"

	"github.com/aucampia/checkmuxer/internal/github"
)

const (
	// GitHub allows at most 10 minutes; backdating covers clock drift.
	jwtLifetime = 9 * time.Minute
	jwtBackdate = time.Minute
)

// ErrKeyRefused is GitHub's 401 for a key that is deleted, or isn't the
// app's.
var ErrKeyRefused = errors.New("GitHub refused the key (401): it was deleted, or isn't this app's")

// ErrAppGone is GitHub's 404 for an app that is deleted.
var ErrAppGone = errors.New("GitHub doesn't know the app (404): it was deleted")

// AppInfo is what GET /app gives.
type AppInfo struct {
	ID       int64  `json:"id"`
	Slug     string `json:"slug"`
	ClientID string `json:"client_id"`
	Owner    struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"owner"`
}

// Installation is an app's installation on an account.
type Installation struct {
	ID                  int64  `json:"id"`
	RepositorySelection string `json:"repository_selection"`
	Account             struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
}

// AppJWT signs each call as the app afresh, since a JWT lasts minutes and a
// poll longer: a token source for the one GitHub client.
type AppJWT struct {
	// Issuer is the JWT's iss: the app's client id, or its numeric id.
	Issuer string
	Key    *Key
	// Now is time.Now outside tests.
	Now func() time.Time
}

// Token is a JWT signed with the app's key.
func (c AppJWT) Token(context.Context) (string, error) { return c.jwt() }

// GetApp is GET /app, signed as the app with client: the app the key signs
// for. ErrKeyRefused is a key GitHub refuses, and ErrAppGone an app that is
// deleted.
func GetApp(ctx context.Context, client *gh.Client) (AppInfo, error) {
	var info AppInfo

	app, _, err := client.Apps.Get(ctx, "")
	if err != nil {
		switch github.Status(err) {
		case http.StatusUnauthorized:
			return info, ErrKeyRefused
		case http.StatusNotFound:
			return info, ErrAppGone
		}

		return info, github.CallError(ctx, err)
	}

	info.ID, info.Slug, info.ClientID = app.GetID(), app.GetSlug(), app.GetClientID()
	info.Owner.Login, info.Owner.Type = app.GetOwner().GetLogin(), app.GetOwner().GetType()

	return info, nil
}

// GetInstallation is GET /repos/OWNER/NAME/installation, or with repo empty
// GET /orgs/ORG/installation, signed as the app with client: nil when the
// app isn't installed there. The response gives the poll's x-poll-interval.
func GetInstallation(ctx context.Context, client *gh.Client, owner, repo string) (*Installation, *gh.Response, error) {
	var (
		inst *gh.Installation
		resp *gh.Response
		err  error
	)

	if repo != "" {
		inst, resp, err = client.Apps.GetRepositoryInstallation(ctx, owner, repo)
	} else {
		inst, resp, err = client.Apps.GetOrganizationInstallation(ctx, owner)
	}

	if github.Status(err) == http.StatusNotFound {
		return nil, resp, nil
	}

	if err != nil {
		return nil, resp, github.CallError(ctx, err)
	}

	out := &Installation{ID: inst.GetID(), RepositorySelection: inst.GetRepositorySelection()}
	out.Account.Login, out.Account.Type = inst.GetAccount().GetLogin(), inst.GetAccount().GetType()

	return out, resp, nil
}

func (c AppJWT) jwt() (string, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}

	iat := now().Add(-jwtBackdate)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    c.Issuer,
		IssuedAt:  jwt.NewNumericDate(iat),
		ExpiresAt: jwt.NewNumericDate(iat.Add(jwtLifetime)),
	})

	signed, err := token.SignedString(c.Key.Private)
	if err != nil {
		return "", fmt.Errorf("signing as the app with %s: %w", c.Key.Fingerprint, err)
	}

	return signed, nil
}
