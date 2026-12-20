// Command gh is a stub of the gh commands checkmuxer's `github app`
// commands run, for the spec tests: those about this computer, gh's login,
// its token and the working directory's repository, since every call to
// GitHub goes through checkmuxer's own client. It logs each run.
//
//   - CHECKMUXER_SPEC_GH_LOG: a file each run is appended to, as a JSON
//     line of its arguments.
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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	defaultHost = "github.example"
	stubOAuth   = "gho_spec_stub"
)

func main() {
	args := os.Args[1:]

	if err := logRun(args); err != nil {
		stubFailed(err)
	}

	out, err := run(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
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

func logRun(args []string) error {
	path := os.Getenv("CHECKMUXER_SPEC_GH_LOG")
	if path == "" {
		return nil
	}

	line, err := json.Marshal(struct {
		Args   []string `json:"args"`
		GHHost string   `json:"gh_host"`
	}{args, os.Getenv("GH_HOST")})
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
	bools := map[string]bool{"--active": true, "--view": true}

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

func run(args []string) ([]byte, error) {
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
