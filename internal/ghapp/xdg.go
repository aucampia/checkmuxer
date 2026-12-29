package ghapp

import (
	"fmt"
	"path/filepath"
)

// XDGDir is the directory the XDG variable name gives, with set true, or
// else def under HOME. A relative path in the variable is ignored, as the
// XDG Base Directory Specification says. The paths are joined as text, so a
// ".." stays for whoever resolves the symlink before it.
func XDGDir(lookup func(string) (string, bool), name, def string) (dir string, set bool, err error) {
	if v, _ := lookup(name); filepath.IsAbs(v) {
		return v, true, nil
	}

	home, _ := lookup("HOME")
	if home == "" {
		return "", false, fmt.Errorf("HOME isn't set, and %s has no absolute path", name)
	}

	return home + string(filepath.Separator) + def, false, nil
}
