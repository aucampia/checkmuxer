package cli

import (
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
)

// InvokedAs is how to run checkmuxer again the way it was run, for the
// commands it suggests: for a binary go run built, "go run PACKAGE@VERSION"
// when build says its module came at a version, and else "go run .", which only
// runs from the checkout since "go -C" would change the working directory
// checkmuxer runs in; the absolute path of the executable, exe, for a path
// such as ./checkmuxer, and arg0 as typed otherwise, such as checkmuxer
// from PATH. goCache is $GOCACHE, if set.
func InvokedAs(arg0, exe, goCache string, build *debug.BuildInfo) string {
	if builtByGoRun(exe, goCache) {
		if atVersion(build) {
			return "go run " + shellWord(build.Path+"@"+build.Main.Version)
		}

		return "go run ."
	}

	if arg0 == "" {
		return "checkmuxer"
	}

	if !filepath.IsAbs(arg0) && strings.ContainsRune(arg0, filepath.Separator) {
		if filepath.IsAbs(exe) {
			return shellWord(exe)
		}

		// Without the executable's path, arg0's directory as the system
		// finds it. Not filepath.Dir, which drops a ".." with the part before it.
		i := strings.LastIndexByte(arg0, filepath.Separator)
		if dir, err := physicalPath(arg0[:i+1]); err == nil {
			arg0 = filepath.Join(dir, arg0[i+1:])
		}
	}

	return shellWord(arg0)
}

// atVersion says whether build's main module came at a version go run can be
// given: downloaded or vendored, not replaced, and not a checkout's, whose
// version is (devel) or stamped from git.
func atVersion(build *debug.BuildInfo) bool {
	if build == nil || build.Main.Replace != nil || build.Main.Version == "" || build.Main.Version == noVersion {
		return false
	}

	return !slices.ContainsFunc(build.Settings, func(s debug.BuildSetting) bool { return s.Key == "vcs" })
}

// builtByGoRun says whether exe is a binary go run built: in a temporary
// go-buildNNN directory, or since Go 1.24 in the build cache, which is
// $GOCACHE or a go-build directory in the user's cache directory.
func builtByGoRun(exe, goCache string) bool {
	if exe == "" {
		return false
	}

	if goCache != "" && strings.HasPrefix(exe, filepath.Clean(goCache)+string(filepath.Separator)) {
		return true
	}

	for part := range strings.SplitSeq(filepath.Dir(exe), string(filepath.Separator)) {
		// The build cache's directory, or os.MkdirTemp's, which appends digits.
		if digits, found := strings.CutPrefix(part, "go-build"); found && strings.Trim(digits, "0123456789") == "" {
			return true
		}
	}

	return false
}
