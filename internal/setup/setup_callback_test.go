package setup_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/setup"
)

// patience is the longest a test waits for what should happen.
const patience = 10 * time.Second

// client makes a connection for each request, as the listener tells requests
// apart by it.
var client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

type listener struct {
	net.Listener

	accepted chan *conn
}

func (l *listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}

	seen := &conn{Conn: c, serving: make(chan struct{}), gone: make(chan struct{})}
	l.accepted <- seen

	return seen, nil
}

// conn closes serving once the server calls the handler, and gone once a read
// fails, as when the browser disconnects.
type conn struct {
	net.Conn

	serving, gone         chan struct{}
	servingOnce, goneOnce sync.Once
}

func (c *conn) Read(b []byte) (int, error) {
	// net/http reads a single byte, to see the browser leave, as it calls the
	// handler; a request read before that is dropped if the server stops.
	if len(b) == 1 {
		c.servingOnce.Do(func() { close(c.serving) })
	}

	n, err := c.Conn.Read(b)
	if err != nil {
		c.goneOnce.Do(func() { close(c.gone) })
	}

	return n, err
}

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()

	select {
	case v := <-ch:
		return v
	case <-time.After(patience):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// registration is a Flow waiting for its callback, against a GitHub that
// holds back its answer to the conversion until release is closed.
type registration struct {
	callback    string
	accepted    chan *conn
	conversions atomic.Int32
	refuse      atomic.Bool
	converting  chan struct{}
	release     chan struct{}
	cancel      context.CancelFunc
	abort       chan context.CancelFunc
	listener    net.Listener
	app         setup.App
	err         error
	done        chan struct{}
}

func startRegistration(t *testing.T) *registration {
	t.Helper()

	reg := &registration{
		accepted:   make(chan *conn, 8),
		converting: make(chan struct{}, 8),
		release:    make(chan struct{}),
		done:       make(chan struct{}),
		abort:      make(chan context.CancelFunc, 1),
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

		if !first || reg.refuse.Load() {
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
	flow.Exchanging = func(abort context.CancelFunc) func() {
		reg.abort <- abort
		return func() {}
	}

	ctx, cancel := context.WithTimeout(t.Context(), patience)
	t.Cleanup(cancel)
	reg.cancel = cancel

	start, err := flow.Listen(ctx)
	if err != nil {
		t.Fatal(err)
	}

	flow.WrapListener(func(l net.Listener) net.Listener {
		reg.listener = l
		return &listener{Listener: l, accepted: reg.accepted}
	})

	go func() {
		defer close(reg.done)

		reg.app, reg.err = flow.Wait(ctx)
	}()

	page, err := fetch(t.Context(), start)
	if err != nil {
		t.Fatal(err)
	}

	await(t, reg.accepted, "the start page's connection")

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

	resp, err := client.Do(req)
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

	tab := await(t, reg.accepted, "the callback's connection")
	await(t, reg.converting, "the conversion")
	closeTab()
	await(t, gone, "the closed tab")
	await(t, tab.gone, "the server to see the tab close")
}

func (reg *registration) wantApp(t *testing.T) {
	t.Helper()

	await(t, reg.done, "Wait to return")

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

	await(t, await(t, reg.accepted, "the reload's connection").serving, "the reload's request")
	close(reg.release)
	reg.wantApp(t)

	got := await(t, reloaded, "the reloaded page")
	if got.err != nil || !regexp.MustCompile(`Registered the GitHub App app\.`).MatchString(got.body) {
		t.Errorf("the reloaded page: got %q and error %v", got.body, got.err)
	}
}

func TestAFailedConversionLeavesTheCodeOutOfTheError(t *testing.T) {
	t.Parallel()

	reg := startRegistration(t)
	reg.refuse.Store(true)
	close(reg.release)

	if _, err := fetch(t.Context(), strings.Replace(reg.callback, "code=code", "code=s3cr3t", 1)); err != nil {
		t.Fatal(err)
	}

	await(t, reg.done, "Wait to return")

	if !errors.Is(reg.err, setup.ErrNoCredentials) || strings.Contains(reg.err.Error(), "s3cr3t") ||
		!strings.Contains(reg.err.Error(), "/app-manifests/CODE/conversions") {
		t.Errorf("Wait: got %v", reg.err)
	}
}

func TestTheEndOfWaitsContextLeavesTheConversionRunning(t *testing.T) {
	t.Parallel()

	reg := startRegistration(t)
	answered := make(chan error, 1)

	go func() {
		_, err := fetch(t.Context(), reg.callback)
		answered <- err
	}()

	await(t, reg.converting, "the conversion")
	reg.cancel()

	// Give Wait the time to see the cancellation before GitHub answers.
	select {
	case <-reg.done:
		t.Fatalf("Wait returned during the conversion: %v", reg.err)
	case <-time.After(200 * time.Millisecond):
	}

	close(reg.release)
	reg.wantApp(t)

	if err := await(t, answered, "the open tab's page"); err != nil {
		t.Errorf("the open tab: %v", err)
	}
}

func TestTheLocalServerFailingLeavesTheConversionRunning(t *testing.T) {
	t.Parallel()

	reg := startRegistration(t)
	answered := make(chan error, 1)

	go func() {
		_, err := fetch(t.Context(), reg.callback)
		answered <- err
	}()

	await(t, reg.converting, "the conversion")

	if err := reg.listener.Close(); err != nil {
		t.Fatal(err)
	}

	// Give Wait the time to see the server fail before GitHub answers.
	select {
	case <-reg.done:
		t.Fatalf("Wait returned during the conversion: %v", reg.err)
	case <-time.After(200 * time.Millisecond):
	}

	close(reg.release)
	reg.wantApp(t)

	if err := await(t, answered, "the open tab's page"); err != nil {
		t.Errorf("the open tab: %v", err)
	}
}

func TestAbortingTheConversionSaysTheAppMayBeRegistered(t *testing.T) {
	t.Parallel()

	reg := startRegistration(t)

	answered := make(chan error, 1)

	go func() {
		_, err := fetch(t.Context(), reg.callback)
		answered <- err
	}()

	await(t, reg.converting, "the conversion")
	await(t, reg.abort, "the exchange")()
	await(t, reg.done, "Wait to return")

	if err := await(t, answered, "the open tab's page"); err != nil {
		t.Errorf("the open tab: %v", err)
	}

	if !errors.Is(reg.err, setup.ErrNoCredentials) {
		t.Errorf("Wait: got %v, want ErrNoCredentials", reg.err)
	}
}
