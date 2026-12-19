package cli

import (
	"path/filepath"
	"strings"
)

// InvokedAs is how to run checkmuxer again the way it was run, for the
// commands it suggests: "go run ." for a binary go run built, arg0 as typed
// otherwise, such as checkmuxer from PATH or ./checkmuxer. goCache is
// $GOCACHE, if set.
func InvokedAs(arg0, exe, goCache string) string {
	if builtByGoRun(exe, goCache) {
		return "go run ."
	}

	if arg0 == "" {
		return "checkmuxer"
	}

	return shellWord(arg0)
}

// builtByGoRun says whether exe is a binary go run built: in a temporary
// go-buildNNN directory, or since Go 1.24 in the build cache, which is
// $GOCACHE or a go-build directory in the user's cache directory. go run
// doesn't say what it was given, so "." is how it is run in a checkout.
func builtByGoRun(exe, goCache string) bool {
	if exe == "" {
		return false
	}

	if goCache != "" && strings.HasPrefix(exe, filepath.Clean(goCache)+string(filepath.Separator)) {
		return true
	}

	for part := range strings.SplitSeq(filepath.Dir(exe), string(filepath.Separator)) {
		if strings.HasPrefix(part, "go-build") {
			return true
		}
	}

	return false
}
