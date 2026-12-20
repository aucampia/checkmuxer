package cli

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
)

// signingSession is a session whose calls go to apiURL, with a key to sign
// calls as the app with.
func signingSession(ctx context.Context, t *testing.T, apiURL string) (*appSession, *ghapp.Key) {
	t.Helper()

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	key, err := ghapp.ParseKey(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}), "")
	if err != nil {
		t.Fatal(err)
	}

	ctx, limits := github.NewRateLimits(ctx)

	return &appSession{ctx: ctx, limits: limits, host: defaultHost, apiURL: apiURL, gh: &ghRunner{}}, key
}

func TestSignedCallFailsOnAnAnswerCutShort(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// The connection closes before any of the body arrives.
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	s, key := signingSession(t.Context(), t, srv.URL)

	if inst, _, err := s.installationAsApp(s.ctx, "Iv23test", key, "octo", "tools"); err == nil {
		t.Errorf("installation = %+v, with no error", inst)
	}
}

func TestSignedCallsStopAtARateLimit(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)

		w.Header().Set("X-Ratelimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)

	s, key := signingSession(t.Context(), t, srv.URL)

	_, first := s.getAppAs(s.ctx, "Iv23test", key)
	if _, ok := errors.AsType[*github.RateLimitError](first); !ok {
		t.Fatalf("GET /app = %v, want a rate limit", first)
	}

	if !errors.Is(s.limits.Err(), first) || !errors.Is(context.Cause(s.ctx), first) {
		t.Errorf("kept %v, cancelled with %v; want %v", s.limits.Err(), context.Cause(s.ctx), first)
	}

	// The next call, and a change, are refused with the first rate limit,
	// without being made.
	if _, _, err := s.installationAsApp(s.ctx, "Iv23test", key, "octo", "tools"); !errors.Is(err, first) {
		t.Errorf("installation = %v, want %v", err, first)
	}

	s.apply = true
	if err := s.apiChange(deleteSecret("octo/tools")); !errors.Is(err, first) {
		t.Errorf("change = %v, want %v", err, first)
	}

	if n := calls.Load(); n != 1 {
		t.Errorf("GitHub got %d calls, want 1", n)
	}
}

func TestSignedCallKeepsARateLimitWhoseAnswerBreaksOff(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		header map[string]string
		body   string
	}{
		{name: "said by the headers", header: map[string]string{"X-Ratelimit-Remaining": "0"}},
		{name: "said by the part of the body that came", body: `{"message": "You have exceeded a secondary rate limit`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				// The connection closes before the whole body arrives.
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}

				w.Header().Set("Content-Length", "1000")
				w.WriteHeader(http.StatusForbidden)
				if _, err := io.WriteString(w, tt.body); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(srv.Close)

			s, key := signingSession(t.Context(), t, srv.URL)

			_, err := s.getAppAs(s.ctx, "Iv23test", key)
			if _, ok := errors.AsType[*github.RateLimitError](err); !ok {
				t.Errorf("GET /app = %v, want a rate limit", err)
			}

			if s.limits.Err() == nil {
				t.Error("the rate limit isn't kept")
			}
		})
	}
}

func TestAPIChangeLine(t *testing.T) {
	t.Parallel()

	key := &ghapp.Key{Fingerprint: "SHA256:abc"}

	for _, tt := range []struct {
		change *apiChange
		host   string
		want   string
	}{
		{
			setRepoVariable("octo/tools", varSlug, "checkmuxer-octo"), defaultHost,
			"gh api --method POST repos/octo/tools/actions/variables -f name=CHECKMUXER_APP_SLUG -f value=checkmuxer-octo",
		},
		{
			setRepoSecret("octo/tools", key), "ghe.example",
			"GH_HOST=ghe.example gh api --method PUT repos/octo/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY " +
				"-f encrypted_value=<private key SHA256:abc, encrypted> -f key_id=<public-key-id>",
		},
		{
			setOrgSecret("acme", &ghapp.Key{}, visibilitySelected, nil), defaultHost,
			"gh api --method PUT orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY -f visibility=selected -F 'selected_repository_ids[]' " +
				"-f encrypted_value=<the new private key, encrypted> -f key_id=<public-key-id>",
		},
		{
			selectOrgSecretRepos("acme", []int64{201, 202}), defaultHost,
			"gh api --method PUT orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY/repositories " +
				"-F 'selected_repository_ids[]=201' -F 'selected_repository_ids[]=202'",
		},
		{
			writeOrgVariable("acme", varID, "11", visibilityAll, true), defaultHost,
			"gh api --method PATCH orgs/acme/actions/variables/CHECKMUXER_APP_ID -f name=CHECKMUXER_APP_ID -f value=11 -f visibility=all",
		},
		{
			selectRepo("acme", kindVariables, varID, 201, false), defaultHost,
			"gh api --method DELETE orgs/acme/actions/variables/CHECKMUXER_APP_ID/repositories/201",
		},
		{deleteSecret("acme"), defaultHost, "gh api --method DELETE orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY"},
		{
			setOrgVariableValue("acme", varSlug, ""), defaultHost,
			"gh api --method PATCH orgs/acme/actions/variables/CHECKMUXER_APP_SLUG -f name=CHECKMUXER_APP_SLUG -f value=",
		},
	} {
		if got := tt.change.String(tt.host); got != tt.want {
			t.Errorf("got  %s\nwant %s", got, tt.want)
		}
	}
}

// TestVerboseLeavesOutTheInstallationToken: with --verbose, the calls signed
// as the app and as the installation are traced without their answers,
// which hold the installation's token.
func TestVerboseLeavesOutTheInstallationToken(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := `{"total_count":1,"repositories":[{"full_name":"octo/tools"}]}`
		if r.URL.Path == "/app/installations/7/access_tokens" {
			w.WriteHeader(http.StatusCreated)

			body = `{"token":"ghs_secret_token"}`
		}

		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)

	s, key := signingSession(t.Context(), t, srv.URL)
	s.flags.Verbose = true

	var trace []string

	s.gh.trace = func(line string) { trace = append(trace, line) }

	client, err := s.appClient("Iv23test", key)
	if err != nil {
		t.Fatal(err)
	}

	if repos, err := s.installationRepos(client, 7); err != nil || len(repos) != 1 {
		t.Fatalf("installationRepos = %v, %v", repos, err)
	}

	if len(trace) != 2 {
		t.Errorf("traced %q, want the two calls", trace)
	}

	for _, line := range trace {
		if strings.Contains(line, "ghs_secret_token") {
			t.Errorf("traced the token: %s", line)
		}
	}
}
