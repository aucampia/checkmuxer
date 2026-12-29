package cli

import "runtime/debug"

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
