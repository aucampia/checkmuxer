package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInvokedAs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ arg0, exe, goCache, want string }{
		{"checkmuxer", "/usr/local/bin/checkmuxer", "/srv/gocache", "checkmuxer"},
		{"/opt/my tools/checkmuxer", "/opt/my tools/checkmuxer", "", "'/opt/my tools/checkmuxer'"},
		{"", "", "", "checkmuxer"},
	} {
		if got := InvokedAs(tt.arg0, tt.exe, tt.goCache); got != tt.want {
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
		if got := InvokedAs(tt.arg0, "/elsewhere/checkmuxer", ""); got != tt.want {
			t.Errorf("InvokedAs(%q) = %q, want %q", tt.arg0, got, tt.want)
		}
	}
}

func TestInvokedAsRunsGoRunInTheModuleRoot(t *testing.T) {
	root := filepath.Join(physicalTempDir(t), "my src")
	mkdirs(t, filepath.Join(root, "docs"))
	writeFile(t, filepath.Join(root, "go.mod"), "module "+modulePath+"\n")

	other := physicalTempDir(t)
	writeFile(t, filepath.Join(other, "go.mod"), "module example.com/other\n")

	want := "go -C '" + root + "' run ."

	for _, tt := range []struct{ wd, exe, goCache, want string }{
		{root, "/tmp/go-build123/b001/exe/checkmuxer", "", want},
		{filepath.Join(root, "docs"), "/home/u/.cache/go-build/d1/d12d-d/checkmuxer", "", want},
		{root, "/srv/gocache/d1/d12d-d/checkmuxer", "/srv/gocache", want},
		// Not in checkmuxer's module, go run was given more than "."; it
		// runs as before, from where it ran.
		{other, "/tmp/go-build123/b001/exe/checkmuxer", "", "go run ."},
	} {
		t.Chdir(tt.wd)

		if got := InvokedAs(tt.exe, tt.exe, tt.goCache); got != tt.want {
			t.Errorf("in %s, InvokedAs(%q, %q) = %q, want %q", tt.wd, tt.exe, tt.goCache, got, tt.want)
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

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
