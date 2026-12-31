// Package githubfake is a fake of the parts of the GitHub REST API checkmuxer
// uses, for tests and for `checkmuxer github fake`. It keeps check runs and
// SARIF uploads in memory, enforces the limits checkmuxer has to respect,
// records every request, and can be told to fail requests to test retries.
package githubfake

import (
	"bytes"
	"compress/gzip"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// MaxAnnotationsPerRequest is GitHub's limit on annotations in one
	// create or update of a check run.
	MaxAnnotationsPerRequest = 50
	statusCompleted          = "completed"

	// MaxOutputText is GitHub's limit on a check run's output.text and
	// output.summary.
	MaxOutputText = 65535

	// GitHub cuts an annotation's message and title to these many bytes.
	maxAnnotationMessage = 65535
	maxAnnotationTitle   = 1024
)

// CheckRun is a check run as the fake holds it.
type CheckRun struct {
	ID          int64        `json:"id"`
	Name        string       `json:"name"`
	HeadSHA     string       `json:"head_sha"`
	Status      string       `json:"status"`
	Conclusion  string       `json:"conclusion,omitempty"`
	DetailsURL  string       `json:"details_url,omitempty"`
	StartedAt   string       `json:"started_at,omitempty"`
	CompletedAt string       `json:"completed_at,omitempty"`
	Output      Output       `json:"output"`
	Annotations []Annotation `json:"-"`
	// Updates counts the PATCH requests the check run got.
	Updates int `json:"-"`
}

// Output is a check run's output.
type Output struct {
	Title       string       `json:"title,omitempty"`
	Summary     string       `json:"summary,omitempty"`
	Text        string       `json:"text,omitempty"`
	Annotations []Annotation `json:"annotations,omitempty"`
}

// Annotation is a check run annotation.
type Annotation struct {
	Path            string `json:"path"`
	StartLine       int    `json:"start_line"`
	EndLine         int    `json:"end_line"`
	StartColumn     *int   `json:"start_column,omitempty"`
	EndColumn       *int   `json:"end_column,omitempty"`
	AnnotationLevel string `json:"annotation_level"`
	Message         string `json:"message"`
	Title           string `json:"title,omitempty"`

	// noMessage says a request left the message out, which GitHub refuses,
	// rather than giving a blank one, which it drops.
	noMessage bool
}

// UnmarshalJSON implements json.Unmarshaler.
func (a *Annotation) UnmarshalJSON(data []byte) error {
	type plain Annotation

	if err := json.Unmarshal(data, (*plain)(a)); err != nil {
		return err
	}

	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}

	_, given := keys["message"]
	a.noMessage = !given

	return nil
}

// SARIFUpload is one upload to code scanning, with the SARIF decoded.
type SARIFUpload struct {
	ID          string
	CommitSHA   string
	Ref         string
	CheckoutURI string
	ToolName    string
	SARIF       []byte
}

// Request is a request the fake received.
type Request struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

// Failure is a canned response for the next Times requests that match.
type Failure struct {
	Method string
	// Changing, when set, matches any method but GET and HEAD, the
	// requests that change something; Method is then ignored.
	Changing bool
	// PathPrefix matches the start of the request path.
	PathPrefix string
	// Path, when set, matches the whole request path instead.
	Path string
	// After lets the first After matching requests through, answered as
	// usual, before the failure takes effect.
	After  int
	Times  int
	Status int
	Header map[string]string
	Body   string
	// ResetIn, when set, makes the response a spent rate limit that resets
	// ResetIn after it is sent, as X-RateLimit-Remaining and
	// X-RateLimit-Reset say.
	ResetIn time.Duration
	// OnFail, when set, is called as the failure takes effect, before the
	// response is sent.
	OnFail func()
}

// Answer is a request and how the fake answered it.
type Answer struct {
	Method string
	Path   string
	Status int
	// Note says what the request did, or why it was refused.
	Note string
	// Injected is set when a Failure gave the answer.
	Injected bool
}

// Config configures a fake. It can't change once the fake has started.
type Config struct {
	// Token is the token repository endpoints accept. Empty accepts any.
	Token string
	// InstallationID is what GET /repos/{owner}/{repo}/installation returns.
	InstallationID int64
	// InstallationToken is what creating an installation token returns.
	InstallationToken string
	// AppClientID and AppKey, when AppKey is set, are the GitHub App whose
	// JWTs the app endpoints accept, checked as GitHub checks them.
	// Otherwise they accept anything shaped like a JWT.
	AppClientID string
	AppKey      *rsa.PublicKey
	// Manifest, when set, is the app that converting its Code returns, as
	// the manifest flow's last step does.
	Manifest *ManifestApp
	// Repository, OWNER/NAME, is the only repository the repository
	// endpoints answer for, with 404 for any other. Empty answers for any.
	Repository string
	// OnRequest, when set, gets each request once it is answered.
	OnRequest func(Answer)

	// Accounts, when set, are the users and organizations the account,
	// repository and Actions secrets and variables endpoints know.
	Accounts []Account
	// User is gh's user, whose repositories GET /user/repos lists.
	User string
	// Apps, when set, are the GitHub Apps whose JWTs the app endpoints
	// accept, in place of AppClientID and AppKey, each answering for its
	// own installations.
	Apps []App
}

// ManifestApp is a GitHub App registered from a manifest.
type ManifestApp struct {
	Code     string `json:"-"`
	ID       int64  `json:"id"`
	Slug     string `json:"slug"`
	ClientID string `json:"client_id"`
	PEM      string `json:"pem"`
}

// Server is the fake GitHub API.
type Server struct {
	cfg     Config
	handler http.Handler
	url     string

	mu        sync.Mutex
	nextID    int64
	checkRuns map[int64]*CheckRun
	sarifs    []SARIFUpload
	requests  []Request
	failures  []*Failure

	apps             map[int64]*appState
	installations    map[int64]*Installation
	nextInstallation int64
	repoSecrets      map[string]map[string]string
	repoVars         map[string]map[string]string
	orgSecrets       map[string]map[string]*OrgItem
	orgVars          map[string]map[string]*OrgItem
	// secretsPub and secretsPriv are the key pair secrets are sealed to.
	secretsPub, secretsPriv *[32]byte
}

// NewUnstarted returns a fake that Start starts.
func NewUnstarted(cfg Config) *Server {
	if cfg.InstallationID == 0 {
		cfg.InstallationID = 1
	}

	if cfg.InstallationToken == "" {
		cfg.InstallationToken = "ghs_installation"
	}

	s := &Server{
		cfg:       cfg,
		nextID:    1000,
		checkRuns: map[int64]*CheckRun{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /repos/{owner}/{repo}/check-runs", s.repoAuth(s.createCheckRun))
	mux.HandleFunc("PATCH /repos/{owner}/{repo}/check-runs/{id}", s.repoAuth(s.updateCheckRun))
	mux.HandleFunc("GET /repos/{owner}/{repo}/check-runs/{id}", s.repoAuth(s.getCheckRun))
	mux.HandleFunc("POST /repos/{owner}/{repo}/code-scanning/sarifs", s.repoAuth(s.uploadSARIF))
	mux.HandleFunc("POST /app-manifests/{code}/conversions", s.convertManifest)

	if s.appsMode() {
		s.initApps()
		s.routeApps(mux)
		mux.HandleFunc("GET /repos/{owner}/{repo}/installation", s.jwtAuth(s.appRepoInstallation))
		mux.HandleFunc("POST /app/installations/{id}/access_tokens", s.jwtAuth(s.appInstallationToken))
	} else {
		mux.HandleFunc("GET /repos/{owner}/{repo}/installation", s.appAuth(s.ourRepo(s.repoInstallation)))
		mux.HandleFunc("POST /app/installations/{id}/access_tokens", s.appAuth(s.installationToken))
	}

	s.handler = s.record(mux)

	return s
}

// Start serves the fake on l until the returned function stops it, which
// closes l and the connections open to it, and returns why serving stopped
// if not for that.
func (s *Server) Start(l net.Listener) (stop func() error) {
	s.url = "http://" + l.Addr().String()
	srv := &http.Server{Handler: s.handler, ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)

	go func() { served <- srv.Serve(l) }()

	return func() error {
		err := srv.Close()
		if serveErr := <-served; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(serveErr, err)
		}

		return err
	}
}

// URL is the base URL, to use as GITHUB_API_URL.
func (s *Server) URL() string { return s.url }

// Fail makes the next f.Times requests matching f get f's response.
func (s *Server) Fail(f Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.failures = append(s.failures, &f)
}

// CheckRuns returns copies of the check runs, in order of creation.
func (s *Server) CheckRuns() []CheckRun {
	s.mu.Lock()
	defer s.mu.Unlock()

	ids := slices.Sorted(maps.Keys(s.checkRuns))
	runs := make([]CheckRun, 0, len(ids))

	for _, id := range ids {
		cr := *s.checkRuns[id]
		cr.Annotations = slices.Clone(cr.Annotations)
		runs = append(runs, cr)
	}

	return runs
}

// SARIFUploads returns the SARIF uploads, in order.
func (s *Server) SARIFUploads() []SARIFUpload {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.sarifs)
}

// Requests returns the requests received, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.requests)
}

func (s *Server) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "reading the request body: "+err.Error())
			return
		}

		r.Body = io.NopCloser(bytes.NewReader(body))

		s.mu.Lock()
		s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
		failure := s.takeFailure(r)
		s.mu.Unlock()

		rec := &recorder{ResponseWriter: w}

		if failure != nil {
			if failure.OnFail != nil {
				failure.OnFail()
			}

			for k, v := range failure.Header {
				w.Header().Set(k, v)
			}

			if failure.ResetIn > 0 {
				w.Header().Set("X-Ratelimit-Remaining", "0")
				w.Header().Set("X-Ratelimit-Reset", strconv.FormatInt(time.Now().Add(failure.ResetIn).Unix(), 10))
			}

			writeError(rec, failure.Status, orDefault(failure.Body, http.StatusText(failure.Status)))
		} else {
			next.ServeHTTP(rec, r)
		}

		if s.cfg.OnRequest != nil {
			s.cfg.OnRequest(Answer{
				Method: r.Method, Path: r.URL.Path, Status: rec.status, Note: rec.note, Injected: failure != nil,
			})
		}
	})
}

// recorder keeps the status a handler answered with, and its note of what
// the request did.
type recorder struct {
	http.ResponseWriter

	status int
	note   string
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// notef records what the request did, for Config.OnRequest.
func notef(w http.ResponseWriter, format string, args ...any) {
	if rec, ok := w.(*recorder); ok {
		rec.note = fmt.Sprintf(format, args...)
	}
}

// takeFailure must be called with mu held.
func (s *Server) takeFailure(r *http.Request) *Failure {
	for i, f := range s.failures {
		if !f.matches(r) {
			continue
		}

		if f.After > 0 {
			f.After--

			continue
		}

		f.Times--
		if f.Times <= 0 {
			s.failures = slices.Delete(s.failures, i, i+1)
		}

		return f
	}

	return nil
}

func (f *Failure) matches(r *http.Request) bool {
	switch {
	case f.Changing && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		return false
	case !f.Changing && f.Method != "" && f.Method != r.Method:
		return false
	case f.Path != "":
		return r.URL.Path == f.Path
	default:
		return strings.HasPrefix(r.URL.Path, f.PathPrefix)
	}
}

func (s *Server) repoAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearer(r)
		if !ok || (s.cfg.Token != "" && token != s.cfg.Token) {
			writeError(w, http.StatusUnauthorized, "Bad credentials")
			return
		}

		s.ourRepo(h)(w, r)
	}
}

// ourRepo answers 404 for a repository other than Config.Repository.
func (s *Server) ourRepo(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if repo := r.PathValue("owner") + "/" + r.PathValue("repo"); s.cfg.Repository != "" && repo != s.cfg.Repository {
			writeError(w, http.StatusNotFound, "Not Found: this fake only serves "+s.cfg.Repository)
			return
		}

		h(w, r)
	}
}

func (s *Server) appAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearer(r)
		if !ok || strings.Count(token, ".") != 2 {
			writeError(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
			return
		}

		if s.cfg.AppKey != nil {
			if msg := s.checkJWT(token); msg != "" {
				writeError(w, http.StatusUnauthorized, msg)
				return
			}
		}

		h(w, r)
	}
}

// checkJWT checks token as GitHub does: RS256 signed by the app's key, issued
// by its client id, and expiring at most 10 minutes after it was issued.
func (s *Server) checkJWT(token string) string {
	var claims jwt.RegisteredClaims

	_, err := jwt.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return s.cfg.AppKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(s.cfg.AppClientID),
		jwt.WithIssuedAt(), jwt.WithExpirationRequired())
	if err != nil {
		return "A JSON web token could not be decoded: " + err.Error()
	}

	if claims.IssuedAt == nil || claims.ExpiresAt.Sub(claims.IssuedAt.Time) > maxJWTLifetime {
		return "'Expiration time' claim ('exp') is too far in the future"
	}

	return ""
}

const maxJWTLifetime = 10 * time.Minute

func bearer(r *http.Request) (string, bool) {
	auth := r.Header.Get("Authorization")

	token, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		token, ok = strings.CutPrefix(auth, "token ")
	}

	return token, ok && token != ""
}

type checkRunRequest struct {
	Name        *string `json:"name"`
	HeadSHA     *string `json:"head_sha"`
	Status      *string `json:"status"`
	Conclusion  *string `json:"conclusion"`
	DetailsURL  *string `json:"details_url"`
	StartedAt   *string `json:"started_at"`
	CompletedAt *string `json:"completed_at"`
	Output      *Output `json:"output"`
}

func (s *Server) createCheckRun(w http.ResponseWriter, r *http.Request) {
	var req checkRunRequest
	if !decode(w, r, &req) {
		return
	}

	if req.Name == nil || *req.Name == "" || req.HeadSHA == nil || *req.HeadSHA == "" {
		writeError(w, http.StatusUnprocessableEntity, "name and head_sha are required")
		return
	}

	cr := &CheckRun{Name: *req.Name, HeadSHA: *req.HeadSHA, Status: "queued"}
	if msg := apply(cr, req); msg != "" {
		writeError(w, http.StatusUnprocessableEntity, msg)
		return
	}

	s.mu.Lock()
	s.nextID++
	cr.ID = s.nextID
	s.checkRuns[cr.ID] = cr
	resp := *cr
	s.mu.Unlock()

	notef(w, "%s", resp.Describe())
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) updateCheckRun(w http.ResponseWriter, r *http.Request) {
	var req checkRunRequest
	if !decode(w, r, &req) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cr, ok := s.lookup(w, r)
	if !ok {
		return
	}

	if req.Name != nil {
		cr.Name = *req.Name
	}

	if msg := apply(cr, req); msg != "" {
		writeError(w, http.StatusUnprocessableEntity, msg)
		return
	}

	cr.Updates++
	notef(w, "%s", cr.Describe())
	writeJSON(w, http.StatusOK, *cr)
}

func (s *Server) getCheckRun(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if cr, ok := s.lookup(w, r); ok {
		notef(w, "%s", cr.Describe())
		writeJSON(w, http.StatusOK, *cr)
	}
}

// lookup must be called with mu held.
func (s *Server) lookup(w http.ResponseWriter, r *http.Request) (*CheckRun, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	cr := s.checkRuns[id]

	if err != nil || cr == nil {
		writeError(w, http.StatusNotFound, "Not Found: no check run "+r.PathValue("id"))
		return nil, false
	}

	return cr, true
}

// apply validates req as GitHub does and applies it to cr. It returns why
// GitHub would reject it, or "".
func apply(cr *CheckRun, req checkRunRequest) string {
	if req.Status != nil {
		switch *req.Status {
		case "queued", "in_progress", statusCompleted:
		default:
			return "invalid status " + *req.Status
		}
	}

	if req.Conclusion != nil {
		switch *req.Conclusion {
		case "success", "failure", "neutral", "cancelled", "skipped", "timed_out", "action_required":
		default:
			return "invalid conclusion " + *req.Conclusion
		}
	}

	completing := (req.Status != nil && *req.Status == statusCompleted) || req.Conclusion != nil
	if completing && req.Conclusion == nil && cr.Conclusion == "" {
		return "conclusion is required when status is completed"
	}

	if req.Output != nil {
		if req.Output.Title == "" || req.Output.Summary == "" {
			return "output.title and output.summary are required"
		}

		if len(req.Output.Summary) > MaxOutputText || len(req.Output.Text) > MaxOutputText {
			return fmt.Sprintf("output.summary and output.text are limited to %d characters", MaxOutputText)
		}

		if len(req.Output.Annotations) > MaxAnnotationsPerRequest {
			return fmt.Sprintf("only %d annotations are allowed per request", MaxAnnotationsPerRequest)
		}

		for _, a := range req.Output.Annotations {
			if msg := validAnnotation(a); msg != "" {
				return msg
			}
		}
	}

	set(&cr.Status, req.Status)
	set(&cr.Conclusion, req.Conclusion)
	set(&cr.DetailsURL, req.DetailsURL)
	set(&cr.StartedAt, req.StartedAt)
	set(&cr.CompletedAt, req.CompletedAt)

	if req.Conclusion != nil {
		cr.Status = statusCompleted
	}

	if req.Output != nil {
		cr.Annotations = append(cr.Annotations, kept(req.Output.Annotations)...)
		cr.Output = *req.Output
		cr.Output.Annotations = nil
	}

	return ""
}

// kept is what GitHub keeps of annotations: it drops those with a blank
// message, and cuts long messages and titles, without saying so.
func kept(annotations []Annotation) []Annotation {
	var out []Annotation

	for _, a := range annotations {
		if strings.TrimSpace(a.Message) == "" {
			continue
		}

		a.Message = cut(a.Message, maxAnnotationMessage)
		a.Title = cut(a.Title, maxAnnotationTitle)
		out = append(out, a)
	}

	return out
}

// cut is s cut to limit bytes, less any character that would be split.
func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}

	return strings.ToValidUTF8(s[:limit], "")
}

func validAnnotation(a Annotation) string {
	switch {
	case a.noMessage:
		return `"message" wasn't supplied.`
	case a.Path == "" || a.StartLine < 1 || a.EndLine < a.StartLine:
		return "annotation needs path and valid start_line and end_line"
	case a.AnnotationLevel != "notice" && a.AnnotationLevel != "warning" && a.AnnotationLevel != "failure":
		return "invalid annotation_level " + a.AnnotationLevel
	case (a.StartColumn != nil || a.EndColumn != nil) && a.StartLine != a.EndLine:
		return "start_column and end_column are only allowed when start_line equals end_line"
	}

	return ""
}

func (s *Server) uploadSARIF(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if !decode(w, r, &req) {
		return
	}

	allowed := []string{"commit_sha", "ref", "sarif", "checkout_uri", "started_at", "tool_name", "validate"}
	for k := range req {
		if !slices.Contains(allowed, k) {
			writeError(w, http.StatusUnprocessableEntity, k+" is not a permitted key")
			return
		}
	}

	var up struct {
		CommitSHA   string `json:"commit_sha"`
		Ref         string `json:"ref"`
		SARIF       string `json:"sarif"`
		CheckoutURI string `json:"checkout_uri"`
		ToolName    string `json:"tool_name"`
	}

	raw, err := json.Marshal(req)
	if err == nil {
		err = json.Unmarshal(raw, &up)
	}

	if err != nil || up.CommitSHA == "" || up.Ref == "" || up.SARIF == "" {
		writeError(w, http.StatusUnprocessableEntity, "commit_sha, ref and sarif are required")
		return
	}

	if strings.HasPrefix(up.Ref, "refs/pull/") && strings.HasSuffix(up.Ref, "/merge") {
		writeError(w, http.StatusUnprocessableEntity, "ref and commit_sha don't refer to the same commit")
		return
	}

	sarif, err := gunzipBase64(up.SARIF)
	if err != nil {
		writeError(w, http.StatusBadRequest, "sarif must be gzipped and base64 encoded: "+err.Error())
		return
	}

	results := 0

	var doc struct {
		Runs []struct {
			Results []json.RawMessage `json:"results"`
		} `json:"runs"`
	}
	if json.Unmarshal(sarif, &doc) == nil {
		for _, run := range doc.Runs {
			results += len(run.Results)
		}
	}

	s.mu.Lock()
	id := fmt.Sprintf("sarif-%d", len(s.sarifs)+1)
	s.sarifs = append(s.sarifs, SARIFUpload{
		ID: id, CommitSHA: up.CommitSHA, Ref: up.Ref, CheckoutURI: up.CheckoutURI, ToolName: up.ToolName, SARIF: sarif,
	})
	s.mu.Unlock()

	notef(w, "SARIF upload %s for %s, %d results", id, up.Ref, results)
	writeJSON(w, http.StatusAccepted, map[string]string{"id": id, "url": s.url + "/sarifs/" + id})
}

func (s *Server) repoInstallation(w http.ResponseWriter, _ *http.Request) {
	notef(w, "installation %d", s.cfg.InstallationID)
	writeJSON(w, http.StatusOK, map[string]any{"id": s.cfg.InstallationID})
}

func (s *Server) installationToken(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") != strconv.FormatInt(s.cfg.InstallationID, 10) {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	notef(w, "installation token for installation %d", s.cfg.InstallationID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":      s.cfg.InstallationToken,
		"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
}

func (s *Server) convertManifest(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Manifest == nil || r.PathValue("code") != s.cfg.Manifest.Code {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	notef(w, "app %s from its manifest", s.cfg.Manifest.Slug)
	writeJSON(w, http.StatusCreated, s.cfg.Manifest)
}

func gunzipBase64(s string) ([]byte, error) {
	gz, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}

	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}

	return io.ReadAll(zr)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "Problems parsing JSON")
		return false
	}

	return true
}

func set(dst *string, src *string) {
	if src != nil {
		*dst = *src
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	notef(w, "%s", msg)
	writeJSON(w, status, map[string]string{"message": msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		panic(fmt.Sprintf("githubfake: encoding a response: %v", err))
	}
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

// Describe is one line on the check run, as in
// `check run 1001 "lint": completed failure (Exit code 2)`.
func (cr CheckRun) Describe() string {
	line := fmt.Sprintf("check run %d %q: %s", cr.ID, cr.Name, cr.Status)
	if cr.Conclusion != "" {
		line += " " + cr.Conclusion
	}

	if cr.Output.Summary != "" {
		line += " (" + cr.Output.Summary + ")"
	}

	return line
}
