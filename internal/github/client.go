// Package github builds the GitHub API client checkmuxer uses, with retries
// that honour GitHub's rate-limit headers.
package github

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v6"
	gh "github.com/google/go-github/v93/github"
)

const (
	defaultMaxElapsed      = 2 * time.Minute
	defaultMaxWait         = time.Minute
	defaultInitialInterval = 500 * time.Millisecond
	requestTimeout         = 30 * time.Second
)

// Options configure NewClient. Zero values take the defaults.
type Options struct {
	// APIURL is GITHUB_API_URL, such as https://api.github.com.
	APIURL    string
	Token     string
	UserAgent string
	Retry     RetryTransport
	// Timeout caps a call, the retries and their waits included; 30 seconds
	// by default, which cuts a longer wait short.
	Timeout time.Duration
}

// NewClient returns a go-github client for opts.APIURL that authenticates
// with opts.Token, if any, and retries transient failures.
func NewClient(opts Options) (*gh.Client, error) {
	base := strings.TrimRight(opts.APIURL, "/") + "/"
	retry := opts.Retry

	options := []gh.ClientOptionsFunc{
		gh.WithURLs(&base, &base),
		gh.WithUserAgent(orDefault(opts.UserAgent, "checkmuxer")),
		gh.WithTransport(&retry),
		gh.WithTimeout(orDefaultDuration(opts.Timeout, requestTimeout)),
		// The transport waits out rate limits; go-github would fail fast instead.
		gh.WithDisableRateLimitCheck(),
	}
	if opts.Token != "" {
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

		resp, err := t.base().RoundTrip(r)
		if err != nil {
			if req.Context().Err() != nil {
				return nil, backoff.Permanent(err)
			}

			return nil, err
		}

		wait, retry := t.classify(resp)
		if !retry {
			return resp, nil
		}

		if err := bufferBody(resp); err != nil {
			return nil, err
		}

		last = resp

		if wait > t.maxWait() {
			return nil, backoff.Permanent(&responseError{resp: resp, wait: wait})
		}

		if wait > 0 {
			return nil, backoff.RetryAfter(int((wait + time.Second - 1) / time.Second))
		}

		return nil, &responseError{resp: resp}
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
// wait first, if it did.
func (t *RetryTransport) classify(resp *http.Response) (time.Duration, bool) {
	retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))

	switch resp.StatusCode {
	case http.StatusTooManyRequests, http.StatusForbidden:
		if retryAfter > 0 {
			return retryAfter, true
		}

		if resp.Header.Get("X-Ratelimit-Remaining") == "0" {
			return t.untilReset(resp.Header.Get("X-Ratelimit-Reset")), true
		}

		return 0, resp.StatusCode == http.StatusTooManyRequests
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return retryAfter, true
	default:
		return 0, false
	}
}

func (t *RetryTransport) untilReset(reset string) time.Duration {
	epoch, err := strconv.ParseInt(reset, 10, 64)
	if err != nil {
		return 0
	}

	wait := time.Unix(epoch, 0).Sub(t.now())
	if wait < time.Second {
		return time.Second
	}

	return wait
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
