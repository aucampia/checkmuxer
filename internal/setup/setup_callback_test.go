package setup_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/setup"
)

// disconnectGrace is how long a browser's disconnect is given to reach the
// local server, and from there the conversion.
const disconnectGrace = 200 * time.Millisecond

// registration is a Flow waiting for its callback, against a GitHub that
// holds back its answer to the conversion until release is closed.
type registration struct {
	callback    string
	conversions atomic.Int32
	converting  chan struct{}
	release     chan struct{}
	cancel      context.CancelFunc
	app         setup.App
	err         error
	done        chan struct{}
}

func startRegistration(t *testing.T) *registration {
	t.Helper()

	reg := &registration{
		converting: make(chan struct{}, 8),
		release:    make(chan struct{}),
		done:       make(chan struct{}),
	}

	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub takes a code once.
		first := reg.conversions.Add(1) == 1
		reg.converting <- struct{}{}

		select {
		case <-reg.release:
		case <-r.Context().Done():
			return
		}

		if !first {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		if _, err := io.WriteString(w, `{"id":1,"slug":"app","client_id":"client","pem":"key"}`); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(github.Close)

	flow := &setup.Flow{ServerURL: "https://github.invalid", APIURL: github.URL, Name: "app"}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	reg.cancel = cancel

	start, err := flow.Listen(ctx)
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		defer close(reg.done)

		reg.app, reg.err = flow.Wait(ctx)
	}()

	page, err := fetch(t.Context(), start)
	if err != nil {
		t.Fatal(err)
	}

	state := regexp.MustCompile(`state=([0-9a-f]+)`).FindStringSubmatch(page)
	if state == nil {
		t.Fatalf("no state on the start page:\n%s", page)
	}

	reg.callback = start + "callback?" + url.Values{"code": {"code"}, "state": {state[1]}}.Encode()

	return reg
}

func fetch(ctx context.Context, target string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, http.NoBody)
	if err != nil {
		return "", err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}

	body, err := io.ReadAll(resp.Body)

	return string(body), errors.Join(err, resp.Body.Close())
}

// closedTab opens the callback, and closes the tab while the code is being
// converted.
func (reg *registration) closedTab(t *testing.T) {
	t.Helper()

	ctx, closeTab := context.WithCancel(t.Context())
	gone := make(chan struct{})

	go func() {
		defer close(gone)

		if _, err := fetch(ctx, reg.callback); !errors.Is(err, context.Canceled) {
			t.Errorf("the closed tab: got %v", err)
		}
	}()

	<-reg.converting
	closeTab()
	<-gone
	time.Sleep(disconnectGrace)
}

func (reg *registration) wantApp(t *testing.T) {
	t.Helper()

	<-reg.done

	if reg.err != nil || reg.app.PEM != "key" {
		t.Errorf("Wait: got app %+v and error %v, want the app and its key", reg.app, reg.err)
	}

	if n := reg.conversions.Load(); n != 1 {
		t.Errorf("the code was sent %d times, want once", n)
	}
}

func TestAClosedTabKeepsTheAppsKey(t *testing.T) {
	t.Parallel()

	reg := startRegistration(t)
	reg.closedTab(t)
	close(reg.release)
	reg.wantApp(t)
}

func TestAReloadedTabKeepsTheAppsKey(t *testing.T) {
	t.Parallel()

	reg := startRegistration(t)
	reg.closedTab(t)

	type page struct {
		body string
		err  error
	}

	reloaded := make(chan page, 1)

	go func() {
		body, err := fetch(t.Context(), reg.callback)
		reloaded <- page{body, err}
	}()

	time.Sleep(disconnectGrace)
	close(reg.release)
	reg.wantApp(t)

	got := <-reloaded
	if got.err != nil || !regexp.MustCompile(`Registered the GitHub App app\.`).MatchString(got.body) {
		t.Errorf("the reloaded page: got %q and error %v", got.body, got.err)
	}
}

func TestStoppingDuringTheConversionSaysTheAppMayBeRegistered(t *testing.T) {
	t.Parallel()

	reg := startRegistration(t)

	answered := make(chan error, 1)

	go func() {
		_, err := fetch(t.Context(), reg.callback)
		answered <- err
	}()

	<-reg.converting
	reg.cancel()
	<-reg.done

	if err := <-answered; err != nil {
		t.Errorf("the open tab: %v", err)
	}

	if !errors.Is(reg.err, setup.ErrNoCredentials) {
		t.Errorf("Wait: got %v, want ErrNoCredentials", reg.err)
	}
}
