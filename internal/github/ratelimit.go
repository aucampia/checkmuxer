package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	gh "github.com/google/go-github/v94/github"
)

// maxPlainMessage is how much of an error answer that isn't JSON is kept as
// its message.
const maxPlainMessage = 200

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
// later change goes through. The zero RateLimits keeps it, cancelling
// nothing.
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
		if r.cancel != nil {
			r.cancel(rl)
		}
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

// CallError is err, from a call made under ctx, with the rate limit that
// cancelled ctx in place of the cancellation, which go-github returns for
// any call whose context is done.
func CallError(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
		return err
	}

	if rl, ok := errors.AsType[*RateLimitError](context.Cause(ctx)); ok {
		return rl
	}

	return err
}

// RateLimit says whether resp is a rate limit, as GitHub documents it: a
// 429, or a 403 with Retry-After, with X-RateLimit-Remaining 0, or whose
// message names one, or the abuse detection older secondary limits name. until is when it lifts, when GitHub says.
func RateLimit(resp *http.Response, message string, now time.Time) (time.Time, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return time.Time{}, false
	}

	after := resp.Header.Get("Retry-After")
	if until := retryAfter(after, now); !until.IsZero() {
		return until, true
	}

	if resp.Header.Get("X-Ratelimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-Ratelimit-Reset"), 10, 64); err == nil && reset > 0 {
			return time.Unix(reset, 0), true
		}

		return time.Time{}, true
	}

	msg := strings.ToLower(message)

	return time.Time{}, resp.StatusCode == http.StatusTooManyRequests || after != "" || strings.Contains(msg, "rate limit") || strings.Contains(msg, "abuse detection")
}

// retryAfter is the time a Retry-After header's value names, in seconds from
// now or as an HTTP date, or zero when it names none after now.
func retryAfter(value string, now time.Time) time.Time {
	if secs, err := strconv.Atoi(value); err == nil && secs > 0 {
		return now.Add(time.Duration(secs) * time.Second)
	}

	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date
	}

	return time.Time{}
}

// message is GitHub's message in an error answer's body, or the body as it
// is, cut short, when it isn't JSON, such as a proxy's error page.
func message(body []byte) string {
	var msg struct {
		Message string `json:"message"`
	}

	if err := json.Unmarshal(body, &msg); err == nil {
		return msg.Message
	}

	return strings.TrimSpace(strings.ToValidUTF8(string(body[:min(len(body), maxPlainMessage)]), ""))
}

// Status is the HTTP status GitHub answered a call with, for a call that
// failed with an answer, and 0 otherwise.
func Status(err error) int {
	if er, ok := errors.AsType[*gh.ErrorResponse](err); ok && er.Response != nil {
		return er.Response.StatusCode
	}

	return 0
}

// NeedsScope says whether err is GitHub refusing a call for want of scope on
// the token, as gh reads it: the call accepts scope, and the token, which
// has scopes, lacks it.
func NeedsScope(err error, scope string) bool {
	er, ok := errors.AsType[*gh.ErrorResponse](err)
	if !ok || er.Response == nil || er.Response.StatusCode < 400 || er.Response.StatusCode > 499 ||
		er.Response.StatusCode == http.StatusUnprocessableEntity {
		return false
	}

	has := er.Response.Header.Get("X-Oauth-Scopes")

	return has != "" && listsScope(er.Response.Header.Get("X-Accepted-Oauth-Scopes"), scope) && !listsScope(has, scope)
}

func listsScope(list, scope string) bool {
	for s := range strings.SplitSeq(list, ",") {
		if strings.TrimSpace(s) == scope {
			return true
		}
	}

	return false
}
