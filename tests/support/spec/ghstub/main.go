// Command gh is a stub of the gh commands checkmuxer's `github app`
// commands run, for the spec tests. It logs each run, and answers from the
// fake GitHub API at CHECKMUXER_SPEC_GH_API, as gh would from GitHub.
//
//   - CHECKMUXER_SPEC_GH_LOG: a file each run is appended to, as a JSON
//     line of its arguments and what it read on stdin.
//   - CHECKMUXER_SPEC_GH_LOGIN, CHECKMUXER_SPEC_GH_SCOPES: gh's user and
//     its token's scopes, as gh auth status gives them.
//   - CHECKMUXER_SPEC_GH_HOSTS: the hosts gh is logged in to, and has a
//     token for, comma separated; github.example when unset.
//   - CHECKMUXER_SPEC_GH_REPO: the working directory's repository, as gh
//     repo view gives it, and CHECKMUXER_SPEC_GH_DEFAULT_REPO, as gh repo
//     set-default --view does, or CHECKMUXER_SPEC_GH_DEFAULT_REPO_ERROR, its
//     error when it fails.
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultHost = "github.example"
	stubOAuth   = "gho_spec_stub"
	cmdSecret   = "secret"
	subSet      = "set"
)

func main() {
	args := os.Args[1:]

	var stdin []byte
	if reads(args) {
		var err error
		if stdin, err = io.ReadAll(os.Stdin); err != nil {
			stubFailed(err)
		}
	}

	if err := logRun(args, stdin); err != nil {
		stubFailed(err)
	}

	out, err := run(args, stdin)
	if err != nil {
		// gh api prefixes its errors with gh:, and secret and variable
		// don't.
		if _, plain := errors.AsType[*commandError](err); plain {
			fmt.Fprintln(os.Stderr, err.Error())
		} else {
			fmt.Fprintln(os.Stderr, "gh: "+err.Error())
		}

		os.Exit(1)
	}

	if _, err := os.Stdout.Write(out); err != nil {
		stubFailed(err)
	}
}

// stubFailed stops the stub on a failure of its own rather than of the
// command it stands in for.
func stubFailed(err error) {
	fmt.Fprintln(os.Stderr, "gh stub: "+err.Error())
	os.Exit(1)
}

// reads says whether the command reads stdin.
func reads(args []string) bool {
	return len(args) >= 2 && args[0] == cmdSecret && args[1] == subSet
}

func logRun(args []string, stdin []byte) error {
	path := os.Getenv("CHECKMUXER_SPEC_GH_LOG")
	if path == "" {
		return nil
	}

	line, err := json.Marshal(struct {
		Args   []string `json:"args"`
		Stdin  string   `json:"stdin"`
		GHHost string   `json:"gh_host"`
	}{args, string(stdin), os.Getenv("GH_HOST")})
	if err != nil {
		return err
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}

	_, err = f.Write(append(line, '\n'))

	return errors.Join(err, f.Close())
}

// flags splits args into the positional ones and the flags, each flag's
// values in order; flags without a value get "".
func flags(args []string) ([]string, map[string][]string) {
	pos := []string{}
	fl := map[string][]string{}
	bools := map[string]bool{"--paginate": true, "--slurp": true, "--silent": true, "--no-repos-selected": true, "--active": true, "--view": true}

	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
			continue
		}

		if bools[a] {
			fl[a] = append(fl[a], "")
			continue
		}

		if i+1 < len(args) {
			fl[a] = append(fl[a], args[i+1])
			i++
		}
	}

	return pos, fl
}

func one(fl map[string][]string, names ...string) string {
	for _, n := range names {
		if v := fl[n]; len(v) > 0 {
			return v[len(v)-1]
		}
	}

	return ""
}

func run(args []string, stdin []byte) ([]byte, error) {
	pos, fl := flags(args)
	if len(pos) == 0 {
		return nil, errors.New("no command")
	}

	switch {
	case len(pos) >= 2 && pos[0] == "auth" && pos[1] == "status":
		return authStatus(one(fl, "--hostname", "-h"))
	case len(pos) >= 2 && pos[0] == "auth" && pos[1] == "token":
		return authToken(one(fl, "--hostname", "-h"))
	case len(pos) >= 2 && pos[0] == "repo" && pos[1] == "view":
		return repoView()
	case len(pos) >= 2 && pos[0] == "repo" && pos[1] == "set-default":
		if msg := os.Getenv("CHECKMUXER_SPEC_GH_DEFAULT_REPO_ERROR"); msg != "" {
			return nil, errors.New(msg)
		}

		return []byte(os.Getenv("CHECKMUXER_SPEC_GH_DEFAULT_REPO")), nil
	case pos[0] == "api" && len(pos) == 2:
		return api(pos[1], fl)
	case len(pos) == 3 && pos[0] == cmdSecret && pos[1] == subSet:
		return nil, commandFailed("set secret "+pos[2], secretSet(pos[2], fl, stdin))
	case len(pos) == 3 && pos[0] == "variable" && pos[1] == subSet:
		return nil, commandFailed("set variable "+pos[2], variableSet(pos[2], fl))
	case len(pos) == 3 && (pos[0] == cmdSecret || pos[0] == "variable") && pos[1] == "delete":
		kind := pos[0] + "s"

		_, err := call(http.MethodDelete, target(fl)+"/actions/"+kind+"/"+pos[2], nil)

		return nil, commandFailed("delete "+pos[0]+" "+pos[2], err)
	}

	return nil, fmt.Errorf("the stub doesn't know: gh %s", strings.Join(args, " "))
}

func host() string {
	if h := os.Getenv("GH_HOST"); h != "" {
		return h
	}

	return defaultHost
}

func authStatus(hostname string) ([]byte, error) {
	hosts := os.Getenv("CHECKMUXER_SPEC_GH_HOSTS")
	if hosts == "" {
		hosts = defaultHost
	}

	login := os.Getenv("CHECKMUXER_SPEC_GH_LOGIN")
	if login == "" {
		login = "octo-user"
	}

	scopes, ok := os.LookupEnv("CHECKMUXER_SPEC_GH_SCOPES")
	if !ok {
		scopes = "admin:org, repo, workflow"
	}

	out := map[string][]map[string]any{}

	for h := range strings.SplitSeq(hosts, ",") {
		if hostname == "" || hostname == h {
			out[h] = []map[string]any{{"state": "success", "active": true, "host": h, "login": login, "scopes": scopes}}
		}
	}

	return json.Marshal(map[string]any{"hosts": out})
}

// authToken is the token of a host gh is logged in to, which the fake
// accepts as gh's.
func authToken(hostname string) ([]byte, error) {
	hosts := os.Getenv("CHECKMUXER_SPEC_GH_HOSTS")
	if hosts == "" {
		hosts = defaultHost
	}

	if hostname == "" {
		hostname = host()
	}

	for h := range strings.SplitSeq(hosts, ",") {
		if h == hostname {
			return []byte(stubOAuth + "\n"), nil
		}
	}

	return nil, errors.New("no oauth token found for " + hostname)
}

func repoView() ([]byte, error) {
	repo := os.Getenv("CHECKMUXER_SPEC_GH_REPO")
	if repo == "" {
		return nil, errors.New("none of the git remotes configured for this repository point to a known GitHub host")
	}

	return json.Marshal(map[string]string{"nameWithOwner": repo, "url": "https://" + host() + "/" + repo})
}

func target(fl map[string][]string) string {
	if org := one(fl, "--org", "-o"); org != "" {
		return "orgs/" + org
	}

	return "repos/" + one(fl, "--repo", "-R")
}

// call makes one call to the fake, and fails as gh does on an error.
func call(method, path string, body any) ([]byte, error) {
	var rd io.Reader

	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}

		rd = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, strings.TrimRight(os.Getenv("CHECKMUXER_SPEC_GH_API"), "/")+"/"+strings.TrimPrefix(path, "/"), rd) //nolint:noctx,gosec // A stub, calling the fake the tests start.
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "token "+stubOAuth)
	req.Header.Set("Content-Type", "application/json")

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req) //nolint:gosec // The fake the tests start.
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= http.StatusBadRequest {
		var msg struct {
			Message string `json:"message"`
		}

		if err := json.Unmarshal(data, &msg); err != nil {
			msg.Message = strings.TrimSpace(string(data))
		}

		return nil, &httpError{status: resp.StatusCode, message: msg.Message, url: req.URL.String()}
	}

	return data, nil
}

// api is gh api, with -f and -F fields as a JSON body.
func api(path string, fl map[string][]string) ([]byte, error) {
	method := one(fl, "--method", "-X")

	body := map[string]any{}

	for _, f := range fl["-f"] {
		k, v, _ := strings.Cut(f, "=")
		body[k] = v
	}

	for _, f := range fl["-F"] {
		k, v, hasValue := strings.Cut(f, "=")
		if name, ok := strings.CutSuffix(k, "[]"); ok {
			arr, _ := body[name].([]any)
			if arr == nil {
				arr = []any{}
			}

			if hasValue {
				arr = append(arr, typed(v))
			}

			body[name] = arr

			continue
		}

		body[k] = typed(v)
	}

	if method == "" {
		method = http.MethodGet
		if len(body) > 0 {
			method = http.MethodPost
		}
	}

	var payload any
	if len(body) > 0 {
		payload = body
	}

	out, err := call(method, path, payload)
	if err != nil {
		return nil, err
	}

	if _, ok := fl["--silent"]; ok {
		return nil, nil
	}

	if _, ok := fl["--slurp"]; ok {
		return append(append([]byte("["), bytes.TrimSpace(out)...), ']'), nil
	}

	return out, nil
}

func typed(v string) any {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return n
	}

	switch v {
	case "true":
		return true
	case "false":
		return false
	}

	return v
}

func secretSet(name string, fl map[string][]string, stdin []byte) error {
	body := map[string]any{"encrypted_value": base64.StdEncoding.EncodeToString(stdin), "key_id": "spec-stub"}

	if org := one(fl, "--org", "-o"); org != "" {
		vis := one(fl, "--visibility", "-v")
		if vis == "" {
			vis = "private"
		}

		body["visibility"] = vis

		if _, ok := fl["--no-repos-selected"]; ok {
			body["selected_repository_ids"] = []int64{}
		}

		if repos := one(fl, "--repos", "-r"); repos != "" {
			ids := []int64{}

			for r := range strings.SplitSeq(repos, ",") {
				data, err := call(http.MethodGet, "repos/"+org+"/"+r, nil)
				if err != nil {
					return err
				}

				var repo struct {
					ID int64 `json:"id"`
				}

				if err := json.Unmarshal(data, &repo); err != nil {
					return err
				}

				ids = append(ids, repo.ID)
			}

			body["selected_repository_ids"] = ids
		}
	}

	_, err := call(http.MethodPut, target(fl)+"/actions/secrets/"+name, body)

	return err
}

// variableSet creates the variable, or updates it when it is there, as gh
// variable set does.
func variableSet(name string, fl map[string][]string) error {
	body := map[string]any{"name": name, "value": one(fl, "--body", "-b")}

	if one(fl, "--org", "-o") != "" {
		vis := one(fl, "--visibility", "-v")
		if vis == "" {
			vis = "private"
		}

		body["visibility"] = vis
	}

	_, err := call(http.MethodPost, target(fl)+"/actions/variables", body)
	if he, ok := errors.AsType[*httpError](err); ok && he.status == http.StatusConflict {
		_, err = call(http.MethodPatch, target(fl)+"/actions/variables/"+name, body)
	}

	return err
}

// httpError is GitHub answering with an error, which gh api words as
// "MESSAGE (HTTP STATUS)".
type httpError struct {
	status       int
	message, url string
}

func (e *httpError) Error() string { return fmt.Sprintf("%s (HTTP %d)", e.message, e.status) }

// commandError is gh secret or variable failing, worded as gh 2.108.0
// does: "failed to WHAT: HTTP STATUS: MESSAGE (URL)", without the message
// when there is none.
type commandError struct {
	what string
	err  error
}

func (e *commandError) Error() string {
	he, ok := errors.AsType[*httpError](e.err)
	if !ok {
		return "failed to " + e.what + ": " + e.err.Error()
	}

	if he.message == "" {
		return fmt.Sprintf("failed to %s: HTTP %d (%s)", e.what, he.status, he.url)
	}

	return fmt.Sprintf("failed to %s: HTTP %d: %s (%s)", e.what, he.status, he.message, he.url)
}

func commandFailed(what string, err error) error {
	if err == nil {
		return nil
	}

	return &commandError{what: what, err: err}
}
