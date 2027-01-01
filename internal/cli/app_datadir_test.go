package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// dataDirTree makes a directory of the shapes a data directory's path can
// take, with the path as the system resolves it.
func dataDirTree(t *testing.T) string {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{"real/sub", "other"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for link, to := range map[string]string{"link": "real", "deep": "real/sub", "dangling": "nowhere"} {
		if err := os.Symlink(filepath.Join(root, to), filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestPhysicalPath(t *testing.T) {
	t.Parallel()

	root := dataDirTree(t)

	for _, tt := range []struct {
		name string
		dir  string
		want string // under root
	}{
		{"a directory", "real/sub", "real/sub"},
		{"a part that isn't there", "real/missing/more", "real/missing/more"},
		{"dots and slashes", "real//./sub/.", "real/sub"},
		{"a symlink", "link/sub", "real/sub"},
		{"a .. out of a directory", "real/sub/../x", "real/x"},
		{"a .. after a symlink, from where it leads", "deep/../x", "real/x"},
		{"a .. after a .. after a symlink", "deep/../../x", "x"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := physicalPath(root + "/" + tt.dir)

			want := filepath.Join(root, tt.want)
			if err != nil || got != want {
				t.Errorf("physicalPath(%s) = %q, %v, want %q", tt.dir, got, err, want)
			}
		})
	}
}

func TestPhysicalPathRefuses(t *testing.T) {
	t.Parallel()

	root := dataDirTree(t)

	for _, tt := range []struct {
		name string
		dir  string
		want string // in the error
	}{
		{"a .. out of a part that isn't there", root + "/missing/../x", "doesn't exist"},
		{"a file", root + "/file/x", "isn't a directory"},
		{"a .. out of a file", root + "/file/../x", "isn't a directory"},
		{"a dangling symlink", root + "/dangling/x", "no such file"},
		{"a path too long", root + strings.Repeat("/.", 2100) + "/x", "file name too long"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := physicalPath(tt.dir)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), tt.want) {
				t.Errorf("physicalPath(%s) = %q, %v, want an error with %q", tt.dir, got, err, tt.want)
			}
		})
	}
}

func TestPhysicalPathRefusesTooManySymlinks(t *testing.T) {
	t.Parallel()

	root := dataDirTree(t)
	prev := filepath.Join(root, "real")

	for i := 1; i <= 41; i++ {
		link := filepath.Join(root, "chain"+strconv.Itoa(i))
		if err := os.Symlink(prev, link); err != nil {
			t.Fatal(err)
		}

		prev = link
	}

	if got, err := physicalPath(prev); !errors.Is(err, syscall.ELOOP) {
		t.Errorf("physicalPath = %q, %v, want too many levels of symbolic links", got, err)
	}
}

func TestPhysicalPathRefusesProcLinks(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("no /proc")
	}

	root := dataDirTree(t)

	if err := os.Symlink("/proc/self/cwd", filepath.Join(root, "proc")); err != nil {
		t.Fatal(err)
	}

	// A chain of links, the first by an absolute target, the second by a
	// relative one, ends at it.
	for link, to := range map[string]string{"hop1": filepath.Join(root, "hop2"), "hop2": "hop3", "hop3": "/proc/self/cwd"} {
		if err := os.Symlink(to, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}

	for _, dir := range []string{
		"/proc/self/cwd", "/proc/self/cwd/data", root + "/proc", root + "/proc/data", root + "/hop1", root + "/hop1/data", root + "/hop3",
	} {
		if got, err := physicalPath(dir); err == nil || !strings.Contains(err.Error(), "a link of /proc") {
			t.Errorf("physicalPath(%s) = %q, %v, want an error naming the link of /proc", dir, got, err)
		}
	}
}

func TestPhysicalPathRelative(t *testing.T) {
	root := dataDirTree(t)

	t.Chdir(filepath.Join(root, "real"))

	// The working directory is the system's, so $PWD naming it through
	// a link doesn't change where a .. leads.
	t.Setenv("PWD", filepath.Join(root, "link"))

	for dir, want := range map[string]string{
		"sub/../x":  "real/x",
		"../other":  "other",
		".":         "real",
		"missing/y": "real/missing/y",
	} {
		got, err := physicalPath(dir)
		if err != nil || got != filepath.Join(root, want) {
			t.Errorf("physicalPath(%s) = %q, %v, want %q", dir, got, err, filepath.Join(root, want))
		}
	}
}

func TestPhysicalPathNamesAMissingWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS still names a working directory that was removed")
	}

	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Chdir(gone)

	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}

	got, err := physicalPath("rel")
	if !errors.Is(err, syscall.ENOENT) || !strings.Contains(err.Error(), "the working directory") {
		t.Errorf("physicalPath(rel) = %q, %v, want an error saying the working directory is missing", got, err)
	}
}
