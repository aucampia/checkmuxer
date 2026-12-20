package cli

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
)

const modulePath = "github.com/aucampia/checkmuxer"

// InvokedAs is how to run checkmuxer again the way it was run, from any
// directory, for the commands it suggests: "go -C ROOT run ." for a binary
// go run built in a checkout whose module root is ROOT, arg0 as an absolute
// path for a path such as ./checkmuxer, and arg0 as typed otherwise, such as
// checkmuxer from PATH. goCache is $GOCACHE, if set.
func InvokedAs(arg0, exe, goCache string) string {
	if builtByGoRun(exe, goCache) {
		if root := moduleRoot(); root != "" {
			return "go -C " + shellWord(root) + " run ."
		}

		return "go run ."
	}

	if arg0 == "" {
		return "checkmuxer"
	}

	if !filepath.IsAbs(arg0) && strings.ContainsRune(arg0, filepath.Separator) {
		// Not filepath.Dir, which drops a ".." with the part before it.
		i := strings.LastIndexByte(arg0, filepath.Separator)
		if dir, err := physicalPath(arg0[:i+1]); err == nil {
			arg0 = filepath.Join(dir, arg0[i+1:])
		}
	}

	return shellWord(arg0)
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
		if strings.HasPrefix(part, "go-build") {
			return true
		}
	}

	return false
}

// moduleRoot is the directory of the go.mod nearest the working directory,
// if it is checkmuxer's, where go run ran: go run doesn't say what it was
// given, and checkmuxer's main package is its module root.
func moduleRoot() string {
	dir, err := physicalPath(".")
	if err != nil {
		return ""
	}

	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil {
			if modfile.ModulePath(data) == modulePath {
				return dir
			}

			return ""
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}

		dir = parent
	}
}
