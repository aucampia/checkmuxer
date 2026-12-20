package github

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

// TokenSource gives the token each call is made with.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Renewer is a TokenSource whose token can change while it is in use, such
// as gh's, which gh may refresh: after GitHub refuses a token with a 401,
// Renew gives the one to use now, and the call is made again with it when it
// differs.
type Renewer interface {
	TokenSource
	Renew(ctx context.Context, refused string) (string, error)
}

// tokenTransport sets each call's Authorization from a TokenSource, for
// calls to the API's origin alone, as go-github does for a token it is
// given: a redirect to another origin goes out without the token.
type tokenTransport struct {
	base   http.RoundTripper
	source TokenSource
	origin *url.URL
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.EqualFold(req.URL.Scheme, t.origin.Scheme) || !strings.EqualFold(req.URL.Host, t.origin.Host) {
		return t.base.RoundTrip(req)
	}

	token, err := t.source.Token(req.Context())
	if err != nil {
		return nil, err
	}

	resp, err := t.base.RoundTrip(withToken(req, token))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}

	if _, ok := t.source.(Renewer); !ok {
		return resp, nil
	}

	// The 401's body is read before renewing, which may outlast the time the
	// call has to read it, and kept for when the call isn't made again.
	if err := bufferBody(resp); err != nil {
		return nil, err
	}

	renewed, ok := t.renewed(req.Context(), token)
	if !ok {
		return resp, nil
	}

	again, ok := replay(req)
	if !ok {
		return resp, nil
	}

	return t.base.RoundTrip(withToken(again, renewed))
}

// renewed is the token to make the call again with, after GitHub refused
// token: none when the source can't renew it, or gives the same one. The 401
// says more than a failure to renew.
func (t *tokenTransport) renewed(ctx context.Context, token string) (string, bool) {
	renewer, ok := t.source.(Renewer)
	if !ok {
		return "", false
	}

	renewed, err := renewer.Renew(ctx, token)
	if err != nil || renewed == "" || renewed == token {
		return "", false
	}

	return renewed, true
}

func withToken(req *http.Request, token string) *http.Request {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+token)

	return r
}

// replay is req with a fresh body, to make the call again, when it can be.
func replay(req *http.Request) (*http.Request, bool) {
	if req.Body == nil || req.Body == http.NoBody {
		return req, true
	}

	if req.GetBody == nil {
		return nil, false
	}

	body, err := req.GetBody()
	if err != nil {
		return nil, false
	}

	r := req.Clone(req.Context())
	r.Body = body

	return r, true
}
