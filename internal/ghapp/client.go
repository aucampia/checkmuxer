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

// AppClient makes the calls signed as the app, through the one GitHub
// client with the `github app` commands' policy: each call is made once,
// and a rate limit stops the command.
type AppClient struct {
	APIURL string
	// Issuer is the JWT's iss: the app's client id, or its numeric id.
	Issuer string
	Key    *Key
	// Trace, when set, gets each call and its answer's status, for --verbose.
	Trace func(call string, status int)
	Now   func() time.Time
	// Limits, when set, gets the rate limit a call hits, and refuses every
	// call after it.
	Limits *github.RateLimits
}

// Response is an answer, for the poll's x-poll-interval.
type Response struct {
	Status int
	Header http.Header
}

// appJWT signs each call as the app afresh, since a JWT lasts minutes and a
// poll longer.
type appJWT struct{ c *AppClient }

func (a appJWT) Token(context.Context) (string, error) { return a.c.jwt() }

// client is the GitHub client for calls made with auth, the app's JWT or
// one of its installations' tokens.
func (c *AppClient) client(auth github.TokenSource) (*gh.Client, error) {
	limits := c.Limits
	if limits == nil {
		limits = &github.RateLimits{}
	}

	opts := github.Options{APIURL: c.APIURL, Auth: auth, Stop: limits}
	if c.Trace != nil {
		opts.Trace = func(call string, status int, _ []byte) {
			c.Trace(call+" (signed as the app with "+c.Key.Fingerprint+")", status)
		}
	}

	return github.NewClient(opts)
}

// staticToken is an installation's token.
type staticToken string

func (t staticToken) Token(context.Context) (string, error) { return string(t), nil }

// GetApp is GET /app: the app the key signs for. ErrKeyRefused is a key
// GitHub refuses, and ErrAppGone an app that is deleted.
func (c *AppClient) GetApp(ctx context.Context) (AppInfo, error) {
	var info AppInfo

	client, err := c.client(appJWT{c})
	if err != nil {
		return info, err
	}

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

// Installation is GET /repos/OWNER/NAME/installation, or with repo empty
// GET /orgs/ORG/installation: nil when the app isn't installed there.
func (c *AppClient) Installation(ctx context.Context, owner, repo string) (*Installation, Response, error) {
	client, err := c.client(appJWT{c})
	if err != nil {
		return nil, Response{}, err
	}

	var (
		inst *gh.Installation
		resp *gh.Response
	)

	if repo != "" {
		inst, resp, err = client.Apps.GetRepositoryInstallation(ctx, owner, repo)
	} else {
		inst, resp, err = client.Apps.GetOrganizationInstallation(ctx, owner)
	}

	var r Response
	if resp != nil {
		r = Response{Status: resp.StatusCode, Header: resp.Header}
	}

	if github.Status(err) == http.StatusNotFound {
		return nil, r, nil
	}

	if err != nil {
		return nil, r, github.CallError(ctx, err)
	}

	out := &Installation{ID: inst.GetID(), RepositorySelection: inst.GetRepositorySelection()}
	out.Account.Login, out.Account.Type = inst.GetAccount().GetLogin(), inst.GetAccount().GetType()

	return out, r, nil
}

// DeleteInstallation is DELETE /app/installations/ID, which uninstalls the
// app from the installation's account.
func (c *AppClient) DeleteInstallation(ctx context.Context, id int64) error {
	client, err := c.client(appJWT{c})
	if err != nil {
		return err
	}

	_, err = client.Apps.DeleteInstallation(ctx, id)

	return github.CallError(ctx, err)
}

// InstallationRepositories lists the full names of the repositories of
// installation id, with an installation token.
func (c *AppClient) InstallationRepositories(ctx context.Context, id int64) ([]string, error) {
	client, err := c.client(appJWT{c})
	if err != nil {
		return nil, err
	}

	tok, _, err := client.Apps.CreateInstallationToken(ctx, id, nil)
	if err != nil {
		return nil, github.CallError(ctx, err)
	}

	client, err = c.client(staticToken(tok.GetToken()))
	if err != nil {
		return nil, err
	}

	var names []string

	for r, err := range client.Apps.ListReposIter(ctx, &gh.ListOptions{PerPage: 100}) {
		if err != nil {
			return nil, github.CallError(ctx, err)
		}

		names = append(names, r.GetFullName())
	}

	return names, nil
}

func (c *AppClient) jwt() (string, error) {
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
