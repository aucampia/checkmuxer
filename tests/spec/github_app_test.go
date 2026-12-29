package spec_test

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

var installMsg = regexp.MustCompile(`Required user action: install the app \S+ there, on`)

func wantExit(t *testing.T, res spec.Result, code int) {
	t.Helper()

	if res.ExitCode != code {
		t.Fatalf("exit code = %d, want %d\nstdout: %s\nstderr: %s", res.ExitCode, code, res.Stdout, res.Stderr)
	}
}

func wantContains(t *testing.T, what, got string, wants ...string) {
	t.Helper()

	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

func wantLacks(t *testing.T, what, got string, nots ...string) {
	t.Helper()

	for _, n := range nots {
		if strings.Contains(got, n) {
			t.Errorf("%s has %q:\n%s", what, n, got)
		}
	}
}

func wantRepoCreds(t *testing.T, w *spec.AppWorld, repo string, id int64, slug, clientID string, key spec.App) {
	t.Helper()

	want := spec.AppVarValues(t, id, slug, clientID, key)

	if got := w.Fake.RepoVariables(repo); !maps.Equal(got, want) {
		t.Errorf("%s's variables = %v, want %v", repo, got, want)
	}

	if got, _ := w.Fake.RepoSecret(repo, spec.SecretKey); got != key.KeyPEM {
		t.Errorf("%s's secret isn't the key", repo)
	}
}

func wantNoRepoCreds(t *testing.T, w *spec.AppWorld, repo string) {
	t.Helper()

	if got := w.Fake.RepoVariables(repo); len(got) != 0 {
		t.Errorf("%s's variables = %v, want none", repo, got)
	}

	if _, ok := w.Fake.RepoSecret(repo, spec.SecretKey); ok {
		t.Errorf("%s still has the secret", repo)
	}
}

func wantNoChanges(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	for _, r := range w.Changes() {
		t.Errorf("changed something: %s %s", r.Method, r.Path)
	}
}

// wantOpened checks that the browser was opened on exactly the pages wants
// names, in any order, since each page is opened in the background.
func wantOpened(t *testing.T, w *spec.AppWorld, wants ...string) {
	t.Helper()

	got := slices.Sorted(slices.Values(w.Opened(t)))
	if want := slices.Sorted(slices.Values(wants)); !slices.Equal(got, want) {
		t.Errorf("opened %v, want %v in any order", got, want)
	}
}

func regexpQuote(s string) *regexp.Regexp { return regexp.MustCompile(regexp.QuoteMeta(s)) }

func orgItem(visibility string) githubfake.OrgItem {
	return githubfake.OrgItem{Value: "x", Visibility: visibility}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// readFile is the file's content, failing the test when it can't be read.
func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// removeAtCleanup deletes path once the test is done.
func removeAtCleanup(t *testing.T, path string) {
	t.Helper()

	t.Cleanup(func() {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
	})
}

// B14: a command a `github app` command suggests names the host and data
// directory it used, the data directory as an absolute path, unless it is
// the default under HOME, so it acts on the same ones from any directory.
func TestGitHubAppSuggestedCommandsNameTheHostAndDataDirectory(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		env  []string
		args []string
		// want is the data directory in the command, relative to the
		// working directory; none when empty.
		want string
	}{
		{"the default under HOME", []string{"XDG_DATA_HOME", ""}, nil, ""},
		{"XDG_DATA_HOME, relative and so ignored", []string{"XDG_DATA_HOME", "xdg"}, nil, ""},
		{"CHECKMUXER_DATA_DIR, relative", []string{"CHECKMUXER_DATA_DIR", "env"}, nil, "env"},
		{"--data-dir, relative, over CHECKMUXER_DATA_DIR", []string{"CHECKMUXER_DATA_DIR", "env"}, []string{"--data-dir", "flag"}, "flag"},
		// Without --data-dir, CHECKMUXER_DATA_DIR would take over.
		{"--data-dir the default under HOME, over CHECKMUXER_DATA_DIR", []string{"CHECKMUXER_DATA_DIR", "env"},
			[]string{"--data-dir", "home/.local/share/checkmuxer"}, "home/.local/share/checkmuxer"},
		// The default under a relative HOME depends on the directory.
		{"the default under a relative HOME", []string{"XDG_DATA_HOME", "", "HOME", "home"}, nil, "home/.local/share/checkmuxer"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
			w.Env = w.Env.With(append([]string{"HOME", filepath.Join(w.WorkDir(), "home")}, tt.env...)...)
			res := w.App(t, append([]string{"install", "--repo", spec.OrgRepo}, tt.args...)...)

			wantExit(t, res, 1)

			// The host came from GH_HOST, and goes in the command all the same.
			want := "github app create --owner acme --hostname " + spec.AppHost
			if tt.want != "" {
				want += " --data-dir " + spec.ShellWord(filepath.Join(w.WorkDir(), tt.want))
			}

			wantContains(t, "stderr", res.Stderr, want+"`")
		})
	}
}

// B14: a data directory is taken as the system resolves it, so ".." under
// a symlinked directory names the directory the system would, which the
// commands it suggests name too.
func TestGitHubAppDataDirectoryUnderASymlinkedDirectory(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		// env and args give the data directory, from link, which is
		// real/sub, with WORK for the working directory's parent.
		env  []string
		args []string
		want string
	}{
		{"XDG_DATA_HOME, relative and so ignored", []string{"XDG_DATA_HOME", "../xdg", "HOME", "WORK/link/../home"}, nil, "real/home/.local/share/checkmuxer"},
		{"--data-dir, absolute", nil, []string{"--data-dir", "WORK/link/../data"}, "real/data"},
		{"XDG_DATA_HOME, absolute", []string{"XDG_DATA_HOME", "WORK/link/../xdg"}, nil, "real/xdg/checkmuxer"},
		{"the default under HOME", []string{"XDG_DATA_HOME", "", "HOME", "WORK/link/../home"}, nil, "real/home/.local/share/checkmuxer"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
			sub := filepath.Join(w.WorkDir(), "real", "sub")
			link := filepath.Join(w.WorkDir(), "link")

			if err := os.MkdirAll(sub, 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.Symlink(sub, link); err != nil {
				t.Fatal(err)
			}

			in := w.In(link)
			in.Env = in.Env.With("PWD", link)

			for i := 0; i+1 < len(tt.env); i += 2 {
				in.Env[tt.env[i]] = strings.ReplaceAll(tt.env[i+1], "WORK", w.WorkDir())
			}

			args := []string{"create", "--key-store", "file"}
			for _, a := range tt.args {
				args = append(args, strings.ReplaceAll(a, "WORK", w.WorkDir()))
			}

			res := in.App(t, args...)

			wantExit(t, res, 0)
			wantContains(t, "stdout", res.Stdout, "record the app in "+filepath.Join(w.WorkDir(), tt.want, "apps.yaml"))
		})
	}
}

// A default data directory that can't be resolved doesn't stop a command
// given another one, whose suggestions name it.
func TestGitHubAppDataDirGivenBesideABrokenDefault(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
	home := filepath.Join(w.WorkDir(), "home")
	share := filepath.Join(home, ".local", "share")

	if err := os.MkdirAll(share, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(w.WorkDir(), "gone"), filepath.Join(share, "checkmuxer")); err != nil {
		t.Fatal(err)
	}

	data := filepath.Join(w.WorkDir(), "data")
	w.Env = w.Env.With("HOME", home, "XDG_DATA_HOME", "")
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--data-dir", data)

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "create --owner acme --hostname "+spec.AppHost+" --data-dir "+spec.ShellWord(data)+"`")
}

// A data directory whose path goes through a file is refused, as the
// system refuses it, rather than taken to name another directory.
func TestGitHubAppDataDirThroughAFileIsRefused(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
	file := filepath.Join(w.WorkDir(), "file")

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--data-dir", file+"/../data")

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, file+" isn't a directory")
}

// A data directory whose path goes out of a directory that isn't there is
// refused, as the system refuses it, rather than taken to name another
// directory.
func TestGitHubAppDataDirOutOfAMissingDirectoryIsRefused(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
	missing := filepath.Join(w.WorkDir(), "missing")
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--data-dir", missing+"/../data")

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, missing+" doesn't exist")
}

// A data directory whose path goes out of a directory the system won't
// search is refused, as the system refuses it, rather than taken to name
// the directory beside it: not by its own path, nor through a symlink.
func TestGitHubAppDataDirOutOfAnUnsearchableDirectoryIsRefused(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root searches every directory")
	}

	w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
	locked := filepath.Join(w.WorkDir(), "locked")

	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(filepath.Join(w.WorkDir(), "data"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(locked+"/../data", filepath.Join(w.WorkDir(), "link")); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o700); err != nil {
			t.Error(err)
		}
	})

	for name, dir := range map[string]string{
		"by its path":       locked + "/../data",
		"through a symlink": filepath.Join(w.WorkDir(), "link"),
	} {
		t.Run(name, func(t *testing.T) {
			res := w.App(t, "install", "--repo", spec.OrgRepo, "--data-dir", dir)

			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "permission denied")
		})
	}
}

// A data directory whose symlinks add up to more than the system follows
// in one path is refused, as the system refuses it, though each part is
// within the limit alone.
func TestGitHubAppDataDirThroughTooManySymlinksIsRefused(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
	work := w.WorkDir()

	dest := filepath.Join(work, "dest")
	outer := filepath.Join(work, "outer")

	for _, dir := range []string{dest, outer} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Each chain is 21 links, and the path goes through both.
	inner := symlinkChain(t, outer, dest)
	outerLink := symlinkChain(t, work, outer)
	path := filepath.Join(outerLink, filepath.Base(inner))

	if _, err := os.Stat(path); !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("stat %s = %v, want too many levels of symbolic links", path, err)
	}

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--data-dir", path)

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "too many levels of symbolic links")
}

// symlinkChain makes 21 symlinks in dir, each to the one before and the
// first to to, and returns the last.
func symlinkChain(t *testing.T, dir, to string) string {
	t.Helper()

	prev := to

	for i := 1; i <= 21; i++ {
		link := filepath.Join(dir, fmt.Sprintf("l%d", i))
		if err := os.Symlink(prev, link); err != nil {
			t.Fatal(err)
		}

		prev = link
	}

	return prev
}

// A relative data directory is judged as the system does, from where the
// command runs, not from the working directory's name, which can go
// through symlinks of its own; and a path too long for the system is
// refused, though its parts are short.
func TestGitHubAppDataDirIsJudgedAsGiven(t *testing.T) {
	t.Parallel()

	t.Run("a relative one from a working directory named through symlinks", func(t *testing.T) {
		t.Parallel()

		w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
		work := w.WorkDir()
		dest := filepath.Join(work, "dest")

		if err := os.MkdirAll(filepath.Join(dest, "data"), 0o700); err != nil {
			t.Fatal(err)
		}

		// dest is named by 21 links from work, and holds 21 links to itself.
		named := symlinkChain(t, work, dest)
		inner := filepath.Base(symlinkChain(t, dest, dest))
		in := w.In(dest)
		in.Env = in.Env.With("PWD", named)
		res := in.App(t, "install", "--repo", spec.OrgRepo, "--data-dir", inner+"/data")

		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "--data-dir "+spec.ShellWord(filepath.Join(dest, "data"))+"`")
	})

	t.Run("a path too long", func(t *testing.T) {
		t.Parallel()

		w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
		res := w.App(t, "install", "--repo", spec.OrgRepo, "--data-dir", w.WorkDir()+strings.Repeat("/.", 2100)+"/data")

		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "file name too long")
	})
}

// An empty --data-dir is refused, rather than taken for an omitted one,
// which would act on the App record at the default.
func TestGitHubAppEmptyDataDirIsRefused(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--data-dir", "")

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "--data-dir is empty")
}

// A default data directory that goes through a symlink, or has a "..", is
// named in the suggested commands, since the link can lead elsewhere from
// another directory.
func TestGitHubAppDefaultThroughASymlinkIsNamed(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		home func(work string) string
		want string // the data directory, relative to the working directory
	}{
		{"a symlink", func(work string) string { return filepath.Join(work, "link") }, "target/.local/share/checkmuxer"},
		{"a .. after a symlink", func(work string) string { return work + "/link/../home" }, "home/.local/share/checkmuxer"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
			work := w.WorkDir()

			if err := os.Mkdir(filepath.Join(work, "target"), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.Symlink(filepath.Join(work, "target"), filepath.Join(work, "link")); err != nil {
				t.Fatal(err)
			}

			w.Env = w.Env.With("HOME", tt.home(work), "XDG_DATA_HOME", "")
			res := w.App(t, "install", "--repo", spec.OrgRepo)

			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "--data-dir "+spec.ShellWord(filepath.Join(work, tt.want))+"`")
		})
	}
}

// A relative data directory is taken from the directory the system says the
// command runs in, not from $PWD, which can name it through a bind mount
// whose parent is another.
func TestGitHubAppRelativeDataDirIgnoresAMisleadingPWD(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)
	work := w.WorkDir()
	project := filepath.Join(work, "work", "project")
	mount := filepath.Join(work, "mnt", "project")

	for _, dir := range []string{project, mount} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	opts := w.Options()
	// Through sh, so that a system without unshare skips as one that won't
	// let it mount does.
	probe := `unshare -Urm sh -c 'mount --bind "$1" "$2"' sh "$1" "$2"`
	if res := spec.Run(t, opts, "sh", "-c", probe, "sh", project, mount); res.ExitCode != 0 {
		t.Skip("no user namespace to bind mount in")
	}

	// It runs in project, and $PWD says it is in the mount of it.
	res := spec.Run(t, opts,
		"unshare", "-Urm", "sh", "-c", `mount --bind "$1" "$2" && cd "$1" && m="$2" && shift 2 && exec env PWD="$m" "$@"`, "sh", project, mount,
		spec.Binary(), "github", "app", "install", "--repo", spec.OrgRepo, "--data-dir", "../data")

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "--data-dir "+spec.ShellWord(filepath.Join(work, "work", "data"))+"`")
}

// A data directory through a link of /proc that names a process's own
// directory is refused, since the directory it leads to changes with the
// process, and with the mounts it sees.
func TestGitHubAppDataDirThroughAProcLinkIsRefused(t *testing.T) {
	t.Parallel()

	if _, err := os.Stat("/proc/self/cwd"); err != nil {
		t.Skip("no /proc/self/cwd")
	}

	for _, tt := range []struct {
		name string
		env  []string
		args func(work string) []string
	}{
		{"given", nil, func(string) []string { return []string{"--data-dir", "/proc/self/cwd/data"} }},
		{"through a symlink", nil, func(work string) []string { return []string{"--data-dir", filepath.Join(work, "proc") + "/data"} }},
		{"the default under HOME", []string{"HOME", "/proc/self/cwd", "XDG_DATA_HOME", ""}, func(string) []string { return nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{}).Elsewhere(t)

			if err := os.Symlink("/proc/self/cwd", filepath.Join(w.WorkDir(), "proc")); err != nil {
				t.Fatal(err)
			}

			w.Env = w.Env.With(tt.env...)
			res := w.App(t, append([]string{"install", "--repo", spec.OrgRepo}, tt.args(w.WorkDir())...)...)

			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "a link of /proc")
		})
	}
}
