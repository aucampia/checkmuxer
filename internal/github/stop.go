package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// stopTransport makes each call once, as the `github app` commands do: the
// first rate limit is kept in limits, which cancels the context the calls
// run under, and every call after it is refused without being made.
type stopTransport struct {
	base   http.RoundTripper
	limits *RateLimits
	// basePath is the API's path, such as /api/v3, left out of the calls
	// named in traces and rate limits.
	basePath string
	trace    func(call string, status int, body []byte)
	now      func() time.Time
	// timeout caps the call, its answer's body included, and not the time
	// the token above it takes.
	timeout time.Duration
}

func (t *stopTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.limits.Err(); err != nil {
		return nil, err
	}

	call := req.Method + " " + t.path(req)

	ctx, cancel := context.WithTimeout(req.Context(), t.timeout)

	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()

		return nil, err
	}

	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}

	limited := resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests
	if !limited && t.trace == nil {
		return resp, nil
	}

	// An answer that breaks off still says a rate limit in its headers, or in
	// the part of the body that came.
	body, readErr := io.ReadAll(resp.Body)
	readErr = errors.Join(readErr, resp.Body.Close())

	if t.trace != nil {
		t.trace(call, resp.StatusCode, body)
	}

	if until, ok := rateLimit(resp, message(body), t.now()); ok {
		return nil, t.limits.Report(&RateLimitError{Call: call, Until: until})
	}

	if readErr != nil {
		return nil, fmt.Errorf("%s: reading the answer: %w", call, readErr)
	}

	resp.Body = io.NopCloser(bytes.NewReader(body))

	return resp, nil
}

// path is the call's path under the API, with its query.
func (t *stopTransport) path(req *http.Request) string {
	p := strings.TrimPrefix(req.URL.EscapedPath(), t.basePath)
	if req.URL.RawQuery != "" {
		p += "?" + req.URL.RawQuery
	}

	return p
}
