package github_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gh "github.com/google/go-github/v94/github"

	"github.com/aucampia/checkmuxer/internal/github"
)

// server is GitHub answering each call with answer, counting the calls.
func server(t *testing.T, answer func(w http.ResponseWriter, r *http.Request, call int32)) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(w, r, calls.Add(1))
	}))
	t.Cleanup(srv.Close)

	return srv, &calls
}

// attemptTimeout cuts short an attempt that hangs, and leaves one that GitHub
// answers time to finish, even under -race on a busy machine. slowly is
// longer, for a token or a renewal slower than an attempt.
const (
	attemptTimeout = time.Second
	slowly         = attemptTimeout + 200*time.Millisecond
)

func TestRateLimitsKeepsTheFirst(t *testing.T) {
	t.Parallel()

	var none *github.RateLimits
	if err := none.Err(); err != nil {
		t.Errorf("nil Err = %v", err)
	}

	_, limits := github.NewRateLimits(t.Context())
	first := &github.RateLimitError{Call: "first"}

	if err := limits.Report(first); !errors.Is(err, first) {
		t.Errorf("Report(first) = %v", err)
	}

	if err := limits.Report(&github.RateLimitError{Call: "second"}); !errors.Is(err, first) {
		t.Errorf("Report(second) = %v, want the first", err)
	}
}

func TestStopKeepsARateLimitAndRefusesEveryCallAfterIt(t *testing.T) {
	t.Parallel()

	date := time.Now().Add(time.Hour).UTC().Truncate(time.Second)

	for _, tt := range []struct {
		name   string
		status int
		header map[string]string
		body   string
		// until, when set, is when the limit is to lift.
		until   time.Time
		untimed bool
	}{
		{name: "spent", status: http.StatusForbidden, header: map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "1800000000"}},
		{name: "spent, with a reset of 0", status: http.StatusForbidden, header: map[string]string{"X-Ratelimit-Remaining": "0", "X-Ratelimit-Reset": "0"}, untimed: true},
		{name: "secondary, by Retry-After", status: http.StatusForbidden, header: map[string]string{"Retry-After": "60"}},
		{name: "secondary, by a Retry-After date", status: http.StatusForbidden, header: map[string]string{"Retry-After": date.Format(http.TimeFormat)}, until: date},
		{name: "secondary, by an unreadable Retry-After", status: http.StatusForbidden, header: map[string]string{"Retry-After": "soon"}, untimed: true},
		{name: "secondary, by its message", status: http.StatusForbidden, body: `{"message":"You have exceeded a secondary rate limit"}`},
		{name: "secondary, as abuse detection", status: http.StatusForbidden, body: `{"message":"You have triggered an abuse detection mechanism and have been temporarily blocked from content creation."}`},
		{name: "429", status: http.StatusTooManyRequests},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, calls := server(t, func(w http.ResponseWriter, _ *http.Request, _ int32) {
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}

				w.WriteHeader(tt.status)

				if _, err := w.Write([]byte(tt.body)); err != nil {
					t.Error(err)
				}
			})

			ctx, limits := github.NewRateLimits(t.Context())

			client, err := github.NewClient(github.Options{APIURL: srv.URL + "/api/v3", Token: "gho_x", Stop: limits})
			if err != nil {
				t.Fatal(err)
			}

			_, _, err = client.Users.Get(ctx, "octo")

			first, ok := errors.AsType[*github.RateLimitError](github.CallError(ctx, err))
			if !ok || first.Call != "GET /users/octo" {
				t.Fatalf("Get = %v, want a rate limit on GET /users/octo", github.CallError(ctx, err))
			}

			if (tt.untimed || !tt.until.IsZero()) && !first.Until.Equal(tt.until) {
				t.Errorf("until = %v, want %v", first.Until, tt.until)
			}

			if !errors.Is(limits.Err(), first) || !errors.Is(context.Cause(ctx), first) {
				t.Errorf("kept %v, cancelled with %v; want %v", limits.Err(), context.Cause(ctx), first)
			}

			// The next call is refused, even under a context the rate limit
			// didn't cancel, without being made.
			if _, _, err := client.Users.Get(t.Context(), "octo"); !errors.Is(err, first) {
				t.Errorf("the next Get = %v, want %v", err, first)
			}

			if n := calls.Load(); n != 1 {
				t.Errorf("GitHub got %d calls, want 1", n)
			}
		})
	}
}

func TestStopMakesEachCallOnce(t *testing.T) {
	t.Parallel()

	srv, calls := server(t, func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusBadGateway)
	})

	_, limits := github.NewRateLimits(t.Context())

	client, err := github.NewClient(github.Options{APIURL: srv.URL, Token: "gho_x", Stop: limits})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := client.Users.Get(t.Context(), "octo"); github.Status(err) != http.StatusBadGateway {
		t.Errorf("Get = %v, want a 502", err)
	}

	if n := calls.Load(); n != 1 || limits.Err() != nil {
		t.Errorf("GitHub got %d calls, and the rate limit kept is %v; want 1 and none", n, limits.Err())
	}
}

func TestStopTracesEachCallUnderTheAPI(t *testing.T) {
	t.Parallel()

	srv, _ := server(t, func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.Header().Set("Content-Type", "application/json")

		if _, err := w.Write([]byte(`{"login":"octo"}`)); err != nil {
			t.Error(err)
		}
	})

	var lines []string

	_, limits := github.NewRateLimits(t.Context())

	client, err := github.NewClient(github.Options{
		APIURL: srv.URL + "/api/v3/", Token: "gho_x", Stop: limits,
		Trace: func(call string, status int, body []byte) {
			lines = append(lines, call+" "+http.StatusText(status)+" "+string(body))
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	u, _, err := client.Users.Get(t.Context(), "octo")
	if err != nil || u.GetLogin() != "octo" {
		t.Fatalf("Get = %v, %v", u, err)
	}

	if want := []string{`GET /users/octo OK {"login":"octo"}`}; strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("traced %q, want %q", lines, want)
	}
}

// tokens is a TokenSource whose token gh has refreshed once it was first
// read.
type tokens struct {
	mu      sync.Mutex
	current string
	next    string
	renewed int
}

func (s *tokens) Token(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.current, nil
}

func (s *tokens) Renew(_ context.Context, refused string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.renewed++

	if s.current == refused && s.next != "" {
		s.current = s.next
	}

	return s.current, nil
}

func TestARefusedTokenIsRenewedOnce(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		next      string
		wantCalls int32
		wantErr   bool
	}{
		{name: "gh refreshed it", next: "gho_new", wantCalls: 2},
		{name: "gh has no other", next: "", wantCalls: 1, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, calls := server(t, func(w http.ResponseWriter, r *http.Request, _ int32) {
				if r.Header.Get("Authorization") != "Bearer gho_new" {
					w.WriteHeader(http.StatusUnauthorized)

					return
				}

				if _, err := w.Write([]byte(`{"login":"octo"}`)); err != nil {
					t.Error(err)
				}
			})

			_, limits := github.NewRateLimits(t.Context())
			source := &tokens{current: "gho_old", next: tt.next}

			client, err := github.NewClient(github.Options{APIURL: srv.URL, Auth: source, Stop: limits})
			if err != nil {
				t.Fatal(err)
			}

			_, _, err = client.Users.Get(t.Context(), "octo")
			if (err != nil) != tt.wantErr || (err != nil && github.Status(err) != http.StatusUnauthorized) {
				t.Errorf("Get = %v, want an error: %v", err, tt.wantErr)
			}

			if n := calls.Load(); n != tt.wantCalls || source.renewed != 1 {
				t.Errorf("GitHub got %d calls, and the token was renewed %d times; want %d and 1", n, source.renewed, tt.wantCalls)
			}
		})
	}
}

func TestTimeoutsPerPolicy(t *testing.T) {
	t.Parallel()

	_, limits := github.NewRateLimits(t.Context())

	for _, tt := range []struct {
		name string
		opts github.Options
		want time.Duration
	}{
		// Long enough for the longest wait the retries take, and a call
		// after it.
		{name: "wait", opts: github.Options{}, want: 2*time.Minute + time.Minute + 30*time.Second},
		{name: "wait, with its own limits", opts: github.Options{Retry: github.RetryTransport{MaxElapsed: time.Minute, MaxWait: 5 * time.Second}}, want: time.Minute + 5*time.Second + 30*time.Second},
		// Each attempt is cut short below the token, which may take as long
		// as gh's refresh.
		{name: "stop", opts: github.Options{Stop: limits}, want: 0},
		{name: "given", opts: github.Options{Timeout: time.Second}, want: time.Second},
	} {
		tt.opts.APIURL = "https://api.github.com"

		client, err := github.NewClient(tt.opts)
		if err != nil {
			t.Fatal(err)
		}

		if got := client.Client().Timeout; got != tt.want {
			t.Errorf("%s: timeout = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestEachAttemptIsCutShort(t *testing.T) {
	t.Parallel()

	srv, calls := server(t, func(w http.ResponseWriter, r *http.Request, call int32) {
		if call == 1 {
			<-r.Context().Done()

			return
		}

		if _, err := w.Write([]byte(`{"login":"octo"}`)); err != nil {
			t.Error(err)
		}
	})

	client, err := github.NewClient(github.Options{
		APIURL: srv.URL,
		Retry:  github.RetryTransport{AttemptTimeout: attemptTimeout, InitialInterval: time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := client.Users.Get(t.Context(), "octo"); err != nil || calls.Load() != 2 {
		t.Errorf("Get = %v after %d calls, want a success after 2", err, calls.Load())
	}
}

// slowToken is a token that takes a while, as gh's does while it refreshes.
type slowToken time.Duration

func (d slowToken) Token(ctx context.Context) (string, error) {
	select {
	case <-time.After(time.Duration(d)):
		return "gho_x", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestStopCutsTheCallShortButNotTheToken(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		hang    bool
		wantErr bool
	}{
		{name: "a token slower than the call's timeout"},
		{name: "a call that hangs", hang: true, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, _ := server(t, func(w http.ResponseWriter, r *http.Request, _ int32) {
				if tt.hang {
					<-r.Context().Done()

					return
				}

				if _, err := w.Write([]byte(`{"login":"octo"}`)); err != nil {
					t.Error(err)
				}
			})

			_, limits := github.NewRateLimits(t.Context())

			client, err := github.NewClient(github.Options{
				APIURL: srv.URL, Auth: slowToken(slowly), Stop: limits,
				Retry: github.RetryTransport{AttemptTimeout: attemptTimeout},
			})
			if err != nil {
				t.Fatal(err)
			}

			if _, _, err := client.Users.Get(t.Context(), "octo"); (err != nil) != tt.wantErr {
				t.Errorf("Get = %v, want an error: %v", err, tt.wantErr)
			}
		})
	}
}

func TestASecondaryRateLimitWaitsAMinute(t *testing.T) {
	t.Parallel()

	srv, calls := server(t, func(w http.ResponseWriter, _ *http.Request, _ int32) {
		w.WriteHeader(http.StatusForbidden)

		if _, err := w.Write([]byte(`{"message":"You have exceeded a secondary rate limit"}`)); err != nil {
			t.Error(err)
		}
	})

	// A minute is longer than MaxWait, so the client gives up at once
	// rather than retrying sooner. Were it to wait, Notify would cancel the
	// call, so that the test fails without sleeping the minute.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	client, err := github.NewClient(github.Options{APIURL: srv.URL, Retry: github.RetryTransport{
		InitialInterval: time.Millisecond, MaxWait: 59 * time.Second,
		Notify: func(error, time.Duration) { cancel() },
	}})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := client.Users.Get(ctx, "octo"); github.Status(err) != http.StatusForbidden || calls.Load() != 1 {
		t.Errorf("Get = %v after %d calls, want the 403 after 1", err, calls.Load())
	}
}

func TestNeedsScope(t *testing.T) {
	t.Parallel()

	refusal := func(status int, accepted, has string) error {
		h := http.Header{}
		h.Set("X-Accepted-Oauth-Scopes", accepted)
		h.Set("X-Oauth-Scopes", has)

		return &gh.ErrorResponse{Response: &http.Response{StatusCode: status, Header: h}}
	}

	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "lacks it", err: refusal(http.StatusForbidden, "admin:org", "repo, workflow"), want: true},
		{name: "404 lacking it", err: refusal(http.StatusNotFound, "admin:org, repo", "repo"), want: true},
		{name: "has it", err: refusal(http.StatusForbidden, "admin:org", "admin:org, repo")},
		{name: "a token without scopes", err: refusal(http.StatusForbidden, "admin:org", "")},
		{name: "not accepted", err: refusal(http.StatusForbidden, "repo", "workflow")},
		{name: "422", err: refusal(http.StatusUnprocessableEntity, "admin:org", "repo")},
		{name: "not GitHub's answer", err: errors.New("admin:org")},
	} {
		if got := github.NeedsScope(tt.err, "admin:org"); got != tt.want {
			t.Errorf("%s: NeedsScope = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestTheTokenGoesToTheAPIAlone(t *testing.T) {
	t.Parallel()

	var elsewhere atomic.Value

	other, _ := server(t, func(w http.ResponseWriter, r *http.Request, _ int32) {
		elsewhere.Store(r.Header.Get("Authorization"))

		if _, err := w.Write([]byte(`{"login":"octo"}`)); err != nil {
			t.Error(err)
		}
	})

	api, _ := server(t, func(w http.ResponseWriter, r *http.Request, _ int32) {
		if r.Header.Get("Authorization") != "Bearer gho_x" {
			t.Errorf("the API got Authorization %q", r.Header.Get("Authorization"))
		}

		http.Redirect(w, r, other.URL+"/users/octo", http.StatusFound)
	})

	_, limits := github.NewRateLimits(t.Context())

	client, err := github.NewClient(github.Options{APIURL: api.URL, Auth: &tokens{current: "gho_x"}, Stop: limits})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := client.Users.Get(t.Context(), "octo"); err != nil {
		t.Fatal(err)
	}

	if got, _ := elsewhere.Load().(string); got != "" {
		t.Errorf("another origin got Authorization %q", got)
	}
}

// slowRenewal is gh's token, refreshed slowly once GitHub refuses it.
type slowRenewal struct{ tokens }

func (s *slowRenewal) Renew(ctx context.Context, refused string) (string, error) {
	select {
	case <-time.After(slowly):
	case <-ctx.Done():
		return "", ctx.Err()
	}

	return s.tokens.Renew(ctx, refused)
}

func TestARenewalSlowerThanTheCallsTimeoutStillMakesItAgain(t *testing.T) {
	t.Parallel()

	refusal := []byte(`{"message":"Bad credentials","padding":"` + strings.Repeat("x", 1<<20) + `"}`)

	srv, calls := server(t, func(w http.ResponseWriter, r *http.Request, _ int32) {
		if r.Header.Get("Authorization") != "Bearer gho_new" {
			w.WriteHeader(http.StatusUnauthorized)

			if _, err := w.Write(refusal); err != nil {
				t.Log(err)
			}

			return
		}

		if _, err := w.Write([]byte(`{"login":"octo"}`)); err != nil {
			t.Error(err)
		}
	})

	_, limits := github.NewRateLimits(t.Context())
	source := &slowRenewal{current: "gho_old", next: "gho_new"}

	client, err := github.NewClient(github.Options{
		APIURL: srv.URL, Auth: source, Stop: limits,
		Retry: github.RetryTransport{AttemptTimeout: attemptTimeout},
	})
	if err != nil {
		t.Fatal(err)
	}

	if u, _, err := client.Users.Get(t.Context(), "octo"); err != nil || u.GetLogin() != "octo" || calls.Load() != 2 {
		t.Errorf("Get = %v, %v after %d calls; want octo after 2", u, err, calls.Load())
	}
}
