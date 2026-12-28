package cli

import (
	"io"
	"math"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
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

// It sends signals to the test process, so it doesn't run in parallel.
func TestFakeRunPassesOnOnlySIGTERM(t *testing.T) {
	// A SIGTERM still on its way once run stops catching it would kill the test.
	absorbed := make(chan os.Signal, 1)
	signal.Notify(absorbed, syscall.SIGTERM)

	defer signal.Stop(absorbed)

	var stdout strings.Builder

	// The terminal gives the command its own SIGINT. run holds one signal at a
	// time, so the SIGTERM is sent until it arrives.
	code, stderr := fakeMain(&stdout, "run", "--no-finalize", "--no-report", "--", "sh", "-c",
		`trap 'echo term; exit 7' TERM; trap 'exit 8' INT; kill -INT $PPID; i=0; while [ $i -lt 3000 ] && kill -TERM $PPID; do /bin/sleep 0.01; i=$((i+1)); done; exit 9`)
	if code != 7 || stdout.String() != "term\n" {
		t.Errorf("exit %d, stdout %q:\n%s", code, stdout.String(), stderr)
	}
}

func TestFakeServeFailsOnAnEnvFileItCannotWrite(t *testing.T) {
	t.Parallel()

	code, stderr := fakeMain(io.Discard, "serve", "--quiet", "--env-file", t.TempDir())
	if code != 1 || !strings.Contains(stderr, "file exists") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
}

// It sends signals to the test process, so it doesn't run in parallel.
func TestFakeServeWithoutAnEnvFile(t *testing.T) {
	// serve starts catching the signal only after printing the environment,
	// so this keeps an early one from killing the test, and it is sent again.
	absorbed := make(chan os.Signal, 1)
	signal.Notify(absorbed, syscall.SIGTERM)

	defer signal.Stop(absorbed)

	var stdout strings.Builder

	done := make(chan int, 1)

	go func() {
		code, _ := fakeMain(&stdout, "serve", "--quiet", "--no-report")
		done <- code
	}()

	deadline := time.After(30 * time.Second)

	for {
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}

		select {
		case code := <-done:
			if code != 0 || !strings.Contains(stdout.String(), "export CHECKMUXER_HEAD_SHA=") {
				t.Errorf("exit %d, stdout:\n%s", code, stdout.String())
			}

			return
		case <-deadline:
			t.Fatal("serve didn't stop on SIGTERM")
		case <-time.After(10 * time.Millisecond):
		}
	}
}
