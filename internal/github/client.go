// Package github builds the GitHub API client checkmuxer uses, with retries
// that honour GitHub's rate-limit headers.
package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v7"
	gh "github.com/google/go-github/v93/github"
)

const (
	defaultMaxElapsed      = 2 * time.Minute
	defaultMaxWait         = time.Minute
	defaultInitialInterval = 500 * time.Millisecond
	// secondaryWait is how long a rate limit that doesn't say when it lifts
	// is waited out.
	secondaryWait = time.Minute
	// callTimeout caps one attempt at a call.
	callTimeout = 30 * time.Second
)

// Options configure NewClient. Zero values take the defaults.
type Options struct {
	// APIURL is GITHUB_API_URL, such as https://api.github.com.
	APIURL string
	// Token, or Auth when set, is the token calls are made with.
	Token     string
	Auth      TokenSource
	UserAgent string
	// Retry is how a rate limit or a failure is waited out and the call made
	// again, unless Stop is set.
	Retry RetryTransport
	// Stop, when set, is the policy of the `github app` commands in place of
	// Retry's: each call is made once, and a rate limit is kept in Stop,
	// which stops every call after it.
	Stop *RateLimits
	// Trace, when set, gets each call made under Stop, its status and the
	// answer's body.
	Trace func(call string, status int, body []byte)
	// Timeout caps a call, the retries, their waits and getting the token
	// included. By default it is long enough for Retry's waits, and under
	// Stop none, since getting gh's token may take as long as gh's refresh;
	// Retry's AttemptTimeout caps each attempt either way.
	Timeout time.Duration
}

// NewClient returns a go-github client for opts.APIURL that authenticates
// with opts.Token or opts.Auth, if any, and waits out rate limits and
// transient failures, or with opts.Stop, stops at a rate limit.
func NewClient(opts Options) (*gh.Client, error) {
	base := strings.TrimRight(opts.APIURL, "/") + "/"

	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("github client: %w", err)
	}

	var transport http.RoundTripper

	timeout := opts.Timeout

	if opts.Stop != nil {
		transport = &stopTransport{
			base: opts.Retry.base(), limits: opts.Stop, basePath: strings.TrimSuffix(u.EscapedPath(), "/"), trace: opts.Trace, now: opts.Retry.now,
			timeout: opts.Retry.attemptTimeout(),
		}
	} else {
		retry := opts.Retry
		transport = &retry
		timeout = orDefaultDuration(timeout, retry.longest())
	}

	if opts.Auth != nil {
		transport = &tokenTransport{base: transport, source: opts.Auth, origin: u}
	}

	options := []gh.ClientOptionsFunc{
		gh.WithURLs(&base, &base),
		gh.WithUserAgent(orDefault(opts.UserAgent, "checkmuxer")),
		gh.WithTransport(transport),
		gh.WithTimeout(timeout),
		// The transport waits out rate limits, or stops at one; go-github
		// would fail fast on its own count instead.
		gh.WithDisableRateLimitCheck(),
	}
	if opts.Token != "" && opts.Auth == nil {
		options = append(options, gh.WithAuthToken(opts.Token))
	}

	client, err := gh.NewClient(options...)
	if err != nil {
		return nil, fmt.Errorf("github client: %w", err)
	}

	return client, nil
}

// RetryTransport retries requests that failed in transit, or that GitHub
// answered with 429, a 5xx, or a 403 for a rate limit. It waits as long as
// Retry-After says, or until X-RateLimit-Reset when the limit is spent, or
// backs off exponentially. When it gives up, it returns the last response,
// so the caller sees GitHub's error.
type RetryTransport struct {
	Base http.RoundTripper
	// MaxElapsed caps the total time spent retrying.
	MaxElapsed time.Duration
	// MaxTries, when set, caps the number of attempts, the first included.
	MaxTries uint
	// MaxWait caps a single wait. A longer one, such as a rate-limit reset an
	// hour away, isn't waited for.
	MaxWait         time.Duration
	InitialInterval time.Duration
	// Notify, when set, is told about each retry.
	Notify func(err error, wait time.Duration)
	// AttemptTimeout caps one attempt; 30 seconds by default.
	AttemptTimeout time.Duration
	// Now is time.Now outside tests.
	Now func() time.Time
}

var errRetryable = errors.New("retryable response")

type responseError struct {
	resp *http.Response
	wait time.Duration
}

func (e *responseError) Error() string {
	return fmt.Sprintf("%s: HTTP %d", errRetryable, e.resp.StatusCode)
}

func (e *responseError) Unwrap() error { return errRetryable }

// RoundTrip implements http.RoundTripper.
func (t *RetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var last *http.Response

	attempt := 0
	operation := func() (*http.Response, error) {
		attempt++

		r, err := t.attemptRequest(req, attempt)
		if err != nil {
			return nil, err
		}

		resp, msg, err := t.send(r)
		if err != nil {
			if req.Context().Err() != nil {
				return nil, backoff.Permanent(err)
			}

			return nil, err
		}

		wait, retry := t.classify(resp, msg)
		if !retry {
			return resp, nil
		}

		if err := bufferBody(resp); err != nil {
			return nil, err
		}

		last = resp
		cause := &responseError{resp: resp, wait: wait}

		if wait > t.maxWait() {
			return nil, backoff.Permanent(cause)
		}

		if wait > 0 {
			// In whole seconds, rounded up, so as not to be back before the
			// limit lifts.
			return nil, backoff.RetryAfter((wait + time.Second - 1).Truncate(time.Second), cause)
		}

		return nil, cause
	}

	exp := backoff.NewExponentialBackOff()
	exp.InitialInterval = t.initialInterval()

	opts := []backoff.RetryOption{
		backoff.WithBackOff(exp),
		backoff.WithMaxElapsedTime(t.maxElapsed()),
	}
	if t.MaxTries > 0 {
		opts = append(opts, backoff.WithMaxTries(t.MaxTries))
	}
	if t.Notify != nil {
		opts = append(opts, backoff.WithNotify(t.Notify))
	}

	resp, err := backoff.Retry(req.Context(), operation, opts...)
	if err != nil && last != nil && req.Context().Err() == nil {
		// The last response says why better than the retry error does.
		return last, nil
	}

	return resp, err
}

// send makes one attempt, cut short after AttemptTimeout, and gives a 403's
// message, which says whether it is a rate limit, with its body buffered.
func (t *RetryTransport) send(r *http.Request) (*http.Response, string, error) {
	ctx, cancel := context.WithTimeout(r.Context(), t.attemptTimeout())

	resp, err := t.base().RoundTrip(r.WithContext(ctx))
	if err != nil {
		cancel()

		return nil, "", err
	}

	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}

	if resp.StatusCode != http.StatusForbidden {
		return resp, "", nil
	}

	if err := bufferBody(resp); err != nil {
		return nil, "", err
	}

	return resp, peekMessage(resp), nil
}

// attemptRequest returns req for the first attempt, and a copy with a fresh
// body for later ones.
func (t *RetryTransport) attemptRequest(req *http.Request, attempt int) (*http.Request, error) {
	if attempt == 1 || req.Body == nil || req.Body == http.NoBody {
		return req, nil
	}

	if req.GetBody == nil {
		return nil, backoff.Permanent(errors.New("request body can't be replayed for a retry"))
	}

	body, err := req.GetBody()
	if err != nil {
		return nil, backoff.Permanent(err)
	}

	r := req.Clone(req.Context())
	r.Body = body

	return r, nil
}

// classify says whether resp is worth retrying, and how long GitHub asked to
// wait first, if it did: a rate limit, as rateLimit reads it, or a 5xx.
func (t *RetryTransport) classify(resp *http.Response, msg string) (time.Duration, bool) {
	if until, ok := rateLimit(resp, msg, t.now()); ok {
		// GitHub asks to wait at least a minute when it doesn't say how long.
		if until.IsZero() {
			return secondaryWait, true
		}

		return max(until.Sub(t.now()), time.Second), true
	}

	switch resp.StatusCode {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return parseRetryAfter(resp.Header.Get("Retry-After")), true
	default:
		return 0, false
	}
}

func parseRetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}

	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}

	return 0
}

// peekMessage is GitHub's message in resp's buffered body.
func peekMessage(resp *http.Response) string {
	if resp.Body == nil {
		return ""
	}

	data, err := io.ReadAll(resp.Body)
	resp.Body = io.NopCloser(bytes.NewReader(data))

	if err != nil {
		return ""
	}

	return message(data)
}

// cancelOnClose cancels an attempt's context once its answer is read.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	defer c.cancel()

	return c.ReadCloser.Close()
}

func bufferBody(resp *http.Response) error {
	if resp.Body == nil {
		return nil
	}

	data, err := io.ReadAll(resp.Body)
	err = errors.Join(err, resp.Body.Close())

	if err != nil {
		return err
	}

	resp.Body = io.NopCloser(bytes.NewReader(data))

	return nil
}

func (t *RetryTransport) base() http.RoundTripper {
	if t.Base != nil {
		return t.Base
	}

	return http.DefaultTransport
}

func (t *RetryTransport) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}

	return time.Now()
}

func (t *RetryTransport) maxElapsed() time.Duration {
	return orDefaultDuration(t.MaxElapsed, defaultMaxElapsed)
}

func (t *RetryTransport) maxWait() time.Duration {
	return orDefaultDuration(t.MaxWait, defaultMaxWait)
}

func (t *RetryTransport) attemptTimeout() time.Duration {
	return orDefaultDuration(t.AttemptTimeout, callTimeout)
}

// longest is how long a call can take, its retries and waits included: the
// retries stop after MaxElapsed, but the last wait and attempt may start
// just before.
func (t *RetryTransport) longest() time.Duration {
	return t.maxElapsed() + t.maxWait() + t.attemptTimeout()
}

func (t *RetryTransport) initialInterval() time.Duration {
	return orDefaultDuration(t.InitialInterval, defaultInitialInterval)
}

func orDefaultDuration(v, def time.Duration) time.Duration {
	if v <= 0 {
		return def
	}

	return v
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}
