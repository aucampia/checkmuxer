package ghapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// GitHub allows at most 10 minutes; backdating covers clock drift.
	jwtLifetime    = 9 * time.Minute
	jwtBackdate    = time.Minute
	requestTimeout = 30 * time.Second
	// maxPlainMessage is how much of an error answer that isn't JSON is kept
	// as its message.
	maxPlainMessage = 200
)

// ErrKeyRefused is GitHub's 401 for a key that is deleted, or isn't the
// app's.
var ErrKeyRefused = errors.New("GitHub refused the key (401): it was deleted, or isn't this app's")

// ErrAppGone is GitHub's 404 for an app that is deleted.
var ErrAppGone = errors.New("GitHub doesn't know the app (404): it was deleted")

// RateLimitError is a call refused on a rate limit, with when to try again.
type RateLimitError struct {
	Call  string
	Until time.Time
}

func (e *RateLimitError) Error() string {
	msg := e.Call + " hit GitHub's rate limit; stopped without retrying"
	if !e.Until.IsZero() {
		msg += ", run it again after " + e.Until.Format(time.RFC3339)
	}

	return msg
}

// RateLimits keeps the first rate limit a command's calls hit, and cancels
// the context they run under with it, so that no later call is made and no
// later change goes through.
type RateLimits struct {
	mu     sync.Mutex
	first  *RateLimitError
	cancel context.CancelCauseFunc
}

// NewRateLimits is a RateLimits, and the context, from ctx, that every call
// is to run under.
func NewRateLimits(ctx context.Context) (context.Context, *RateLimits) {
	ctx, cancel := context.WithCancelCause(ctx)

	return ctx, &RateLimits{cancel: cancel}
}

// Err is the first rate limit hit, or nil.
func (r *RateLimits) Err() error {
	if r == nil {
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.first == nil {
		return nil
	}

	return r.first
}

// Keep keeps rl when it is the first rate limit, cancelling the context.
func (r *RateLimits) Keep(rl *RateLimitError) {
	if r == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.first == nil {
		r.first = rl
		r.cancel(rl)
	}
}

// Report keeps rl as Keep does, and returns the first rate limit.
func (r *RateLimits) Report(rl *RateLimitError) error {
	if r == nil {
		return rl
	}

	r.Keep(rl)

	return r.Err()
}

// StatusError is any other answer that isn't a success.
type StatusError struct {
	Call    string
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: %d %s", e.Call, e.Status, e.Message)
}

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

// AppClient makes the calls signed as the app, with no retries, since a
// rate limit stops the command.
type AppClient struct {
	APIURL string
	// Issuer is the JWT's iss: the app's client id, or its numeric id.
	Issuer string
	Key    *Key
	// Trace, when set, gets each call and its answer, for --verbose.
	Trace func(call string, status int)
	HTTP  *http.Client
	Now   func() time.Time
	// Limits, when set, gets the rate limit a call hits, and refuses every
	// call after it.
	Limits *RateLimits
}

// Response is an answer, for the poll's x-poll-interval.
type Response struct {
	Status int
	Header http.Header
}

// Call makes one call. token, when set, is used in place of the app's JWT.
// A 2xx answer is decoded into out, when given.
func (c *AppClient) Call(ctx context.Context, method, path, token string, out any) (Response, error) {
	if err := c.Limits.Err(); err != nil {
		return Response{}, err
	}

	if token == "" {
		signed, err := c.jwt()
		if err != nil {
			return Response{}, err
		}

		token = signed
	}

	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.APIURL, "/")+path, nil)
	if err != nil {
		return Response{}, err
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-Github-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "checkmuxer")

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}

	call := method + " " + path
	resp, err := client.Do(req)
	if err != nil {
		return Response{}, fmt.Errorf("%s: %w", call, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if c.Trace != nil {
		c.Trace(call+" (signed as the app with "+c.Key.Fingerprint+")", resp.StatusCode)
	}

	r := Response{Status: resp.StatusCode, Header: resp.Header}

	// An answer that breaks off still says a rate limit in its headers, or in
	// the part of the body that came.
	if err != nil {
		if until, ok := rateLimited(resp, string(body)); ok {
			return r, c.Limits.Report(&RateLimitError{Call: call, Until: until})
		}

		return r, fmt.Errorf("%s: reading the answer: %w", call, err)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out != nil && len(body) > 0 {
			if err := json.Unmarshal(body, out); err != nil {
				return r, fmt.Errorf("%s: reading the answer: %w", call, err)
			}
		}

		return r, nil
	}

	var msg struct {
		Message string `json:"message"`
	}

	// An answer that isn't JSON, such as a proxy's error page, is the
	// message as it is, cut short.
	if err := json.Unmarshal(body, &msg); err != nil {
		msg.Message = strings.TrimSpace(strings.ToValidUTF8(string(body[:min(len(body), maxPlainMessage)]), ""))
	}

	if until, ok := rateLimited(resp, msg.Message); ok {
		return r, c.Limits.Report(&RateLimitError{Call: call, Until: until})
	}

	return r, &StatusError{Call: call, Status: resp.StatusCode, Message: msg.Message}
}

// rateLimited says whether resp is a rate limit, as GitHub documents it,
// and when it lifts.
func rateLimited(resp *http.Response, message string) (time.Time, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return time.Time{}, false
	}

	if s := resp.Header.Get("Retry-After"); s != "" {
		if secs, err := strconv.Atoi(s); err == nil {
			return time.Now().Add(time.Duration(secs) * time.Second), true
		}
	}

	if resp.Header.Get("X-Ratelimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-Ratelimit-Reset"), 10, 64); err == nil {
			return time.Unix(reset, 0), true
		}

		return time.Time{}, true
	}

	return time.Time{}, resp.StatusCode == http.StatusTooManyRequests || strings.Contains(strings.ToLower(message), "rate limit")
}

// GetApp is GET /app: the app the key signs for. ErrKeyRefused is a key
// GitHub refuses, and ErrAppGone an app that is deleted.
func (c *AppClient) GetApp(ctx context.Context) (AppInfo, error) {
	var app AppInfo

	_, err := c.Call(ctx, http.MethodGet, "/app", "", &app)

	if se, ok := errors.AsType[*StatusError](err); ok {
		switch se.Status {
		case http.StatusUnauthorized:
			return app, ErrKeyRefused
		case http.StatusNotFound:
			return app, ErrAppGone
		}
	}

	return app, err
}

// Installation is GET /repos/OWNER/NAME/installation, or with repo empty
// GET /orgs/ORG/installation: nil when the app isn't installed there.
func (c *AppClient) Installation(ctx context.Context, owner, repo string) (*Installation, Response, error) {
	path := "/orgs/" + owner + "/installation"
	if repo != "" {
		path = "/repos/" + owner + "/" + repo + "/installation"
	}

	var inst Installation

	resp, err := c.Call(ctx, http.MethodGet, path, "", &inst)

	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound {
		return nil, resp, nil
	}

	if err != nil {
		return nil, resp, err
	}

	return &inst, resp, nil
}

// DeleteInstallation is DELETE /app/installations/ID, which uninstalls the
// app from the installation's account.
func (c *AppClient) DeleteInstallation(ctx context.Context, id int64) error {
	_, err := c.Call(ctx, http.MethodDelete, "/app/installations/"+strconv.FormatInt(id, 10), "", nil)

	return err
}

// InstallationRepositories lists the full names of the repositories of
// installation id, with an installation token.
func (c *AppClient) InstallationRepositories(ctx context.Context, id int64) ([]string, error) {
	var tok struct {
		Token string `json:"token"`
	}

	if _, err := c.Call(ctx, http.MethodPost, "/app/installations/"+strconv.FormatInt(id, 10)+"/access_tokens", "", &tok); err != nil {
		return nil, err
	}

	var names []string

	for page := 1; ; page++ {
		var list struct {
			TotalCount   int `json:"total_count"`
			Repositories []struct {
				FullName string `json:"full_name"`
			} `json:"repositories"`
		}

		path := "/installation/repositories?per_page=100&page=" + strconv.Itoa(page)
		if _, err := c.Call(ctx, http.MethodGet, path, tok.Token, &list); err != nil {
			return nil, err
		}

		for _, r := range list.Repositories {
			names = append(names, r.FullName)
		}

		if len(list.Repositories) == 0 || len(names) >= list.TotalCount {
			return names, nil
		}
	}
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
