package cli

import (
	"strings"
	"testing"

	"github.com/alecthomas/kong"
)

type resolveCLI struct {
	Repo   string `cmenv:"X_REPO" exclusive:"target"`
	Org    string `cmenv:"X_ORG" exclusive:"target"`
	Silent bool   `cmenv:"X_SILENT" exclusive:"report"`
	Report string `cmenv:"X_REPORT" exclusive:"report"`
	Kind   string `cmenv:"X_KIND" default:"a" enum:"a,b" help:"The kind."`
	Soft   string `cmenv:"X_SOFT" default:"a" enum:"a,b" lenient:""`
}

func TestResolve(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		args    []string
		env     map[string]string
		want    resolveCLI
		err     string
		warning string
	}{
		{name: "the default", want: resolveCLI{Kind: "a", Soft: "a"}},
		{name: "the variable, without space", env: map[string]string{"X_KIND": " b "}, want: resolveCLI{Kind: "b", Soft: "a"}},
		{name: "a blank variable is unset", env: map[string]string{"X_KIND": "  "}, want: resolveCLI{Kind: "a", Soft: "a"}},
		{name: "the option wins, even with the default", args: []string{"--kind", "a"}, env: map[string]string{"X_KIND": "b"}, want: resolveCLI{Kind: "a", Soft: "a"}},
		{name: "an option silences its group", args: []string{"--org", "o"}, env: map[string]string{"X_REPO": "r", "X_ORG": "p"}, want: resolveCLI{Org: "o", Kind: "a", Soft: "a"}},
		{name: "a false option silences nothing", args: []string{"--silent=false"}, env: map[string]string{"X_REPORT": "f"}, want: resolveCLI{Report: "f", Kind: "a", Soft: "a"}},
		{name: "a false variable isn't given", env: map[string]string{"X_SILENT": "false", "X_REPORT": "f"}, want: resolveCLI{Report: "f", Kind: "a", Soft: "a"}},
		{name: "two variables of a group", env: map[string]string{"X_REPO": "r", "X_ORG": "o"}, err: "X_REPO and X_ORG can't be used together"},
		{name: "two options of a group", args: []string{"--repo", "r", "--org", "o"}, err: "--repo and --org can't be used together"},
		{name: "a bad value", env: map[string]string{"X_KIND": "c"}, err: `X_KIND: "c" isn't one of a, b`},
		{name: "a bad lenient value", env: map[string]string{"X_SOFT": "c"}, want: resolveCLI{Kind: "a", Soft: "a"}, warning: `X_SOFT: "c" isn't one of a, b; leaving it out`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := &resolver{lookup: func(name string) (string, bool) { v, ok := tt.env[name]; return v, ok }}

			var got resolveCLI

			parser := kong.Must(&got, kong.Resolvers(r))

			kctx, err := parser.Parse(tt.args)
			if err == nil {
				err = r.check(kctx)
			}

			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("error = %v, want %q", err, tt.err)
				}

				return
			}

			if err != nil || got != tt.want {
				t.Errorf("got %+v, %v, want %+v", got, err, tt.want)
			}

			if strings.Join(r.warnings, "\n") != tt.warning {
				t.Errorf("warnings = %q, want %q", r.warnings, tt.warning)
			}
		})
	}
}

func TestHelpNamesTheVariable(t *testing.T) {
	t.Parallel()

	var got resolveCLI

	for _, f := range kong.Must(&got).Model.Flags {
		if f.Name == "kind" && helpValue(f.Value) != "The kind ($X_KIND)." {
			t.Errorf("help = %q", helpValue(f.Value))
		}
	}
}
