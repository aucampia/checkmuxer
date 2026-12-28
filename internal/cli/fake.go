package cli

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
	"github.com/aucampia/checkmuxer/internal/colour"
	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/signals"
)

const (
	fakeToken      = "ghs_githubfake" //nolint:gosec // The fake's own token, which only it accepts.
	formatJSON     = "json"
	formatMarkdown = "markdown"
)

var (
	headSHAPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	failTimesFormat = regexp.MustCompile(`^x([1-9]\d*|\*)$`)
)

// GitHubFakeCmd is `checkmuxer github fake`.
type GitHubFakeCmd struct {
	Run   GitHubFakeRunCmd   `cmd:"" help:"Run a command against a fake GitHub API, then exit with its exit code."`
	Serve GitHubFakeServeCmd `cmd:"" help:"Serve a fake GitHub API until interrupted, printing the environment that points checkmuxer at it."`
}

// fakeFlags are the flags run and serve share.
type fakeFlags struct {
	Addr         string   `default:"127.0.0.1:0"                                                                                                                                              help:"Address to listen on."`
	Repository   string   `default:"octo/example"                                                                                                                                             help:"The repository the fake poses as, and the only one it answers for; octo/example by default." placeholder:"OWNER/NAME"`
	HeadSHA      string   `default:"0000000000000000000000000000000000000000"                                                                                                                 help:"The commit the check runs go on, as CHECKMUXER_HEAD_SHA; forty zeros by default."            name:"head-sha"             placeholder:"SHA"`
	Fail         []string `help:"Fail matching requests: METHOD PATH STATUS [xTIMES], as in 'PATCH check-runs 502 x2'. PATH is below /repos/OWNER/NAME/ unless it starts with /. Repeatable." placeholder:"SPEC"                                                                                 sep:"none"`
	Report       string   `help:"Write the report to FILE rather than to a new temporary file."                                                                                               placeholder:"FILE"                                                                                 type:"path"                 xor:"report"`
	NoReport     bool     `help:"Write no report."                                                                                                                                            xor:"report"`
	ReportFormat string   `default:"markdown"                                                                                                                                                 enum:"markdown,json"                                                                               help:"The report's format." placeholder:"markdown|json"`
	Quiet        bool     `help:"Don't log each request the fake gets."                                                                                                                       short:"q"`

	failures []githubfake.Failure
}

// Validate implements kong's validation hook.
func (f *fakeFlags) Validate() error {
	if !repoPattern.MatchString(f.Repository) {
		return fmt.Errorf("--repository %q isn't OWNER/NAME", f.Repository)
	}

	if !headSHAPattern.MatchString(f.HeadSHA) {
		return fmt.Errorf("--head-sha %q isn't 40 lowercase hex digits", f.HeadSHA)
	}

	f.failures = nil

	for _, spec := range f.Fail {
		failure, err := parseFail(spec, f.Repository)
		if err != nil {
			return err
		}

		f.failures = append(f.failures, failure)
	}

	return nil
}

// parseFail parses a --fail SPEC, METHOD PATH STATUS [xTIMES].
func parseFail(spec, repository string) (githubfake.Failure, error) {
	bad := func(why string) error {
		return fmt.Errorf("--fail %q: %s; want METHOD PATH STATUS [xTIMES], as in 'PATCH check-runs 502 x2'", spec, why)
	}

	fields := strings.Fields(spec)
	if len(fields) != 3 && len(fields) != 4 {
		return githubfake.Failure{}, bad("wrong number of fields")
	}

	method, path := fields[0], fields[1]
	if method == "*" {
		method = ""
	} else if method != strings.ToUpper(method) {
		return githubfake.Failure{}, bad("the method isn't upper case")
	}

	if !strings.HasPrefix(path, "/") {
		path = "/repos/" + repository + "/" + path
	}

	status, err := strconv.Atoi(fields[2])
	if err != nil || status < 100 || status > 599 {
		return githubfake.Failure{}, bad("the status isn't an HTTP status")
	}

	times := 1

	if len(fields) == 4 {
		m := failTimesFormat.FindStringSubmatch(fields[3])
		if m == nil {
			return githubfake.Failure{}, bad("the times aren't x and a number, or x*")
		}

		if m[1] == "*" {
			times = math.MaxInt
		} else if times, err = strconv.Atoi(m[1]); err != nil {
			return githubfake.Failure{}, bad("the times aren't a number")
		}
	}

	failure := githubfake.Failure{Method: method, PathPrefix: path, Times: times, Status: status}

	switch status {
	case http.StatusTooManyRequests:
		failure.Header = map[string]string{"Retry-After": "1"}
	case http.StatusForbidden:
		failure.Body = "API rate limit exceeded"
		failure.ResetIn = time.Second
	}

	return failure, nil
}

// fakeServer is a running fake and what it was started with.
type fakeServer struct {
	paint colour.Painter
	fake  *githubfake.Server
	addr  string
	stop  func() error
	flags *fakeFlags
}

// fakePrefix starts each line of the fake's log.
func fakePrefix(p colour.Painter) string { return p.Dim("checkmuxer: fake:") + " " }

func startFake(flags *fakeFlags, log io.Writer, paint colour.Painter) (*fakeServer, error) {
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", flags.Addr)
	if err != nil {
		return nil, err
	}

	var mu sync.Mutex

	cfg := githubfake.Config{Token: fakeToken, Repository: flags.Repository}
	if !flags.Quiet {
		cfg.OnRequest = func(a githubfake.Answer) {
			mu.Lock()
			defer mu.Unlock()

			fmt.Fprintln(log, fakePrefix(paint)+describeAnswer(paint, a))
		}
	}

	fake := githubfake.NewUnstarted(cfg)
	for _, f := range flags.failures {
		fake.Fail(f)
	}

	return &fakeServer{fake: fake, addr: l.Addr().String(), stop: fake.Start(l), flags: flags, paint: paint}, nil
}

func describeAnswer(p colour.Painter, a githubfake.Answer) string {
	status := a.Status
	if status == 0 {
		status = http.StatusOK
	}

	line := fmt.Sprintf("%s %s %s", a.Method, a.Path, p.Status(status, strconv.Itoa(status)))

	switch {
	case a.Injected:
		line += " " + p.Error("(--fail)")
	case a.Note != "" && status >= http.StatusBadRequest:
		line += ": " + p.Status(status, a.Note)
	case a.Note != "":
		line += ": " + a.Note
	}

	return line
}

func (s *fakeServer) environ() []string {
	return []string{
		"GITHUB_ACTIONS=true",
		"GITHUB_API_URL=http://" + s.addr,
		"GITHUB_REPOSITORY=" + s.flags.Repository,
		"GITHUB_REF=refs/heads/main",
		"GITHUB_TOKEN=" + fakeToken,
		"CHECKMUXER_HEAD_SHA=" + s.flags.HeadSHA,
	}
}

// writeReport writes the report, unless --no-report, and logs where.
func (s *fakeServer) writeReport(log io.Writer, ran *ranCommand) error {
	if s.flags.NoReport {
		return nil
	}

	content, err := renderReport(s.flags.ReportFormat, ran, s.fake.CheckRuns(), s.fake.SARIFUploads())
	if err != nil {
		return err
	}

	path := s.flags.Report
	if path == "" {
		ext := ".md"
		if s.flags.ReportFormat == formatJSON {
			ext = ".json"
		}

		f, err := os.CreateTemp("", "checkmuxer-fake-report-*"+ext)
		if err != nil {
			return err
		}

		path = f.Name()

		_, err = f.Write(content)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return err
		}

		if err := atomicfile.WriteFile(path, content); err != nil {
			return err
		}
	}

	fmt.Fprintln(log, fakePrefix(s.paint)+"report: "+s.paint.Notice(path))

	return nil
}

// GitHubFakeRunCmd is `checkmuxer github fake run`.
type GitHubFakeRunCmd struct {
	fakeFlags `embed:""`

	NoFinalize bool `help:"Don't run checkmuxer finalize after the command, as a workflow's last step does."`

	Dir           string   `help:"Run the command in this directory."                                                     placeholder:"DIR"                                      short:"C"`
	ReportDirName string   `help:"Name NAME in the report as the directory the command ran in." placeholder:"NAME"`
	Env           []string `help:"Set an environment variable for the command, expanding $$VAR in its value. Repeatable." placeholder:"VAR=VAL"                                  sep:"none"     short:"e"`
	Command       []string `arg:""                                                                                        help:"The command to run and its arguments, after --." passthrough:""`
}

// Run implements the command.
func (c *GitHubFakeRunCmd) Run(env *Env) error {
	argv := c.Command
	if len(argv) > 0 && argv[0] == "--" {
		argv = argv[1:]
	}

	if len(argv) == 0 {
		return errors.New("github fake run: no command given after --")
	}

	srv, err := startFake(&c.fakeFlags, env.Stderr, env.Err)
	if err != nil {
		return err
	}
	defer func() {
		if err := srv.stop(); err != nil {
			fmt.Fprintf(env.Stderr, "%sthe fake stopped serving: %v\n", fakePrefix(env.Err), err)
		}
	}()

	job, err := newFakeJob(env)
	if err != nil {
		return err
	}
	defer func() {
		if err := job.remove(); err != nil {
			fmt.Fprintf(env.Stderr, "%scould not remove the job's directory: %v\n", fakePrefix(env.Err), err)
		}
	}()

	//nolint:gocritic // Signals reach the command directly, below; the fake waits for it to end, so its end completes the check runs.
	cmd := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	cmd.Dir = c.Dir
	cmd.Env = append(append(outsideTheJob(env.environ()), srv.environ()...), job.environ...)

	// Each -e sees the ones before it, as a shell's assignments do.
	lookup := func(name string) string {
		for _, v := range slices.Backward(cmd.Env) {
			if value, ok := strings.CutPrefix(v, name+"="); ok {
				return value
			}
		}

		return ""
	}

	for _, kv := range c.Env {
		cmd.Env = append(cmd.Env, os.Expand(kv, lookup))
	}

	cmd.Stdin, cmd.Stdout, cmd.Stderr = env.Stdin, env.Stdout, env.Stderr

	for _, kv := range slices.Concat(srv.environ(), job.environ, c.Env) {
		name, value, _ := strings.Cut(kv, "=")
		fmt.Fprintln(env.Stderr, fakePrefix(env.Err)+env.Err.Dim("env")+" "+name+"="+env.Err.Notice(value))
	}

	fmt.Fprintf(env.Stderr, "%sin %s, run %s\n", fakePrefix(env.Err), env.Err.Notice(cmp.Or(c.Dir, ".")), env.Err.Bold(fmt.Sprintf("%q", argv)))

	// The command shares the terminal's process group, so Ctrl-C and a
	// hangup reach it directly. The fake keeps serving until it exits, so
	// that its end can still complete the check runs; only SIGTERM, which
	// is sent to one process, is passed on.
	// SIGTERM has a channel of its own, so that a SIGINT or SIGHUP can't
	// fill it and get the SIGTERM dropped. Those two are caught only so
	// they don't end the fake, and are never read.
	terms, ignored := make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)
	signals.Notify(ignored, syscall.SIGINT, syscall.SIGHUP)

	defer signal.Stop(terms)
	defer signal.Stop(ignored)

	resume := pauseWorkflowCommands(env)
	defer resume()

	if err := cmd.Start(); err != nil {
		return err
	}

	go func() {
		for sig := range terms {
			if err := cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
				fmt.Fprintf(env.Stderr, "%scould not pass on %v: %v\n", fakePrefix(env.Err), sig, err)
			}
		}
	}()

	exitCode, err := exitCodeOf(cmd.Wait())
	if err != nil {
		resume()

		return err
	}

	if !c.NoFinalize {
		fmt.Fprintln(env.Stderr, fakePrefix(env.Err)+"run checkmuxer finalize, as a workflow's last step does")

		//nolint:gocritic // As the command's: finalize runs to its end, as a workflow's last step does.
		finalize := exec.CommandContext(context.Background(), job.checkmuxer, "finalize")
		finalize.Dir, finalize.Env = c.Dir, cmd.Env
		finalize.Stdout, finalize.Stderr = env.Stdout, env.Stderr

		if err := finalize.Run(); err != nil {
			fmt.Fprintf(env.Stderr, "%s%s\n", fakePrefix(env.Err), env.Err.Error(fmt.Sprintf("checkmuxer finalize: %v", err)))
		}
	}

	resume()

	runs := srv.fake.CheckRuns()
	fmt.Fprintf(env.Stderr, "%s%d check runs\n", fakePrefix(env.Err), len(runs))

	for _, cr := range runs {
		fmt.Fprintln(env.Stderr, fakePrefix(env.Err)+"  "+env.Err.Conclusion(cmp.Or(cr.Conclusion, cr.Status), cr.Describe()))
	}

	summary, err := job.stepSummary()
	if err != nil {
		return err
	}

	if err := srv.writeReport(env.Stderr, &ranCommand{dir: c.Dir, dirName: c.ReportDirName, argv: argv, exitCode: exitCode, stepSummary: summary}); err != nil {
		return err
	}

	if exitCode != 0 {
		return exitCodeError(exitCode)
	}

	return nil
}

// fakeJob is what a GitHub Actions job gives the command: checkmuxer on
// PATH, as a workflow that builds it from the commit puts it, a RUNNER_TEMP
// for its state, and a GITHUB_STEP_SUMMARY for finalize to write to.
type fakeJob struct {
	dir        string
	checkmuxer string
	environ    []string
}

func newFakeJob(env *Env) (*fakeJob, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}

	dir, err := os.MkdirTemp("", "checkmuxer-fake-job-")
	if err != nil {
		return nil, err
	}

	job := &fakeJob{dir: dir, checkmuxer: filepath.Join(dir, "bin", "checkmuxer")}

	for _, sub := range []string{"bin", "runner"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, errors.Join(err, job.remove())
		}
	}

	// A link named checkmuxer, so that a binary named otherwise, such as
	// the one go run builds, is found by that name.
	if err := os.Symlink(self, job.checkmuxer); err != nil {
		return nil, errors.Join(err, job.remove())
	}

	path := filepath.Join(dir, "bin")
	if p, ok := env.Lookup("PATH"); ok && p != "" {
		path += string(os.PathListSeparator) + p
	}

	job.environ = []string{
		"PATH=" + path,
		"RUNNER_TEMP=" + filepath.Join(dir, "runner"),
		"GITHUB_STEP_SUMMARY=" + filepath.Join(dir, "step-summary.md"),
	}

	return job, nil
}

// stepSummary is what the command wrote to GITHUB_STEP_SUMMARY, which is
// nothing when it didn't write the file.
func (j *fakeJob) stepSummary() (string, error) {
	data, err := os.ReadFile(filepath.Join(j.dir, "step-summary.md"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	return string(data), err
}

func (j *fakeJob) remove() error { return os.RemoveAll(j.dir) }

// outsideTheJob drops the variables of a GitHub Actions job the fake runs
// in, such as GITHUB_RUN_ID, so the command sees the same job, and makes the
// same report, wherever it runs.
func outsideTheJob(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		for _, prefix := range []string{"GITHUB_", "RUNNER_", "CHECKMUXER_"} {
			if strings.HasPrefix(kv, prefix) {
				return true
			}
		}

		return false
	})
}

// pauseWorkflowCommands stops a GitHub Actions job that the fake runs in
// from acting on the workflow commands, such as ::error, that run's command
// prints for its fake job, until the returned function is called.
func pauseWorkflowCommands(env *Env) func() {
	if v, _ := env.Lookup("GITHUB_ACTIONS"); v != "true" {
		return func() {}
	}

	resumeToken := rand.Text()
	// Each starts a line of its own, as the job only acts on a command at
	// the start of a line, after output that may not end one, such as the
	// colour reset go-task leaves.
	fmt.Fprintf(env.Stdout, "\n::stop-commands::%s\n", resumeToken)

	var once sync.Once

	return func() {
		once.Do(func() { fmt.Fprintf(env.Stdout, "\n::%s::\n", resumeToken) })
	}
}

func exitCodeOf(err error) (int, error) {
	if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal()), nil
		}

		return exitErr.ExitCode(), nil
	}

	return 0, err
}

// GitHubFakeServeCmd is `checkmuxer github fake serve`.
type GitHubFakeServeCmd struct {
	fakeFlags `embed:""`

	EnvFile string `help:"Also write the environment, as shell exports, to this file." placeholder:"FILE" type:"path"`
}

// Run implements the command.
func (c *GitHubFakeServeCmd) Run(env *Env) error {
	srv, err := startFake(&c.fakeFlags, env.Stderr, env.Err)
	if err != nil {
		return err
	}

	// Caught before the environment is out, as whoever reads it may
	// interrupt at once.
	sigs := make(chan os.Signal, 1)
	signals.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	defer signal.Stop(sigs)

	var b strings.Builder
	for _, kv := range srv.environ() {
		name, value, _ := strings.Cut(kv, "=")
		fmt.Fprintf(&b, "export %s=%s\n", name, value)
	}

	if c.EnvFile != "" {
		if err := atomicfile.WriteFile(c.EnvFile, []byte(b.String())); err != nil {
			return errors.Join(err, srv.stop())
		}
	}

	fmt.Fprint(env.Stdout, "# Paste these into the shell that runs the example:\n"+b.String())

	<-sigs
	signal.Stop(sigs)

	return errors.Join(srv.stop(), srv.writeReport(env.Stderr, nil))
}
