package cli

import (
	"io"
	"math"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/colour"
	"github.com/aucampia/checkmuxer/internal/githubfake"
)

func TestParseFail(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		spec, method, path string
		times              int
	}{
		{"* check-runs 502", "", "/repos/o/r/check-runs", 1},
		{"GET /app 429 x*", "GET", "/app", math.MaxInt},
		{"PATCH check-runs 403 x2", "PATCH", "/repos/o/r/check-runs", 2},
	} {
		got, err := parseFail(tt.spec, "o/r")
		if err != nil || got.Method != tt.method || got.PathPrefix != tt.path || got.Times != tt.times {
			t.Errorf("parseFail(%q) = %+v, %v", tt.spec, got, err)
		}

		if limited := got.Status == 429 || got.Status == 403; limited != (got.Header != nil || got.ResetIn != 0) {
			t.Errorf("parseFail(%q) = %+v, want only a rate limit to say when it lifts", tt.spec, got)
		}
	}

	for spec, want := range map[string]string{
		"GET x":                           "wrong number of fields",
		"get x 500":                       "the method isn't upper case",
		"GET x many":                      "the status isn't",
		"GET x 99":                        "the status isn't",
		"GET x 600":                       "the status isn't",
		"GET x 500 2":                     "the times aren't x",
		"GET x 500 x99999999999999999999": "the times aren't a number",
	} {
		if _, err := parseFail(spec, "o/r"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("parseFail(%q) = %v, want %q", spec, err, want)
		}
	}
}

func TestDescribeAnswer(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		status     int
		note, want string
	}{
		{0, "", "GET /x 200"},
		{200, "noted", "GET /x 200: noted"},
		{422, "noted", "GET /x 422: noted"},
	} {
		got := describeAnswer(colour.New(false), githubfake.Answer{Method: "GET", Path: "/x", Status: tt.status, Note: tt.note})
		if got != tt.want {
			t.Errorf("describeAnswer(%d, %q) = %q, want %q", tt.status, tt.note, got, tt.want)
		}
	}
}

// fakeMain runs `checkmuxer github fake` args with no environment,
// returning the exit code and stderr.
func fakeMain(stdout io.Writer, args ...string) (int, string) {
	var stderr strings.Builder

	code := Main(append([]string{"github", "fake"}, args...), Env{
		Stdin: strings.NewReader(""), Stdout: stdout, Stderr: &stderr,
		Lookup:  func(string) (string, bool) { return "", false },
		Environ: func() []string { return nil },
	})

	return code, stderr.String()
}

func TestFakeRunFails(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	run := []string{"run", "--no-finalize", "--quiet"}

	for _, tt := range []struct {
		name string
		args []string
		code int
		want string
	}{
		{"no command", []string{"--no-report", "--"}, 1, "no command given"},
		{"a taken address", []string{"--addr", l.Addr().String(), "--", "true"}, 1, "address already in use"},
		{"an unknown command", []string{"--no-report", "--", "no-such-command-checkmuxer"}, 1, "not found"},
		{"a signalled command", []string{"--no-report", "--", "sh", "-c", "kill -KILL $$"}, 128 + 9, "0 check runs"},
		{"a step summary that can't be read", []string{"--no-report", "--", "sh", "-c", `PATH=/usr/bin:/bin mkdir "$GITHUB_STEP_SUMMARY"`}, 1, "is a directory"},
		{"a report below a file", []string{"--report", filepath.Join(file, "report"), "--", "true"}, 1, "not a directory"},
		{"a report that is a directory", []string{"--report", dir, "--", "true"}, 1, "file exists"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, stderr := fakeMain(io.Discard, append(run, tt.args...)...)
			if code != tt.code || !strings.Contains(stderr, tt.want) {
				t.Errorf("exit %d, want %d and %q in:\n%s", code, tt.code, tt.want, stderr)
			}
		})
	}

	t.Run("nowhere to put the job", func(t *testing.T) {
		t.Setenv("TMPDIR", filepath.Join(dir, "missing"))

		code, stderr := fakeMain(io.Discard, append(run, "--no-report", "--", "true")...)
		if code != 1 || !strings.Contains(stderr, "no such file or directory") {
			t.Errorf("exit %d:\n%s", code, stderr)
		}
	})
}

// signalOnWrite is a stdout that sends the test process signals on its first
// write, returning once each has been delivered to every channel catching it.
type signalOnWrite struct {
	t       *testing.T
	signals []syscall.Signal
	once    sync.Once
	strings.Builder
}

func (w *signalOnWrite) Write(p []byte) (int, error) {
	w.once.Do(func() {
		for _, sig := range w.signals {
			delivered := make(chan os.Signal, 1)
			signal.Notify(delivered, sig)

			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				w.t.Error(err)
			} else {
				<-delivered
			}

			signal.Stop(delivered)
		}
	})

	return w.Builder.Write(p)
}

// catchSIGTERM keeps the SIGTERM a test sends from killing the tests when the
// code under test doesn't catch it.
func catchSIGTERM(t *testing.T) {
	t.Helper()

	absorbed := make(chan os.Signal, 1)
	signal.Notify(absorbed, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(absorbed) })
}

// It sends signals to the test process, so it doesn't run in parallel.
func TestFakeRunPassesOnOnlySIGTERM(t *testing.T) {
	catchSIGTERM(t)

	var stdout strings.Builder

	// The terminal gives the command its own SIGINT and SIGHUP.
	code, stderr := fakeMain(&stdout, "run", "--no-finalize", "--no-report", "--", "sh", "-c",
		`trap 'echo term; exit 7' TERM; trap 'exit 8' INT HUP; kill -INT $PPID; kill -HUP $PPID; kill -TERM $PPID; i=0; while [ $i -lt 3000 ]; do /bin/sleep 0.01; i=$((i+1)); done; exit 9`)
	if code != 7 || stdout.String() != "term\n" {
		t.Errorf("exit %d, stdout %q:\n%s", code, stdout.String(), stderr)
	}
}

// It sends signals to the test process, so it doesn't run in parallel.
func TestFakeRunKeepsASIGTERMThatFollowsASIGINT(t *testing.T) {
	catchSIGTERM(t)

	// Under Actions, run writes to stdout once it catches signals and before
	// it starts the command, so neither signal has been taken off yet.
	stdout := &signalOnWrite{t: t, signals: []syscall.Signal{syscall.SIGINT, syscall.SIGTERM}}

	var stderr strings.Builder

	code := Main([]string{"github", "fake", "run", "--no-finalize", "--no-report", "--quiet", "--", "sleep", "5"}, Env{
		Stdin: strings.NewReader(""), Stdout: stdout, Stderr: &stderr,
		Lookup: func(name string) (string, bool) {
			if name == "GITHUB_ACTIONS" {
				return "true", true
			}

			return "", false
		},
		Environ: os.Environ,
	})
	if code != 128+int(syscall.SIGTERM) {
		t.Errorf("exit %d, want the command killed by SIGTERM:\n%s", code, stderr.String())
	}
}

// It needs its port to stay free, so it doesn't run in parallel.
func TestFakeServeStopsOnAnEnvFileItCannotWrite(t *testing.T) {
	listen := func(addr string) net.Listener {
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", addr)
		if err != nil {
			t.Fatal(err)
		}

		return l
	}

	l := listen("127.0.0.1:0")
	addr := l.Addr().String()

	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	code, stderr := fakeMain(io.Discard, "serve", "--quiet", "--addr", addr, "--env-file", t.TempDir())
	if code != 1 || !strings.Contains(stderr, "file exists") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}

	// Fails while the fake still listens there.
	if err := listen(addr).Close(); err != nil {
		t.Fatal(err)
	}
}

// It sends signals to the test process, so it doesn't run in parallel.
func TestFakeServeWithoutAnEnvFile(t *testing.T) {
	catchSIGTERM(t)

	// The SIGTERM arrives as soon as serve prints the environment.
	stdout := &signalOnWrite{t: t, signals: []syscall.Signal{syscall.SIGTERM}}
	done := make(chan int, 1)

	go func() {
		code, _ := fakeMain(stdout, "serve", "--quiet", "--no-report")
		done <- code
	}()

	select {
	case code := <-done:
		if code != 0 || !strings.Contains(stdout.String(), "export CHECKMUXER_HEAD_SHA=") {
			t.Errorf("exit %d, stdout:\n%s", code, stdout.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("serve didn't stop on SIGTERM")
	}
}
