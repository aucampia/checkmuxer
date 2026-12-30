// Package setup registers a GitHub App for checkmuxer through GitHub's
// manifest flow: a local page posts the manifest to GitHub, GitHub sends the
// browser back to a listener on 127.0.0.1 with a code, and the code is
// swapped for the app's credentials.
package setup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	gh "github.com/google/go-github/v94/github"

	"github.com/aucampia/checkmuxer/internal/github"
)

const (
	// conversionMaxWait is the longest rate limit the conversion waits out.
	conversionMaxWait = time.Minute
	conversionTimeout = 2 * time.Minute
)

// ErrNoCredentials is a registration that GitHub may have made, but whose
// app's id and key checkmuxer couldn't get.
var ErrNoCredentials = errors.New("GitHub may have registered the app, but checkmuxer couldn't get its id and key")

const (
	// Homepage is the app's homepage, and its webhook URL, which is never
	// called since the webhook is off.
	Homepage    = "https://github.com/aucampia/checkmuxer"
	callback    = "/callback"
	readTimeout = 10 * time.Second
	stateBytes  = 32
)

// Manifest is a GitHub App manifest, as GitHub documents it.
type Manifest struct {
	Name               string            `json:"name"`
	URL                string            `json:"url"`
	Description        string            `json:"description"`
	HookAttributes     HookAttributes    `json:"hook_attributes"`
	RedirectURL        string            `json:"redirect_url"`
	Public             bool              `json:"public"`
	DefaultEvents      []string          `json:"default_events"`
	DefaultPermissions map[string]string `json:"default_permissions"`
}

// HookAttributes is a manifest's webhook.
type HookAttributes struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

// NewManifest is the manifest of a private app named name, with no webhook,
// that can write check runs and upload SARIF, and that sends the browser
// back to redirectURL.
func NewManifest(name, redirectURL string) Manifest {
	return Manifest{
		Name:           name,
		URL:            Homepage,
		Description:    "Reports a CI job's steps as check runs of their own.",
		HookAttributes: HookAttributes{URL: Homepage, Active: false},
		RedirectURL:    redirectURL,
		Public:         false,
		DefaultEvents:  []string{},
		DefaultPermissions: map[string]string{
			"checks":          "write",
			"security_events": "write",
			"metadata":        "read",
		},
	}
}

// App is what registering the app returns.
type App struct {
	ID       int64
	Slug     string
	ClientID string
	PEM      string
}

// Flow is one registration.
type Flow struct {
	// ServerURL is GitHub's web URL, such as https://github.com.
	ServerURL string
	// APIURL is GitHub's API URL, such as https://api.github.com.
	APIURL string
	// Org registers the app for an organization rather than the user.
	Org  string
	Name string
	// Warnf, when set, is told what went wrong serving the pages, which
	// doesn't stop the flow.
	Warnf func(format string, args ...any)
	// Exchanging, when set, is called as the code's exchange starts, which
	// the end of Wait's ctx no longer stops: abort does. The function it
	// returns is called once the exchange ends.
	Exchanging func(abort context.CancelFunc) (done func())

	listener net.Listener
	state    string
}

// Listen starts listening on a free port of 127.0.0.1. Start is the URL the
// browser has to open.
func (f *Flow) Listen(ctx context.Context) (string, error) {
	var lc net.ListenConfig

	l, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listening on 127.0.0.1: %w", err)
	}

	buf := make([]byte, stateBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.Join(err, l.Close())
	}

	f.listener = l
	f.state = hex.EncodeToString(buf)

	return f.base() + "/", nil
}

var startPage = template.Must(template.New("start").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Register {{.Name}}</title></head>
<body onload="document.forms[0].submit()">
<form method="post" action="{{.Action}}">
<input type="hidden" name="manifest" value="{{.Manifest}}">
<p>Sending you to GitHub to register the GitHub App {{.Name}}.</p>
<button type="submit">Continue to GitHub</button>
</form>
</body>
</html>
`))

var donePage = template.Must(template.New("done").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>{{.}}</title></head>
<body><p>{{.}}</p></body>
</html>
`))

// Wait serves the start page and waits for GitHub to send the browser back,
// then swaps the code for the app's credentials. It gives up when ctx ends,
// unless the swap is under way, which it sees through.
func (f *Flow) Wait(ctx context.Context) (App, error) {
	manifest, err := json.Marshal(NewManifest(f.Name, f.base()+callback))
	if err != nil {
		return App{}, err
	}

	var (
		// The code works once, so only the first callback exchanges it, and
		// a reloaded page waits for that one's answer.
		exchange sync.Once
		app      App
		appErr   error
	)

	done := make(chan struct{})
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := startPage.Execute(w, map[string]string{"Name": f.Name, "Action": f.formAction(), "Manifest": string(manifest)}); err != nil {
			f.warnf("the browser didn't get the start page: %v", err)
		}
	})

	mux.HandleFunc("GET "+callback, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(f.state)) != 1 || q.Get("code") == "" {
			http.Error(w, "This isn't the registration checkmuxer started.", http.StatusBadRequest)
			return
		}

		exchange.Do(func() {
			defer close(done)

			app, appErr = f.exchange(ctx, q.Get("code"))
		})

		msg := "Registered the GitHub App " + app.Slug + ". You can close this page and go back to the terminal."
		if appErr != nil {
			msg = "Registering the GitHub App failed; the terminal says why."
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := donePage.Execute(w, msg); err != nil {
			f.warnf("the browser didn't get the last page: %v", err)
		}
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: readTimeout}
	serveErr := make(chan error, 1)

	go func() { serveErr <- srv.Serve(f.listener) }()

	defer func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
		defer cancel()

		if err := srv.Shutdown(shutdown); err != nil {
			f.warnf("stopping the local server: %v", err)
		}
	}()

	select {
	case <-done:
		return app, appErr
	case err := <-serveErr:
		exchange.Do(func() { appErr = err })

		return app, appErr
	case <-ctx.Done():
		// Waits for an exchange under way, or else keeps one from starting.
		exchange.Do(func() { appErr = fmt.Errorf("waiting for GitHub: %w", ctx.Err()) })

		return app, appErr
	}
}

func (f *Flow) warnf(format string, args ...any) {
	if f.Warnf != nil {
		f.Warnf(format, args...)
	}
}

func (f *Flow) base() string { return "http://" + f.listener.Addr().String() }

// formAction is where the browser posts the manifest.
func (f *Flow) formAction() string {
	path := "/settings/apps/new"
	if f.Org != "" {
		path = "/organizations/" + url.PathEscape(f.Org) + "/settings/apps/new"
	}

	return f.ServerURL + path + "?" + url.Values{"state": {f.state}}.Encode()
}

// exchange converts code, which works once: neither the end of ctx nor that
// of the browser's request may cut it short, or the app's key would be lost.
func (f *Flow) exchange(ctx context.Context, code string) (App, error) {
	ctx, abort := context.WithTimeout(context.WithoutCancel(ctx), conversionTimeout)
	defer abort()

	if f.Exchanging != nil {
		defer f.Exchanging(abort)()
	}

	return f.convert(ctx, code)
}

func (f *Flow) convert(ctx context.Context, code string) (App, error) {
	client, err := github.NewClient(github.Options{
		APIURL: f.APIURL,
		Retry:  github.RetryTransport{MaxWait: conversionMaxWait, MaxElapsed: conversionTimeout},
		// Long enough for the longest wait, and the call after it.
		Timeout: conversionTimeout,
	})
	if err != nil {
		return App{}, err
	}

	// The code works once, so the client waits out a short rate limit here
	// rather than lose the app's id and key; a longer one is returned as a
	// github.RateLimitError, for the session.
	cfg, _, err := client.Apps.CompleteAppManifest(ctx, code)
	if err != nil {
		if until, ok := rateLimited(err); ok {
			err = &github.RateLimitError{Call: "POST /app-manifests/CODE/conversions", Until: until}
		}

		// The code may still work, and go-github's errors name the URL it
		// is in.
		return App{}, fmt.Errorf("%w: %w", ErrNoCredentials, redactedError{err: err, secret: code})
	}

	app := App{ID: cfg.GetID(), Slug: cfg.GetSlug(), ClientID: cfg.GetClientID(), PEM: cfg.GetPEM()}
	if app.Slug == "" || app.ClientID == "" || app.PEM == "" {
		return app, fmt.Errorf("%w: GitHub's answer lacks the slug, client id or key", ErrNoCredentials)
	}

	return app, nil
}

// redactedError is err, with secret left out of what it says.
type redactedError struct {
	err    error
	secret string
}

func (e redactedError) Error() string { return strings.ReplaceAll(e.err.Error(), e.secret, "CODE") }

func (e redactedError) Unwrap() error { return e.err }

// rateLimited says whether err is GitHub refusing a call on a rate limit,
// and when it lifts, when GitHub says, as github.RateLimit reads it.
func rateLimited(err error) (time.Time, bool) {
	var (
		resp    *http.Response
		message string
		// limit is go-github saying it is a rate limit.
		limit bool
	)

	if rl, ok := errors.AsType[*gh.RateLimitError](err); ok {
		resp, message, limit = rl.Response, rl.Message, true
	} else if abuse, ok := errors.AsType[*gh.AbuseRateLimitError](err); ok {
		resp, message, limit = abuse.Response, abuse.Message, true
	} else if er, ok := errors.AsType[*gh.ErrorResponse](err); ok {
		// go-github knows a secondary limit by its documentation_url alone.
		resp, message = er.Response, er.Message
	}

	if resp == nil {
		return time.Time{}, limit
	}

	until, ok := github.RateLimit(resp, message, time.Now())

	return until, ok || limit
}
