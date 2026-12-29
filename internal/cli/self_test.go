package cli

import (
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

func TestInvokedAs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ arg0, exe, goCache, want string }{
		{"checkmuxer", "/usr/local/bin/checkmuxer", "/srv/gocache", "checkmuxer"},
		{"/opt/my tools/checkmuxer", "/opt/my tools/checkmuxer", "", "'/opt/my tools/checkmuxer'"},
		{"", "", "", "checkmuxer"},
		// Only the names go itself gives a directory count.
		{"/home/u/src/go-builder/checkmuxer", "/home/u/src/go-builder/checkmuxer", "", "/home/u/src/go-builder/checkmuxer"},
	} {
		if got := InvokedAs(tt.arg0, tt.exe, tt.goCache, nil); got != tt.want {
			t.Errorf("InvokedAs(%q, %q, %q) = %q, want %q", tt.arg0, tt.exe, tt.goCache, got, tt.want)
		}
	}
}

func TestInvokedAsMakesARelativePathAbsolute(t *testing.T) {
	root := physicalTempDir(t)
	mkdirs(t, filepath.Join(root, "real", "bin"), filepath.Join(root, "real", "sub"))

	if err := os.Symlink(filepath.Join(root, "real", "sub"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	t.Chdir(root)

	for _, tt := range []struct{ arg0, want string }{
		{"./checkmuxer", filepath.Join(root, "checkmuxer")},
		{"real/bin/checkmuxer", filepath.Join(root, "real", "bin", "checkmuxer")},
		// The .. is taken from where the symlink leads, as the system does.
		{"link/../bin/checkmuxer", filepath.Join(root, "real", "bin", "checkmuxer")},
	} {
		if got := InvokedAs(tt.arg0, "", "", nil); got != tt.want {
			t.Errorf("InvokedAs(%q) = %q, want %q", tt.arg0, got, tt.want)
		}
	}
}

func TestInvokedAsTakesARelativePathFromTheExecutable(t *testing.T) {
	t.Parallel()

	// The system runs a path that physicalPath refuses, such as through a
	// link of /proc, so the executable's own path is the one to suggest.
	if got, want := InvokedAs("./self/checkmuxer", "/home/u/bin/checkmuxer", "", nil), "/home/u/bin/checkmuxer"; got != want {
		t.Errorf("InvokedAs = %q, want %q", got, want)
	}
}

func TestInvokedAsRunsGoRunAsGoRun(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ exe, goCache string }{
		{"/tmp/go-build123/b001/exe/checkmuxer", ""},
		{"/home/u/.cache/go-build/d1/d12d-d/checkmuxer", ""},
		{"/srv/gocache/d1/d12d-d/checkmuxer", "/srv/gocache"},
	} {
		if got := InvokedAs(tt.exe, tt.exe, tt.goCache, nil); got != "go run ." {
			t.Errorf("InvokedAs(%q, %q) = %q, want go run .", tt.exe, tt.goCache, got)
		}
	}
}

func TestInvokedAsNamesTheModuleGoRunDownloaded(t *testing.T) {
	t.Parallel()

	const exe, path = "/tmp/go-build123/b001/exe/checkmuxer", "example.com/checkmuxer"

	const module = "go run example.com/checkmuxer@v1.2.3"

	for _, tt := range []struct {
		module debug.Module
		vcs    bool
		want   string
	}{
		{debug.Module{Version: "v1.2.3", Sum: "h1:x"}, false, module},
		// Vendored.
		{debug.Module{Version: "v1.2.3"}, false, module},
		{debug.Module{Version: "v1.2.3", Replace: &debug.Module{Path: "../checkmuxer"}}, false, "go run ."},
		{debug.Module{Version: "(devel)"}, false, "go run ."},
		// A checkout's, with -buildvcs=true.
		{debug.Module{Version: "v1.2.3"}, true, "go run ."},
	} {
		build := &debug.BuildInfo{Path: path, Main: tt.module}
		if tt.vcs {
			build.Settings = []debug.BuildSetting{{Key: "vcs", Value: "git"}}
		}

		if got := InvokedAs(exe, exe, "", build); got != tt.want {
			t.Errorf("InvokedAs of %+v = %q, want %q", tt.module, got, tt.want)
		}
	}
}

func physicalTempDir(t *testing.T) string {
	t.Helper()

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	return dir
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()

	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}
