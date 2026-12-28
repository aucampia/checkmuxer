package github_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	gh "github.com/google/go-github/v93/github"

	"github.com/aucampia/checkmuxer/internal/github"
)

const apiURL = "https://api.example"

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func answer(status int, body io.Reader, headers ...string) *http.Response {
	resp := &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body)}
	for pair := range slices.Chunk(headers, 2) {
		resp.Header.Set(pair[0], pair[len(pair)-1])
	}

	return resp
}

// broken is a body that breaks off.
type broken struct{}

var errBroken = errors.New("connection reset")

func (broken) Read([]byte) (int, error) { return 0, errBroken }

// call is one call as the base transport got it.
type call struct{ auth, body string }

// recording answers each call with what answers gives for it, counted from 1.
func recording(calls *[]call, answers func(n int) *http.Response) roundTrip {
	return func(req *http.Request) (*http.Response, error) {
		c := call{auth: req.Header.Get("Authorization")}
		if req.Body != nil {
			data, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}

			c.body = string(data)
		}

		*calls = append(*calls, c)

		return answers(len(*calls)), nil
	}
}

type source struct {
	token, renewed     string
	tokenErr, renewErr error
}

func (s source) Token(context.Context) (string, error) { return s.token, s.tokenErr }

func (s source) Renew(context.Context, string) (string, error) { return s.renewed, s.renewErr }

func httpClient(t *testing.T, opts github.Options) *http.Client {
	t.Helper()

	opts.APIURL = apiURL

	client, err := github.NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}

	return client.Client()
}

func send(t *testing.T, client *http.Client, url string, body io.Reader, edit func(*http.Request)) (int, string, error) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, body)
	if err != nil {
		t.Fatal(err)
	}

	if edit != nil {
		edit(req)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)

	return resp.StatusCode, string(data), err
}

func TestTokenGoesToTheAPIOriginAlone(t *testing.T) {
	t.Parallel()

	var calls []call

	client := httpClient(t, github.Options{
		Token: "static", Auth: source{token: "sourced"},
		Retry: github.RetryTransport{Base: recording(&calls, func(int) *http.Response { return answer(200, strings.NewReader("")) })},
	})

	for _, url := range []string{apiURL + "/a", "http://api.example/a", "https://elsewhere.example/a"} {
		if _, _, err := send(t, client, url, nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	if len(calls) != 3 || calls[0].auth != "Bearer sourced" || calls[1].auth != "" || calls[2].auth != "" {
		t.Errorf("calls = %+v", calls)
	}
}

func TestNoCallWithoutAToken(t *testing.T) {
	t.Parallel()

	var calls []call

	errNoToken := errors.New("gh isn't signed in")
	client := httpClient(t, github.Options{
		Auth:  source{tokenErr: errNoToken},
		Retry: github.RetryTransport{Base: recording(&calls, func(int) *http.Response { return answer(200, strings.NewReader("")) })},
	})

	if _, _, err := send(t, client, apiURL+"/a", nil, nil); !errors.Is(err, errNoToken) || len(calls) != 0 {
		t.Errorf("err = %v, calls %+v", err, calls)
	}
}

func TestReplayingACallRefusedWith401(t *testing.T) {
	t.Parallel()

	errBody := errors.New("no second body")

	for _, tt := range []struct {
		name   string
		source source
		body   io.Reader
		edit   func(*http.Request)
		again  bool
	}{
		{"renewed", source{token: "old", renewed: "new"}, strings.NewReader("data"), nil, true},
		{"no body", source{token: "old", renewed: "new"}, nil, nil, true},
		{"empty body", source{token: "old", renewed: "new"}, http.NoBody, nil, true},
		{"renewal fails", source{token: "old", renewed: "new", renewErr: errBody}, nil, nil, false},
		{"renewed to nothing", source{token: "old"}, nil, nil, false},
		{"same token", source{token: "old", renewed: "old"}, nil, nil, false},
		// A reader http.NewRequest can't rewind.
		{"body read once", source{token: "old", renewed: "new"}, io.MultiReader(strings.NewReader("data")), nil, false},
		{"body can't be had again", source{token: "old", renewed: "new"}, strings.NewReader("data"), func(r *http.Request) {
			r.GetBody = func() (io.ReadCloser, error) { return nil, errBody }
		}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var calls []call

			client := httpClient(t, github.Options{Auth: tt.source, Retry: github.RetryTransport{
				Base: recording(&calls, func(n int) *http.Response {
					if n == 1 {
						return answer(401, strings.NewReader("refused"))
					}

					return answer(200, strings.NewReader("done"))
				}),
			}})

			status, body, err := send(t, client, apiURL+"/a", tt.body, tt.edit)
			if err != nil {
				t.Fatal(err)
			}

			if !tt.again {
				if status != 401 || body != "refused" || len(calls) != 1 {
					t.Errorf("status %d, body %q, calls %+v", status, body, calls)
				}

				return
			}

			if status != 200 || len(calls) != 2 || calls[1].auth != "Bearer new" || calls[1].body != calls[0].body {
				t.Errorf("status %d, calls %+v", status, calls)
			}
		})
	}
}

func TestA401ThatBreaksOffIsAnError(t *testing.T) {
	t.Parallel()

	var calls []call

	client := httpClient(t, github.Options{Auth: source{token: "old", renewed: "new"}, Retry: github.RetryTransport{
		Base: recording(&calls, func(int) *http.Response { return answer(401, broken{}) }),
	}})

	if _, _, err := send(t, client, apiURL+"/a", nil, nil); !errors.Is(err, errBroken) || len(calls) != 1 {
		t.Errorf("err = %v, calls %+v", err, calls)
	}
}

func TestRetries(t *testing.T) {
	t.Parallel()

	errBody := errors.New("no second body")

	for _, tt := range []struct {
		name    string
		status  int
		headers []string
		body    io.Reader
		edit    func(*http.Request)
		calls   int
	}{
		{"504", 504, nil, nil, nil, 2},
		{"empty body", 500, nil, http.NoBody, nil, 2},
		{"Retry-After that isn't a number", 503, []string{"Retry-After", "soon"}, nil, nil, 2},
		{"Retry-After of nothing", 503, []string{"Retry-After", "0"}, nil, nil, 2},
		// Longer than MaxWait, so not waited for.
		{"a long Retry-After", 503, []string{"Retry-After", "3600"}, nil, nil, 1},
		{"body read once", 500, nil, io.MultiReader(strings.NewReader("data")), nil, 1},
		{"body can't be had again", 500, nil, strings.NewReader("data"), func(r *http.Request) {
			r.GetBody = func() (io.ReadCloser, error) { return nil, errBody }
		}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var calls []call

			client := httpClient(t, github.Options{Retry: github.RetryTransport{
				MaxTries: 2, InitialInterval: time.Millisecond,
				Base: recording(&calls, func(int) *http.Response {
					return answer(tt.status, strings.NewReader("down"), tt.headers...)
				}),
			}})

			status, body, err := send(t, client, apiURL+"/a", tt.body, tt.edit)
			if err != nil || status != tt.status || body != "down" || len(calls) != tt.calls {
				t.Errorf("status %d, body %q, err %v, %d calls, want %d", status, body, err, len(calls), tt.calls)
			}
		})
	}
}

func TestAnAnswerThatBreaksOffIsRetried(t *testing.T) {
	t.Parallel()

	// A 5xx's body is read by the retry, a 403's to see if it is a rate limit.
	for _, status := range []int{500, 403} {
		var calls []call

		client := httpClient(t, github.Options{Retry: github.RetryTransport{
			MaxTries: 2, InitialInterval: time.Millisecond,
			Base: recording(&calls, func(int) *http.Response { return answer(status, broken{}) }),
		}})

		if _, _, err := send(t, client, apiURL+"/a", nil, nil); !errors.Is(err, errBroken) || len(calls) != 2 {
			t.Errorf("%d: err = %v, %d calls", status, err, len(calls))
		}
	}
}

func TestStopWhenTheAnswerBreaksOff(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		status  int
		limited bool
	}{{200, false}, {403, false}, {429, true}} {
		var calls []call

		_, limits := github.NewRateLimits(t.Context())
		client := httpClient(t, github.Options{
			Stop: limits, Trace: func(string, int, []byte) {},
			Retry: github.RetryTransport{Base: recording(&calls, func(int) *http.Response { return answer(tt.status, broken{}) })},
		})

		_, _, err := send(t, client, apiURL+"/a", nil, nil)
		if _, limited := errors.AsType[*github.RateLimitError](err); limited != tt.limited || err == nil {
			t.Errorf("%d: err = %v", tt.status, err)
		}

		if !tt.limited && (!errors.Is(err, errBroken) || !strings.Contains(err.Error(), "POST /a: reading the answer")) {
			t.Errorf("%d: err = %v", tt.status, err)
		}
	}
}

func TestRateLimitsWithoutAKeeper(t *testing.T) {
	t.Parallel()

	rl := &github.RateLimitError{Call: "GET /a"}

	var none *github.RateLimits
	none.Keep(rl)

	if err := none.Err(); err != nil {
		t.Errorf("Err of no RateLimits = %v", err)
	}

	if err := none.Report(rl); !errors.Is(err, rl) {
		t.Errorf("Report to no RateLimits = %v", err)
	}

	var zero github.RateLimits
	zero.Keep(rl)

	if err := zero.Report(&github.RateLimitError{Call: "GET /b"}); !errors.Is(err, rl) {
		t.Errorf("Report to the zero RateLimits = %v", err)
	}
}

func TestCallErrorReplacesOnlyARateLimitsCancellation(t *testing.T) {
	t.Parallel()

	other := errors.New("other")

	ctx, limits := github.NewRateLimits(t.Context())
	limits.Keep(&github.RateLimitError{Call: "GET /a"})

	if err := github.CallError(ctx, other); !errors.Is(err, other) {
		t.Errorf("CallError of another error = %v", err)
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	if err := github.CallError(cancelled, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("CallError without a rate limit = %v", err)
	}
}

func TestA429WithAnUnusableRetryAfterIsStillARateLimit(t *testing.T) {
	t.Parallel()

	var calls []call

	_, limits := github.NewRateLimits(t.Context())
	client := httpClient(t, github.Options{Stop: limits, Retry: github.RetryTransport{
		Base: recording(&calls, func(int) *http.Response { return answer(429, strings.NewReader(""), "Retry-After", "0") }),
	}})

	_, _, err := send(t, client, apiURL+"/a", nil, nil)
	if rl, ok := errors.AsType[*github.RateLimitError](err); !ok || !rl.Until.IsZero() {
		t.Errorf("err = %v", err)
	}
}

func TestStatusAndScopeOfOtherErrors(t *testing.T) {
	t.Parallel()

	scoped := func(status int) error {
		header := http.Header{}
		header.Set("X-Oauth-Scopes", "repo")
		header.Set("X-Accepted-Oauth-Scopes", "admin:org")

		return &gh.ErrorResponse{Response: &http.Response{StatusCode: status, Header: header}}
	}

	if status := github.Status(&gh.ErrorResponse{}); status != 0 {
		t.Errorf("Status without a response = %d", status)
	}

	if !github.NeedsScope(scoped(403), "admin:org") {
		t.Error("a 403 lacking the scope doesn't need it")
	}

	for _, err := range []error{&gh.ErrorResponse{}, scoped(302), scoped(422), scoped(500)} {
		if github.NeedsScope(err, "admin:org") {
			t.Errorf("NeedsScope(%#v)", err)
		}
	}
}

func TestCallsCarryTheUserAgentGiven(t *testing.T) {
	t.Parallel()

	var agent string

	client := httpClient(t, github.Options{Retry: github.RetryTransport{Base: roundTrip(func(req *http.Request) (*http.Response, error) {
		agent = req.UserAgent()

		return answer(200, strings.NewReader("{}")), nil
	})}})

	api, err := github.NewClient(github.Options{APIURL: apiURL, UserAgent: "checkmuxer/1", Retry: github.RetryTransport{Base: client.Transport}})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := api.Apps.Get(t.Context(), ""); err != nil || agent != "checkmuxer/1" {
		t.Errorf("User-Agent = %q, %v", agent, err)
	}
}

func TestNewClientRefusesAnAPIURLItCantParse(t *testing.T) {
	t.Parallel()

	if _, err := github.NewClient(github.Options{APIURL: "http://%zz"}); err == nil {
		t.Error("no error")
	}
}
