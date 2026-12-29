package spec_test

import (
	"regexp"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// B14: run by go run, a command a `github app` command suggests runs
// checkmuxer the same way: by module and version from any directory, or as
// "go run ." from a checkout.
func TestGitHubAppSuggestsGoRunAsItWasRun(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ name, target, dir string }{
		{"a module", spec.ModulePath + "@" + spec.ModuleVersion, ""},
		{"a checkout", ".", spec.RepoRoot()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
			goEnv := spec.GoModule(t)

			opts := w.Options()
			opts.Env = opts.Env.With(goEnv...)
			opts.Timeout = spec.GoRunTimeout

			if tt.dir != "" {
				opts.Dir = tt.dir
			}

			res := spec.Run(t, opts, "go", "run", tt.target, "github", "app", "install", "--repo", spec.OrgRepo)
			wantExit(t, res, 1)

			want := "go run " + tt.target + " github app create --owner acme" + w.Suggests()
			wantContains(t, "stderr", res.Stderr, "`"+want+"`")

			// The suggested command runs where the user is: outside any
			// checkout for a module, with only what it says itself.
			bare := w.Bare(t).Options()
			bare.Env = bare.Env.With(goEnv...)
			bare.Timeout = spec.GoRunTimeout

			if tt.dir != "" {
				bare.Dir = tt.dir
			}

			suggested := regexp.MustCompile("`(go run [^`]+)`").FindStringSubmatch(res.Stderr)
			if suggested == nil {
				t.Fatalf("no go run command in stderr:\n%s", res.Stderr)
			}

			wantExit(t, spec.Run(t, bare, "sh", "-c", suggested[1]), 0)
		})
	}
}
