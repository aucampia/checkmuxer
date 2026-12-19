package cli

import (
	"path/filepath"
	"strings"
)

// InvokedAs is how to run checkmuxer again the way it was run, for the
// commands it suggests: "go run ." for a binary go run built, arg0 as typed
// otherwise, such as checkmuxer from PATH or ./checkmuxer.
func InvokedAs(arg0, exe string) string {
	// go run builds into a temporary go-buildNNN/.../exe/ directory, and
	// doesn't say what it was given; "." is how it is run in a checkout.
	if filepath.Base(filepath.Dir(exe)) == "exe" && strings.Contains(exe, string(filepath.Separator)+"go-build") {
		return "go run ."
	}

	if arg0 == "" {
		return "checkmuxer"
	}

	return shellWord(arg0)
}
