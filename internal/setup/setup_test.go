package setup_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	gh "github.com/google/go-github/v94/github"

	"github.com/aucampia/checkmuxer/internal/github"
	"github.com/aucampia/checkmuxer/internal/setup"
)

const converted = `{"id":5,"slug":"cm","client_id":"Iv1","pem":"KEY"}`

type answer struct {
	app setup.App
	err error
}

func get(t *testing.T, target string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}

	return res.StatusCode, string(body)
}

// start listens and serves f, returning its URL, the state the start page
// sends to GitHub, the page, and what Wait returns.
func start(t *testing.T, f *setup.Flow) (string, string, string, <-chan answer) {
	t.Helper()

	base, err := f.Listen(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan answer, 1)

	go func() {
		app, err := f.Wait(t.Context())
		done <- answer{app, err}
	}()

	_, page := get(t, base)

	m := regexp.MustCompile(`state=([0-9a-f]+)`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no state in %s", page)
	}

	return base, m[1], page, done
}

// conversions answers the manifest conversion.
func conversions(t *testing.T, status int, header map[string]string, body string) string {
	t.Helper()

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}

		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(s.Close)

	return s.URL
}

func TestStartPagePostsToTheOwnersSettings(t *testing.T) {
	t.Parallel()

	for org, want := range map[string]string{
		"":    "https://github.example/settings/apps/new?state=",
		"a b": "https://github.example/organizations/a%20b/settings/apps/new?state=",
	} {
		f := &setup.Flow{ServerURL: "https://github.example", APIURL: conversions(t, http.StatusCreated, nil, converted), Org: org, Name: "cm"}
		base, state, page, done := start(t, f)

		if !strings.Contains(page, `action="`+want+state) {
			t.Errorf("org %q: page = %s, want it to post to %s", org, page, want)
		}

		get(t, base+"callback?code=c&state="+state)
		<-done
	}
}

func TestCallbackSwapsTheCodeForTheApp(t *testing.T) {
	t.Parallel()

	f := &setup.Flow{APIURL: conversions(t, http.StatusCreated, nil, converted), Name: "cm"}
	base, state, _, done := start(t, f)

	for _, query := range []string{"code=c&state=wrong", "state=" + state} {
		if status, _ := get(t, base+"callback?"+query); status != http.StatusBadRequest {
			t.Errorf("callback?%s = %d, want 400", query, status)
		}
	}

	status, page := get(t, base+"callback?code=c&state="+url.QueryEscape(state))
	if status != http.StatusOK || !strings.Contains(page, "Registered the GitHub App cm.") {
		t.Errorf("callback = %d %s", status, page)
	}

	got := <-done
	if want := (setup.App{ID: 5, Slug: "cm", ClientID: "Iv1", PEM: "KEY"}); got.err != nil || got.app != want {
		t.Errorf("Wait = %+v, %v, want %+v", got.app, got.err, want)
	}
}

func TestConversionFails(t *testing.T) {
	t.Parallel()

	later := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)

	tests := []struct {
		name      string
		status    int
		header    map[string]string
		body      string
		rateLimit bool
		// lifts says whether the error says when the limit lifts.
		lifts bool
	}{
		{"refused", http.StatusUnprocessableEntity, nil, `{}`, false, false},
		{"no slug", http.StatusCreated, nil, `{"client_id":"Iv1","pem":"KEY"}`, false, false},
		{"no client id", http.StatusCreated, nil, `{"slug":"cm","pem":"KEY"}`, false, false},
		{"no key", http.StatusCreated, nil, `{"slug":"cm","client_id":"Iv1"}`, false, false},
		{"a spent rate limit", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": later}, `{}`, true, true},
		{
			"a secondary rate limit", http.StatusForbidden, map[string]string{"Retry-After": "3600"},
			`{"message":"You have exceeded a secondary rate limit","documentation_url":"https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits"}`,
			true, true,
		},
		{
			"a secondary rate limit with the primary limit's reset", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "4999", "X-RateLimit-Reset": later},
			`{"documentation_url":"https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits"}`,
			true, false,
		},
		{"too many requests", http.StatusTooManyRequests, map[string]string{"Retry-After": "3600"}, `{}`, true, true},
		{"a 403 with Retry-After alone", http.StatusForbidden, map[string]string{"Retry-After": "3600"}, `{}`, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := &setup.Flow{APIURL: conversions(t, tt.status, tt.header, tt.body), Name: "cm"}
			base, state, _, done := start(t, f)

			if _, page := get(t, base+"callback?code=c&state="+state); !strings.Contains(page, "the terminal says why") {
				t.Errorf("page = %s", page)
			}

			got := <-done
			if !errors.Is(got.err, setup.ErrNoCredentials) {
				t.Fatalf("err = %v, want ErrNoCredentials", got.err)
			}

			limit, ok := errors.AsType[*github.RateLimitError](got.err)
			if ok != tt.rateLimit {
				t.Fatalf("err = %v, rate limit = %v, want %v", got.err, ok, tt.rateLimit)
			}

			if ok && tt.lifts == limit.Until.IsZero() {
				t.Errorf("until = %v, want one: %v", limit.Until, tt.lifts)
			}
		})
	}
}

// Not through the server: the conversion waits a minute on a rate limit that
// doesn't say when it lifts.
func TestATooManyRequestsWithoutRetryAfter(t *testing.T) {
	t.Parallel()

	err := &gh.ErrorResponse{Response: &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{}}}
	if until, ok := setup.RateLimited(err); !ok || !until.IsZero() {
		t.Errorf("RateLimited = %v, %v, want a rate limit without a time", until, ok)
	}
}

func TestBadAPIURL(t *testing.T) {
	t.Parallel()

	base, state, _, done := start(t, &setup.Flow{APIURL: "://", Name: "cm"})
	get(t, base+"callback?code=c&state="+state)

	if got := <-done; got.err == nil {
		t.Errorf("Wait = %+v, want an error", got.app)
	}
}

func TestWaitGivesUp(t *testing.T) {
	t.Parallel()

	f := &setup.Flow{Name: "cm"}
	if _, err := f.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := f.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Wait = %v, want canceled", err)
	}

	// The server Wait stopped closed the listener, so it can't serve again.
	if _, err := f.Wait(t.Context()); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("second Wait = %v, want the listener's error", err)
	}
}
