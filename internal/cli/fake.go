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
	"github.com/aucampia/checkmuxer/internal/values"
)

const (
	fakeToken      = "ghs_githubfake" //nolint:gosec // The fake's own token, which only it accepts.
	formatJSON     = "json"
	formatMarkdown = "markdown"
	// groupSignalDelay is how long after the command's end a SIGTERM is still
	// taken to be the command's.
	groupSignalDelay = 100 * time.Millisecond
)

// GitHubFakeCmd is `checkmuxer github fake`.
type GitHubFakeCmd struct {
	Run   GitHubFakeRunCmd   `cmd:"" help:"Run a command against a fake GitHub API, then exit with its exit code."`
	Serve GitHubFakeServeCmd `cmd:"" help:"Serve a fake GitHub API until interrupted, printing the environment that points checkmuxer at it."`
}

// fakeFlags are the flags run and serve share.
type fakeFlags struct {
	Addr         values.Address    `cmenv:"CHECKMUXER_FAKE_ADDR" default:"127.0.0.1:0"                                                                                                                                              help:"Address to listen on."`
	Repo         values.Repository `cmenv:"CHECKMUXER_FAKE_REPO" default:"octo/example"                                                                                                                                             help:"The repository the fake poses as, and the only one it answers for; octo/example by default." placeholder:"OWNER/NAME"`
	HeadSHA      values.SHA1       `cmenv:"CHECKMUXER_FAKE_HEAD_SHA" default:"0000000000000000000000000000000000000000"                                                                                                                 help:"The commit the check runs go on, as CHECKMUXER_HEAD_SHA; forty zeros by default."            name:"head-sha"             placeholder:"SHA"`
	Fail         []values.Failure  `help:"Fail matching requests: METHOD PATH STATUS [xTIMES], as in 'PATCH check-runs 502 x2'. PATH is below /repos/OWNER/NAME/ unless it starts with /. Repeatable." placeholder:"SPEC"                                                                                 sep:"none"`
	Report       string            `cmenv:"CHECKMUXER_FAKE_REPORT" help:"Write the report to FILE rather than to a new temporary file."                                                                                               placeholder:"FILE"                                                                                 type:"path"                 exclusive:"report"`
	NoReport     bool              `cmenv:"CHECKMUXER_FAKE_NO_REPORT" help:"Write no report."                                                                                                                                            exclusive:"report"`
	ReportFormat string            `cmenv:"CHECKMUXER_FAKE_REPORT_FORMAT" default:"markdown"                                                                                                                                                 enum:"markdown,json"                                                                               help:"The report's format, markdown by default." placeholder:"markdown|json"`
	Quiet        bool              `cmenv:"CHECKMUXER_FAKE_QUIET" help:"Don't log each request the fake gets."                                                                                                                       short:"q"`
}

// Validate implements kong's validation hook.
func (f *fakeFlags) Validate() error {
	if f.Repo == "" {
		return errors.New("--repo is empty")
	}

	return nil
}

// failure is a --fail as the fake takes it, with its path below repository.
func failure(f values.Failure, repository string) githubfake.Failure {
	path := f.Path
	if !strings.HasPrefix(path, "/") {
		path = "/repos/" + repository + "/" + path
	}

	times := f.Times
	if times < 0 {
		times = math.MaxInt
	}

	out := githubfake.Failure{Method: f.Method, PathPrefix: path, Times: times, Status: f.Status}

	switch f.Status {
	case http.StatusTooManyRequests:
		out.Header = map[string]string{"Retry-After": "1"}
	case http.StatusForbidden:
		out.Body = "API rate limit exceeded"
		out.ResetIn = time.Second
	}

	return out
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
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", string(flags.Addr))
	if err != nil {
		return nil, err
	}

	var mu sync.Mutex

	cfg := githubfake.Config{Token: fakeToken, Repository: string(flags.Repo)}
	if !flags.Quiet {
		cfg.OnRequest = func(a githubfake.Answer) {
			mu.Lock()
			defer mu.Unlock()

			fmt.Fprintln(log, fakePrefix(paint)+describeAnswer(paint, a))
		}
	}

	fake := githubfake.NewUnstarted(cfg)
	for _, f := range flags.Fail {
		fake.Fail(failure(f, string(flags.Repo)))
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
		"GITHUB_REPOSITORY=" + string(s.flags.Repo),
		"GITHUB_REF=refs/heads/main",
		"GITHUB_TOKEN=" + fakeToken,
		"CHECKMUXER_HEAD_SHA=" + string(s.flags.HeadSHA),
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

	NoFinalize bool `cmenv:"CHECKMUXER_FAKE_NO_FINALIZE" help:"Don't run checkmuxer finalize --all-namespaces after the command, as a workflow's last step does."`

	Dir           string              `help:"Run the command in this directory."                                                     placeholder:"DIR"                                      short:"C"`
	ReportDirName string              `help:"Name NAME in the report as the directory the command ran in." placeholder:"NAME"`
	Env           []values.Assignment `help:"Set an environment variable for the command, expanding $$VAR in its value. Repeatable." placeholder:"VAR=VAL"                                  sep:"none"     short:"e"`
	Command       []string            `arg:""                                                                                        help:"The command to run and its arguments, after --." passthrough:""`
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

	// The command shares the terminal's process group, so Ctrl-C and a
	// hangup reach it directly. The fake keeps serving until it exits, so
	// that its end can still complete the check runs; only SIGTERM, which
	// is sent to one process, is passed on, to the command or to finalize.
	// All are caught from here on, so that none ends the fake with its job's
	// directory left behind, and one that comes before the command starts is
	// given to it. Each has a channel of its own, so that one can't fill it
	// and get another dropped.
	terms := make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)

	defer signal.Stop(terms)

	var early []chan os.Signal

	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGHUP} {
		c := make(chan os.Signal, 1)
		signals.Notify(c, sig)

		defer signal.Stop(c)

		early = append(early, c)
	}

	// Never read: it keeps SIGINT and SIGHUP from ending the fake once the
	// command has started.
	ignored := make(chan os.Signal, 1)
	signals.Notify(ignored, syscall.SIGINT, syscall.SIGHUP)

	defer signal.Stop(ignored)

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

	//nolint:gocritic // Signals reach the command directly or are passed on to it; the fake waits for it to end, so its end completes the check runs.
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
		cmd.Env = append(cmd.Env, os.Expand(string(kv), lookup))
	}

	cmd.Stdin, cmd.Stdout, cmd.Stderr = env.Stdin, env.Stdout, env.Stderr

	for _, kv := range slices.Concat(srv.environ(), job.environ, assignments(c.Env)) {
		name, value, _ := strings.Cut(kv, "=")
		fmt.Fprintln(env.Stderr, fakePrefix(env.Err)+env.Err.Dim("env")+" "+name+"="+env.Err.Notice(value))
	}

	fmt.Fprintf(env.Stderr, "%sin %s, run %s\n", fakePrefix(env.Err), env.Err.Notice(cmp.Or(c.Dir, ".")), env.Err.Bold(fmt.Sprintf("%q", argv)))

	resume := pauseWorkflowCommands(env)
	defer resume()

	if err := cmd.Start(); err != nil {
		return err
	}

	// Stop returns once c holds what has arrived. One that arrives while cmd
	// starts may reach it from the terminal too: twice is better than not at all.
	for _, c := range early {
		signal.Stop(c)

		select {
		case sig := <-c:
			signalProcess(env, cmd.Process, sig)
		default:
		}
	}

	exitCode, err := exitCodeOf(waitPassingOn(env, cmd, terms))
	if err != nil {
		resume()

		return err
	}

	if !c.NoFinalize {
		fmt.Fprintln(env.Stderr, fakePrefix(env.Err)+"run checkmuxer finalize --all-namespaces, as a workflow's last step does")

		//nolint:gocritic // As the command's: a SIGTERM is passed on to it, below.
		finalize := exec.CommandContext(context.Background(), job.checkmuxer, "finalize", "--all-namespaces")
		finalize.Dir, finalize.Env = c.Dir, cmd.Env
		finalize.Stdout, finalize.Stderr = env.Stdout, env.Stderr

		// A SIGTERM sent to the whole process group, which ended the command,
		// must not stop finalize too. The fake's copy of it may be handled
		// after the command's end is seen, so it is given a moment to arrive.
		select {
		case <-terms:
		case <-time.After(groupSignalDelay):
		}

		err := finalize.Start()
		if err == nil {
			err = waitPassingOn(env, finalize, terms)
		}

		if err != nil {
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

// waitPassingOn waits for the started cmd to end, passing on to it each signal
// from sigs, including one that sigs already holds.
func waitPassingOn(env *Env, cmd *exec.Cmd, sigs chan os.Signal) error {
	done := make(chan struct{})

	var passing sync.WaitGroup

	passing.Go(func() {
		for {
			select {
			case <-done:
				return
			case sig := <-sigs:
				signalProcess(env, cmd.Process, sig)
			}
		}
	})

	err := cmd.Wait()

	close(done)
	passing.Wait()

	return err
}

// signalProcess sends p the signal, unless it has ended.
func signalProcess(env *Env, p *os.Process, sig os.Signal) {
	if err := p.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		fmt.Fprintf(env.Stderr, "%scould not pass on %v: %v\n", fakePrefix(env.Err), sig, err)
	}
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

// jobVariables are those of checkmuxer's that say which job it reports for,
// and as whom, and CHECKMUXER_REPORT, which would leave the fake nothing to
// show. The others are how the person wants checkmuxer to behave, so
// they reach the fake's command, but for checkVariables, which set up one
// check.
var jobVariables = []string{
	"CHECKMUXER_TOKEN", "CHECKMUXER_APP_CLIENT_ID", "CHECKMUXER_APP_PRIVATE_KEY",
	"CHECKMUXER_HEAD_SHA", "CHECKMUXER_STATE_DIR", "CHECKMUXER_SCOPE", "CHECKMUXER_DRY_RUN",
	"CHECKMUXER_NAMESPACE", "CHECKMUXER_NAMESPACE_SEPARATOR", "CHECKMUXER_REPORT",
}

// outsideTheJob drops the variables of a GitHub Actions job the fake runs
// in, such as GITHUB_RUN_ID, so the command sees the same job, and makes the
// same report, wherever it runs.
func outsideTheJob(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")

		for _, prefix := range []string{"GITHUB_", "RUNNER_", "CHECKMUXER_FAKE_"} {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		}

		return slices.Contains(jobVariables, name) || slices.Contains(checkVariables, name)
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

func assignments(a []values.Assignment) []string {
	out := make([]string, len(a))
	for i, v := range a {
		out[i] = string(v)
	}

	return out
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
