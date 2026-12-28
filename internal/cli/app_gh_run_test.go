package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/github"
)

// shGH runs script. Errors name the command line too, so scripts spell what
// they print such that it doesn't hold it.
func shGH(script string) ghCmd { return ghCmd{args: []string{"sh", "-c", script}} }

func TestGHRunSaysWhyACommandFailed(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		cmd     ghCmd
		status  int
		limited bool
		want    string
	}{
		{"said nothing", shGH("exit 1"), 0, false, ": failed"},
		{"not there to run", ghCmd{args: []string{"checkmuxer-no-such-gh"}}, 0, false, "executable file not found"},
		{"a status", shGH("printf 'Not %s (HTTP 404)' Found >&2; exit 1"), 404, false, "Not Found"},
		{"a 403 that isn't a rate limit", shGH("printf '%sbidden (HTTP 403)' For >&2; exit 1"), 403, false, "Forbidden"},
		{"a 403 rate limit", shGH("printf 'API Rate %s exceeded (HTTP 403)' Limit >&2; exit 1"), 0, true, "rate limit"},
		{"a 429", shGH("echo 'slow down (HTTP 429)' >&2; exit 1"), 0, true, "rate limit"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, limits := github.NewRateLimits(t.Context())
			g := &ghRunner{limits: limits}

			_, err := g.run(ctx, tt.cmd)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}

			if _, limited := errors.AsType[*github.RateLimitError](err); limited != tt.limited {
				t.Errorf("rate limited = %v", limited)
			}

			var ge *ghError
			if found := errors.As(err, &ge); found == tt.limited || found && ge.status != tt.status {
				t.Errorf("gh error = %v, want status %d", ge, tt.status)
			}

			// Nothing runs once a rate limit was hit.
			_, again := g.run(ctx, shGH("exit 0"))
			if (again != nil) != tt.limited {
				t.Errorf("the next command: %v", again)
			}
		})
	}
}

func TestGHReadTracesWhatItRanAndGot(t *testing.T) {
	t.Parallel()

	for script, want := range map[string]string{
		"printf 'a\\nb\\n'":            "  a\n  b",
		"printf bro%s ken >&2; exit 1": "broken",
		"true":                         "",
	} {
		ctx, limits := github.NewRateLimits(t.Context())

		var lines []string

		g := &ghRunner{limits: limits, host: "github.example", trace: func(l string) { lines = append(lines, l) }}
		_, err := g.read(ctx, shGH(script))
		if (err != nil) != strings.Contains(script, "exit 1") {
			t.Errorf("%s: error = %v", script, err)
		}

		if !strings.HasPrefix(lines[0], "$ GH_HOST=github.example sh -c ") {
			t.Errorf("traced %q", lines)
		}

		if want == "" && len(lines) != 1 || want != "" && (len(lines) != 2 || !strings.Contains(lines[1], want)) {
			t.Errorf("%s: traced %q", script, lines)
		}
	}
}

func TestGHCommandLeavesOutTheDefaultHost(t *testing.T) {
	t.Parallel()

	if got := gh("auth", "status").String(defaultHost); got != "gh auth status" {
		t.Errorf("command = %q", got)
	}
}

func stubGH(t *testing.T, script string) {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestGHTokenIsReadAgainOnlyOnceRefused(t *testing.T) {
	// Each run gives a token of its own.
	stubGH(t, `echo x >>"$0.n"; echo "gho_$(wc -l <"$0.n")"`)

	ctx, limits := github.NewRateLimits(t.Context())
	tok := &ghToken{gh: &ghRunner{limits: limits}, host: defaultHost}

	first, err := tok.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if again, err := tok.Token(ctx); err != nil || again != first {
		t.Errorf("asking again = %q, %v; want %q", again, err, first)
	}

	if other, err := tok.Renew(ctx, "not-the-token"); err != nil || other != first {
		t.Errorf("renewing another token = %q, %v", other, err)
	}

	if renewed, err := tok.Renew(ctx, first); err != nil || renewed == first {
		t.Errorf("renewing the refused token = %q, %v", renewed, err)
	}
}

func TestGHTokenFailsWithoutOne(t *testing.T) {
	for script, want := range map[string]string{
		"exit 0":                         "gave no token",
		"echo not logged in >&2; exit 1": "not logged in",
	} {
		stubGH(t, script)

		ctx, limits := github.NewRateLimits(t.Context())
		tok := &ghToken{gh: &ghRunner{limits: limits}, host: defaultHost}

		if got, err := tok.Token(ctx); got != "" || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: Token = %q, %v", script, got, err)
		}
	}
}
