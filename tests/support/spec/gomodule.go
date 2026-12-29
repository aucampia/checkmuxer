package spec

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/zip"
)

// ModuleVersion is the version GoModule serves the working tree as.
const ModuleVersion = "v0.0.0-20000101000000-000000000000"

// ModulePath is checkmuxer's module.
const ModulePath = "github.com/aucampia/checkmuxer"

// RepoRoot is the checkout's root.
func RepoRoot() string { return repoRoot }

// GoModule serves the working tree as ModuleVersion of checkmuxer's module,
// from a module proxy on disk, and gives the variables, as Env.With takes them, with which go run
// finds it there, offline. Its dependencies come from the module cache.
func GoModule(t *testing.T) []string {
	t.Helper()
	readSources(t)

	out, err := exec.CommandContext(context.Background(), "go", "env", "-json", "GOCACHE", "GOMODCACHE").Output()
	if err != nil {
		t.Fatalf("go env: %v", err)
	}

	var goEnv map[string]string
	if err := json.Unmarshal(out, &goEnv); err != nil {
		t.Fatal(err)
	}

	proxy := t.TempDir()
	dir := filepath.Join(proxy, filepath.FromSlash(ModulePath), "@v")

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	goMod, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}

	// go run also asks which versions there are, to say a module is
	// deprecated.
	for name, content := range map[string]string{
		"list":                  ModuleVersion + "\n",
		ModuleVersion + ".info": `{"Version":"` + ModuleVersion + `"}`,
		ModuleVersion + ".mod":  string(goMod),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	f, err := os.Create(filepath.Join(dir, ModuleVersion+".zip"))
	if err != nil {
		t.Fatal(err)
	}

	err = zip.Create(f, module.Version{Path: ModulePath, Version: ModuleVersion}, sources(t))
	if cerr := f.Close(); err == nil {
		err = cerr
	}

	if err != nil {
		t.Fatalf("zipping the module: %v", err)
	}

	// Telemetry off, or go may leave a process writing under the run's HOME
	// while the test removes it. No variable says so, only a file in the
	// user's configuration directory, which is under HOME on macOS.
	home := t.TempDir()

	for _, config := range []string{".config", "Library/Application Support"} {
		telemetry := filepath.Join(home, config, "go", "telemetry")
		if err := os.MkdirAll(telemetry, 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(telemetry, "mode"), []byte("off"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return []string{
		"HOME", home,
		"XDG_CONFIG_HOME", filepath.Join(home, ".config"),
		"GOCACHE", goEnv["GOCACHE"],
		"GOMODCACHE", t.TempDir(),
		// -trimpath, so the build cache serves a module cache of any path.
		"GOFLAGS", "-modcacherw -trimpath",
		"GOPROXY", "file://" + proxy + ",file://" + filepath.Join(goEnv["GOMODCACHE"], "cache", "download"),
		"GOSUMDB", "off",
		"GONOPROXY", "none",
		"GOPRIVATE", "",
		"GOWORK", "off",
		"GOENV", "off",
		"GOTOOLCHAIN", "local",
	}
}

// sources are the files of the checkout that go build reads, leaving out
// the others, some of which the tests write as they run.
func sources(t *testing.T) []zip.File {
	t.Helper()

	var files []zip.File

	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		name := d.Name()
		if d.IsDir() {
			if path != repoRoot && (strings.HasPrefix(name, ".") || name == "tests" || name == "examples") {
				return filepath.SkipDir
			}

			return nil
		}

		if strings.HasSuffix(name, ".go") || name == "go.mod" || name == "go.sum" {
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}

			files = append(files, sourceFile{path: path, name: filepath.ToSlash(rel)})
		}

		return nil
	})
	if err != nil {
		t.Fatalf("listing the sources: %v", err)
	}

	return files
}

type sourceFile struct{ path, name string }

func (f sourceFile) Path() string                 { return f.name }
func (f sourceFile) Lstat() (os.FileInfo, error)  { return os.Lstat(f.path) }
func (f sourceFile) Open() (io.ReadCloser, error) { return os.Open(f.path) }

// GoRunTimeout is how long a go run may take, which compiles first.
const GoRunTimeout = 5 * time.Minute
