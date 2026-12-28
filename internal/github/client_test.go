package github_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	gh "github.com/google/go-github/v94/github"

	"github.com/aucampia/checkmuxer/internal/github"
	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/githubfake/githubfaketest"
)

const token = "ghs_test"

func newClient(t *testing.T, fake *githubfake.Server, retry github.RetryTransport) *gh.Client {
	t.Helper()

	if retry.InitialInterval == 0 {
		retry.InitialInterval = time.Millisecond
	}

	client, err := github.NewClient(github.Options{APIURL: fake.URL(), Token: token, Retry: retry})
	if err != nil {
		t.Fatal(err)
	}

	return client
}

func newFake(t *testing.T) *githubfake.Server {
	t.Helper()

	return githubfaketest.New(t, githubfake.Config{Token: token})
}

func createRun(ctx context.Context, client *gh.Client, name string) (*gh.CheckRun, *gh.Response, error) {
	return client.Checks.CreateCheckRun(ctx, "o", "r", gh.CreateCheckRunRequest{
		Name:    name,
		HeadSHA: "abc123",
		Status:  new("in_progress"),
	})
}

func TestCheckRunLifecycle(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	client := newClient(t, fake, github.RetryTransport{})
	ctx := t.Context()

	run, _, err := createRun(ctx, client, "ruff")
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = client.Checks.UpdateCheckRun(ctx, "o", "r", run.GetID(), gh.UpdateCheckRunRequest{
		Name:       new("ruff"),
		Status:     new("completed"),
		Conclusion: new("failure"),
		Output: &gh.CheckRunOutput{
			Title:   new("ruff: failure"),
			Summary: new("Exit code 1."),
			Annotations: []*gh.CheckRunAnnotation{{
				Path: new("a.py"), StartLine: new(3), EndLine: new(3),
				AnnotationLevel: new("failure"), Message: new("E501"),
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	runs := fake.CheckRuns()
	if len(runs) != 1 {
		t.Fatalf("check runs = %d, want 1", len(runs))
	}

	got := runs[0]
	if got.Status != "completed" || got.Conclusion != "failure" || got.HeadSHA != "abc123" || len(got.Annotations) != 1 {
		t.Errorf("check run = %+v", got)
	}
}

func TestBadTokenIsRejected(t *testing.T) {
	t.Parallel()

	fake := newFake(t)

	client, err := github.NewClient(github.Options{APIURL: fake.URL(), Token: "wrong"})
	if err != nil {
		t.Fatal(err)
	}

	_, resp, err := createRun(t.Context(), client, "x")
	if err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("err = %v, resp = %v", err, resp)
	}
}

func TestRetriesServerErrorsAndReplaysTheBody(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	fake.Fail(githubfake.Failure{Method: http.MethodPost, PathPrefix: "/repos/o/r/check-runs", Times: 2, Status: http.StatusBadGateway})

	var retries int

	client := newClient(t, fake, github.RetryTransport{Notify: func(error, time.Duration) { retries++ }})

	if _, _, err := createRun(t.Context(), client, "ruff"); err != nil {
		t.Fatal(err)
	}

	if retries != 2 {
		t.Errorf("retries = %d, want 2", retries)
	}

	reqs := fake.Requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %d, want 3", len(reqs))
	}

	for _, r := range reqs[1:] {
		if !bytes.Equal(r.Body, reqs[0].Body) {
			t.Errorf("retried body %q differs from %q", r.Body, reqs[0].Body)
		}
	}

	if n := len(fake.CheckRuns()); n != 1 {
		t.Errorf("check runs = %d, want 1", n)
	}
}

func TestRetryAfterIsHonoured(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	fake.Fail(githubfake.Failure{PathPrefix: "/repos/", Times: 1, Status: http.StatusTooManyRequests, Header: map[string]string{"Retry-After": "1"}})

	var waits []time.Duration

	client := newClient(t, fake, github.RetryTransport{Notify: func(_ error, d time.Duration) { waits = append(waits, d) }})

	if _, _, err := createRun(t.Context(), client, "x"); err != nil {
		t.Fatal(err)
	}

	if len(waits) != 1 || waits[0] != time.Second {
		t.Errorf("waits = %v, want [1s]", waits)
	}
}

func TestPrimaryRateLimitWaitsForReset(t *testing.T) {
	t.Parallel()

	now := time.Unix(1_800_000_000, 0)
	fake := newFake(t)
	fake.Fail(githubfake.Failure{PathPrefix: "/repos/", Times: 1, Status: http.StatusForbidden, Header: map[string]string{
		"X-RateLimit-Remaining": "0",
		"X-RateLimit-Reset":     strconv.FormatInt(now.Unix()+2, 10),
	}})

	var waits []time.Duration

	client := newClient(t, fake, github.RetryTransport{
		// Half a second short of the reset, which is rounded up.
		Now:    func() time.Time { return now.Add(time.Second / 2) },
		Notify: func(_ error, d time.Duration) { waits = append(waits, d) },
	})

	if _, _, err := createRun(t.Context(), client, "x"); err != nil {
		t.Fatal(err)
	}

	if len(waits) != 1 || waits[0] != 2*time.Second {
		t.Errorf("waits = %v, want [2s]", waits)
	}
}

func TestWaitLongerThanMaxWaitGivesUpAtOnce(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	fake.Fail(githubfake.Failure{PathPrefix: "/repos/", Times: 1, Status: http.StatusForbidden, Header: map[string]string{
		"X-RateLimit-Remaining": "0",
		"X-RateLimit-Reset":     strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10),
	}})

	client := newClient(t, fake, github.RetryTransport{MaxWait: time.Second})

	start := time.Now()

	_, resp, err := createRun(t.Context(), client, "x")
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("err = %v, resp = %v; want GitHub's 403", err, resp)
	}

	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %v; should give up at once", elapsed)
	}

	if n := len(fake.Requests()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestGivesUpWithTheLastResponse(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	fake.Fail(githubfake.Failure{PathPrefix: "/repos/", Times: 1000, Status: http.StatusServiceUnavailable, Body: "try later"})

	client := newClient(t, fake, github.RetryTransport{MaxTries: 3})

	_, resp, err := createRun(t.Context(), client, "x")

	var ghErr *gh.ErrorResponse
	if !errors.As(err, &ghErr) || ghErr.Message != "try later" || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("err = %v; want GitHub's 503 with its message", err)
	}

	if n := len(fake.Requests()); n != 3 {
		t.Errorf("requests = %d, want 3", n)
	}
}

func TestClientErrorsAreNotRetried(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	client := newClient(t, fake, github.RetryTransport{})

	annotations := make([]*gh.CheckRunAnnotation, githubfake.MaxAnnotationsPerRequest+1)
	for i := range annotations {
		annotations[i] = &gh.CheckRunAnnotation{
			Path: new("a.py"), StartLine: new(1), EndLine: new(1),
			AnnotationLevel: new("warning"), Message: new("m"),
		}
	}

	_, resp, err := client.Checks.CreateCheckRun(t.Context(), "o", "r", gh.CreateCheckRunRequest{
		Name: "x", HeadSHA: "abc123",
		Output: &gh.CheckRunOutput{Title: new("t"), Summary: new("s"), Annotations: annotations},
	})
	if err == nil || resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("err = %v; want a 422", err)
	}

	if n := len(fake.Requests()); n != 1 {
		t.Errorf("requests = %d, want 1", n)
	}
}

func TestCancelledContextStopsRetrying(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	fake.Fail(githubfake.Failure{PathPrefix: "/repos/", Times: 1000, Status: http.StatusBadGateway})

	client := newClient(t, fake, github.RetryTransport{InitialInterval: 20 * time.Millisecond})

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	if _, _, err := createRun(ctx, client, "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want the context's deadline", err)
	}
}

func TestSARIFUpload(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	client := newClient(t, fake, github.RetryTransport{})

	var buf bytes.Buffer

	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(`{"runs":[]}`)); err != nil {
		t.Fatal(err)
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	_, _, err := client.CodeScanning.UploadSarif(t.Context(), "o", "r", gh.SarifAnalysis{
		CommitSHA:   "abc123",
		Ref:         "refs/pull/7/head",
		Sarif:       base64.StdEncoding.EncodeToString(buf.Bytes()),
		CheckoutURI: new("file:///work"),
		ToolName:    new("zizmor"),
	})

	// go-github reports UploadSarif's 202 as an AcceptedError.
	var accepted *gh.AcceptedError
	if err != nil && !errors.As(err, &accepted) {
		t.Fatal(err)
	}

	ups := fake.SARIFUploads()
	if len(ups) != 1 || string(ups[0].SARIF) != `{"runs":[]}` || ups[0].CheckoutURI != "file:///work" {
		t.Errorf("uploads = %+v", ups)
	}
}

func TestFakeRejectsMergeRefForSARIF(t *testing.T) {
	t.Parallel()

	fake := newFake(t)
	client := newClient(t, fake, github.RetryTransport{})

	_, resp, err := client.CodeScanning.UploadSarif(t.Context(), "o", "r", gh.SarifAnalysis{
		CommitSHA: "abc123", Ref: "refs/pull/7/merge", Sarif: "x",
	})
	if err == nil || resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("err = %v; want a 422", err)
	}
}

func TestTimeoutCoversTheWaits(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		timeout time.Duration
		wantErr bool
	}{
		{timeout: time.Second, wantErr: true},
		{timeout: 10 * time.Second},
	} {
		fake := newFake(t)
		fake.Fail(githubfake.Failure{PathPrefix: "/repos/", Times: 1, Status: http.StatusTooManyRequests, Header: map[string]string{"Retry-After": "2"}})

		client, err := github.NewClient(github.Options{APIURL: fake.URL(), Token: token, Timeout: tt.timeout})
		if err != nil {
			t.Fatal(err)
		}

		if _, _, err := createRun(t.Context(), client, "x"); (err != nil) != tt.wantErr {
			t.Errorf("timeout %v: err = %v, want an error: %v", tt.timeout, err, tt.wantErr)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDefaultTimeoutCoversTheWaitsAndCapsEachAttempt(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts++
			resp := &http.Response{StatusCode: http.StatusCreated, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: req}

			switch attempts {
			case 1: // hangs
				<-req.Context().Done()

				return nil, req.Context().Err()
			case 2:
				resp.StatusCode = http.StatusTooManyRequests
				resp.Header.Set("Retry-After", "60")
			}

			return resp, nil
		})

		client, err := github.NewClient(github.Options{APIURL: "http://github.invalid", Retry: github.RetryTransport{Base: base}})
		if err != nil {
			t.Fatal(err)
		}

		start := time.Now()

		if _, _, err := createRun(t.Context(), client, "x"); err != nil {
			t.Fatal(err)
		}

		// A 30 s attempt, a short backoff, then the 60 s wait.
		if elapsed := time.Since(start); elapsed < 90*time.Second || elapsed > 95*time.Second || attempts != 3 {
			t.Errorf("took %v in %d attempts, want about 1m30s in 3", elapsed, attempts)
		}
	})
}
