package integration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/aucampia/checkmuxer/tests/support/integration/pace"
)

// gitHubAPI is the API checkmuxer's calls go to through the proxy.
const gitHubAPI = "https://api.github.com"

var rateLimitMessage = regexp.MustCompile(`(?i)rate limit|abuse detection`)

// apiProxy passes checkmuxer's calls to GitHub's API, which it makes without
// gh, paced with gh's runs, as CONTRIBUTING.md says: checkmuxer is given its
// URL as GITHUB_API_URL.
type apiProxy struct {
	stateDir string
	client   *http.Client
	srv      *http.Server
	url      string
}

func startProxy(stateDir string) (*apiProxy, error) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}

	p := &apiProxy{
		stateDir: stateDir,
		// Redirects go back to checkmuxer, to follow through the proxy.
		client: &http.Client{Timeout: commandTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		url:    "http://" + ln.Addr().String(),
	}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}

	go func() {
		if err := p.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "integration proxy:", err)
		}
	}()

	return p, nil
}

func (p *apiProxy) Close() error { return p.srv.Close() }

func (p *apiProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	what := r.Method + " " + r.URL.RequestURI()

	call, err := pace.Begin(p.stateDir, ghSpacing, ghMaxCalls)
	if err != nil {
		http.Error(w, "integration proxy: "+err.Error(), http.StatusBadGateway)

		return
	}

	status, header, body, err := p.forward(r)

	limited := ""
	if err == nil && rateLimited(status, header, body) {
		limited = fmt.Sprintf("%s: %d %s", what, status, body)
	}

	if err := call.End(what, err, limited); err != nil {
		http.Error(w, "integration proxy: "+err.Error(), http.StatusBadGateway)

		return
	}

	if err != nil {
		http.Error(w, "integration proxy: "+err.Error(), http.StatusBadGateway)

		return
	}

	for k, vs := range header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}

	w.WriteHeader(status)

	if _, err := w.Write(body); err != nil {
		fmt.Fprintf(os.Stderr, "integration proxy: answering %s: %v\n", what, err)
	}
}

func (p *apiProxy) forward(r *http.Request) (int, http.Header, []byte, error) {
	in, err := io.ReadAll(r.Body)
	if err != nil {
		return 0, nil, nil, err
	}

	req, err := http.NewRequestWithContext(r.Context(), r.Method, gitHubAPI+r.URL.RequestURI(), bytes.NewReader(in))
	if err != nil {
		return 0, nil, nil, err
	}

	for _, k := range []string{"Authorization", "Accept", "Content-Type", "User-Agent", "X-Github-Api-Version"} {
		if v := r.Header.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, err
	}

	header := resp.Header.Clone()
	header.Del("Content-Length")
	header.Del("Content-Encoding")

	if loc := header.Get("Location"); strings.HasPrefix(loc, gitHubAPI) {
		header.Set("Location", p.url+strings.TrimPrefix(loc, gitHubAPI))
	}

	return resp.StatusCode, header, out, nil
}

// rateLimited says whether GitHub's answer is a rate limit, as GitHub
// documents it.
func rateLimited(status int, header http.Header, body []byte) bool {
	switch status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return header.Get("Retry-After") != "" || header.Get("X-Ratelimit-Remaining") == "0" || rateLimitMessage.Match(body)
	default:
		return false
	}
}
