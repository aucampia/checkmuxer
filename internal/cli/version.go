package cli

import (
	"fmt"
	"runtime/debug"
	"slices"

	"github.com/alecthomas/kong"
)

// noVersion is what --version prints for a binary Go recorded no version in,
// as Go itself spells it.
const noVersion = "(devel)"

// buildVersion is the version Go recorded in the binary: the tag or commit it
// was built from, or the module version go install fetched.
func buildVersion(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" {
		return noVersion
	}

	return info.Main.Version
}

// versionFlag is --version. Unlike kong.VersionFlag, which prints whatever
// the flag's value, it lets --version=false run the command.
type versionFlag bool

// BeforeReset implements kong's hook, which runs before a missing command is
// an error, once for each time the flag is given.
func (versionFlag) BeforeReset(app *kong.Kong, ctx *kong.Context, path *kong.Path, vars kong.Vars) error {
	first := slices.IndexFunc(ctx.Path, func(p *kong.Path) bool { return p.Flag == path.Flag })
	if on, ok := ctx.FlagValue(path.Flag).(versionFlag); ok && bool(on) && ctx.Path[first] == path {
		fmt.Fprintln(app.Stdout, vars["version"])
		app.Exit(0)
	}

	return nil
}
