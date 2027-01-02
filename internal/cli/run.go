package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/alecthomas/kong"

	"github.com/aucampia/checkmuxer/internal/auth"
	"github.com/aucampia/checkmuxer/internal/checks"
	"github.com/aucampia/checkmuxer/internal/config"
	"github.com/aucampia/checkmuxer/internal/findings"
	"github.com/aucampia/checkmuxer/internal/github"
	"github.com/aucampia/checkmuxer/internal/runner"
	"github.com/aucampia/checkmuxer/internal/state"
)

const (
	tailLines = 200
	// Stays under GitHub's 65,535 character limit on output.text, with room
	// for the code fence.
	tailBytes = 60_000
	// With --findings-format, the text holds the findings as well as the tail.
	formatTailBytes = 30_000
	// The list of findings has formatTailBytes too.
	listedFindings = 50
	maxAnnotations = 1_000
	maxDocument    = 64 << 20
)

// RunCmd is `checkmuxer run`.
type RunCmd struct {
	jobFlags

	Name         string   `cmenv:"CHECKMUXER_NAME" help:"The check run's name, by default the command's base name. A variable can give it too." short:"n"`
	Format       string   `cmenv:"CHECKMUXER_FINDINGS_FORMAT" default:"" enum:",sarif,gitlab" help:"Read stdout as a SARIF or GitLab Code Quality document: summarise and annotate its findings, and fail on any." name:"findings-format" placeholder:"sarif|gitlab"`
	FindingsFile string   `cmenv:"CHECKMUXER_FINDINGS_FILE" help:"With --findings-format, read the document from this file the command writes, rather than from stdout." name:"findings-file" placeholder:"PATH"`
	CodeScanning bool     `cmenv:"CHECKMUXER_CODE_SCANNING" help:"With --findings-format sarif, also upload the SARIF to code scanning." name:"code-scanning"`
	Command      []string `arg:"" help:"The command to run and its arguments, after --." passthrough:""`
}

// Validate implements kong's validation hook. A variable that doesn't apply
// to the format is ignored, so that turning the format off, or code scanning
// set for a whole job, fails no run, while its option is refused.
func (c *RunCmd) Validate(kctx *kong.Context) error {
	if c.CodeScanning && c.Format != findings.SARIF {
		if !fromVariable(kctx, "code-scanning") {
			return errors.New("--code-scanning needs --findings-format sarif")
		}

		c.CodeScanning = false
	}

	if c.FindingsFile != "" && c.Format == "" {
		if !fromVariable(kctx, "findings-file") {
			return errors.New("--findings-file needs --findings-format")
		}

		c.FindingsFile = ""
	}

	return nil
}

// Run implements the command.
func (c *RunCmd) Run(env *Env) error {
	env.useJobFlags(c.jobFlags)

	cfg, log := loadConfig(env)

	argv := c.Command

	switch {
	case len(argv) > 0 && argv[0] == "--":
		argv = argv[1:]
	case len(argv) > 0 && strings.HasPrefix(argv[0], "-"):
		// A flag run doesn't know, such as a misspelt one, which kong takes
		// as the start of the command.
		fmt.Fprintf(env.Stderr, "checkmuxer: run: unknown flag %s; the command goes after --\n", argv[0])
		return exitCodeError(2)
	}

	if len(argv) == 0 {
		return errors.New("run: no command given after --")
	}

	opts := runner.Options{Stdin: env.Stdin, Stdout: env.Stdout, Stderr: env.Stderr, Env: env.childEnviron()}
	name := c.checkName(argv)
	full := cfg.FullName(name)

	if !cfg.ReportingEnabled() {
		env.sayUnreported(cfg, log, full, true)

		// Nothing is left to do once the command has ended, so run becomes it.
		if env.Exec != nil && env.quiet(cfg) && c.Format == "" {
			return become(env, argv, opts.Env)
		}

		return c.runUnreported(context.Background(), env, cfg, full, argv, opts)
	}

	reporter, err := newReporter(context.Background(), cfg, log)
	if err != nil {
		log.warning(fmt.Sprintf("%s: reporting is off: %v", full, err))
		return c.runUnreported(context.Background(), env, cfg, full, argv, opts)
	}

	return c.runReported(env, cfg, log, reporter, name, argv, opts)
}

// execute runs the command and, with --findings-format, reads its stdout,
// or with --findings-file the file, as a document, exiting 1 when the command exited 0 with findings or with
// output that isn't one.
func (c *RunCmd) execute(ctx context.Context, argv []string, opts runner.Options) (runner.Result, *document, error) {
	var stdout *capped

	if c.Format != "" && c.FindingsFile == "" {
		stdout = &capped{limit: maxDocument}
		opts.Stdout = stdout
		opts.StdoutUntailed = true
	}

	started := time.Now()

	res, err := runner.Run(ctx, argv, opts)
	if err != nil || c.Format == "" {
		return res, nil, err
	}

	doc := &document{format: c.Format, source: "the output"}
	doc.dir, doc.dirErr = os.Getwd()

	if stdout != nil {
		doc.raw = stdout.buf.Bytes()
		if stdout.over {
			doc.err = tooLarge()
		}
	} else {
		doc.source, doc.fromFile = "the findings file "+c.FindingsFile, true
		doc.readFile(c.FindingsFile, started,
			"the command didn't write it", "it is older than the command, so the command didn't write it")
	}

	doc.parse()

	if res.ExitCode == 0 && res.StartErr == nil && doc.failed() {
		res.ExitCode = 1
	}

	return res, doc, nil
}

// runUnreported runs the command without reporting it. With --findings-format, the
// findings go to stderr in place of the document.
func (c *RunCmd) runUnreported(ctx context.Context, env *Env, cfg config.Config, name string, argv []string, opts runner.Options) error {
	started := time.Now()

	res, doc, err := c.execute(ctx, argv, opts)
	defer release(res)

	if err != nil {
		return err
	}

	defer func() {
		if env.quiet(cfg) {
			return
		}

		conclusion := conclusionOf(res)
		printResult(env, name, conclusion, exitDetail(conclusion, res.ExitCode), time.Since(started))
	}()

	if res.StartErr != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: %v\n", res.StartErr)
	}

	if res.SignalErr != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: %s: %v\n", name, res.SignalErr)
	}

	if doc != nil {
		doc.quiet = env.quiet(cfg)
		doc.printUnreported(env, name)
	}

	return ending(res)
}

// flushCoverage writes out, in the checkmuxer the tests build, the coverage
// data that replacing the process would lose; see exec_speccover.go.
var flushCoverage = func() {}

// become replaces run with the command, and returns only when that fails.
func become(env *Env, argv, environ []string) error {
	flushCoverage()

	res := runner.Exec(context.Background(), argv, environ, env.Exec)
	if res.StartErr != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: %v\n", res.StartErr)
	}

	return exitCode(res.ExitCode)
}

func (c *RunCmd) runReported(env *Env, cfg config.Config, log logger, reporter checks.Reporter, name string, argv []string, opts runner.Options) error {
	ctx := context.Background()
	part, name := name, cfg.FullName(name)
	journal := state.Journal{Dir: cfg.JobDir()}
	key := state.NewKey()
	started := time.Now().UTC()

	appendRecord := func(rec state.Record) {
		rec.Key = key
		if err := journal.Append(rec); err != nil {
			log.warning(fmt.Sprintf("%s: could not write to the journal: %v", name, err))
		}
	}

	if err := journal.Append(state.Record{Key: key, Event: state.EventStart, Name: part, CheckName: checkName(cfg, part)}); err != nil {
		log.warning(fmt.Sprintf("%s: could not write to the journal, so it isn't reported: %v", name, err))
		return c.runUnreported(ctx, env, cfg, name, argv, opts)
	}

	id, err := reporter.Create(ctx, checks.Start{Name: name, StartedAt: started, DetailsURL: cfg.DetailsURL()})
	if err != nil {
		log.warning(fmt.Sprintf("%s: could not create the check run, so it isn't reported: %v", name, err))
		return c.runUnreported(ctx, env, cfg, name, argv, opts)
	}

	appendRecord(state.Record{Event: state.EventCreated, CheckRunID: id})

	tailSize := tailBytes
	if c.Format != "" {
		tailSize = formatTailBytes
	}

	tail := runner.NewTail(tailLines, tailSize)
	opts.Tail = tail
	res, doc, runErr := c.execute(ctx, argv, opts)
	defer release(res)
	completed := time.Now().UTC()
	duration := completed.Sub(started)

	if runErr != nil {
		res.ExitCode = 1
		fmt.Fprintf(env.Stderr, "checkmuxer: %s: %v\n", name, runErr)
	}

	if res.StartErr != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: %v\n", res.StartErr)
	}

	if res.SignalErr != nil {
		log.warning(fmt.Sprintf("%s: %v", name, res.SignalErr))
	}

	if res.OutputErr != nil {
		log.warning(fmt.Sprintf("%s: some of the command's output didn't reach the job log: %v", name, res.OutputErr))
	}

	conclusion := conclusionOf(res)
	completion := checks.Completion{
		Name:        name,
		Conclusion:  conclusion,
		CompletedAt: completed,
		Title:       name + ": " + conclusion,
		Summary:     summaryOf(res, duration),
	}

	if text := tail.String(); text != "" {
		completion.Text = checks.CodeBlock(text)
	}

	if doc != nil {
		tailBlock := ""
		if text := tail.String(); text != "" {
			label := "stderr"
			if doc.fromFile {
				label = "the output"
			}

			tailBlock = "\n\nThe tail of " + label + ":\n\n" + checks.CodeBlock(text)
		}

		describeOne(&completion, cfg, doc, tailBlock)

		if c.CodeScanning && doc.err == nil {
			upload(ctx, cfg, log, reporter, name, doc, started)
		}
	}

	printResult(env, name, conclusion, exitDetail(conclusion, res.ExitCode), duration)

	warnf := func(format string, args ...any) { log.warning(name + ": " + fmt.Sprintf(format, args...)) }
	missing, err := complete(ctx, reporter, id, completion, warnf)
	if err != nil {
		log.warning(fmt.Sprintf("%s: could not complete the check run: %v", name, err))

		// The document was kept out of the job log.
		if doc != nil {
			doc.printUnreported(env, name)
		}

		return ending(res)
	}

	code := res.ExitCode
	appendRecord(state.Record{
		Event: state.EventCompleted, CheckRunID: id, Conclusion: conclusion,
		ExitCode: &code, DurationS: duration.Round(time.Millisecond).Seconds(),
	})

	// Only a document with findings has annotations to miss.
	if missing && doc != nil {
		doc.print(env, name)
	}

	return ending(res)
}

func release(res runner.Result) os.Signal {
	if res.Release == nil {
		return nil
	}

	return res.Release()
}

// ending is how run ends after res: by a signal to stop that arrived while it
// was reported, else by the one that killed the command, else with its exit
// code. One to stop goes first, as it is what stops a script around run.
func ending(res runner.Result) error {
	late, ok := release(res).(syscall.Signal)
	if ok && res.Signal != syscall.SIGHUP && res.Signal != syscall.SIGINT && res.Signal != syscall.SIGTERM {
		return signalError(late)
	}

	if res.Signal != 0 {
		return signalError(res.Signal)
	}

	return exitCode(res.ExitCode)
}

// complete completes a check run. Missing annotations get a warning and set
// missing rather than err, as the check run is completed all the same.
func complete(ctx context.Context, reporter checks.Reporter, id int64, c checks.Completion,
	warnf func(format string, args ...any),
) (missing bool, err error) {
	err = reporter.Complete(ctx, id, c)

	if partial := (*checks.AnnotationsError)(nil); errors.As(err, &partial) {
		warnf("the check run is completed, but some annotations are missing: %v", partial.Err)
		return true, nil
	}

	return false, err
}

// capped keeps what is written to it up to a limit, and notes going over.
type capped struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (w *capped) Write(p []byte) (int, error) {
	if room := w.limit - w.buf.Len(); len(p) > room {
		w.over = true
		w.buf.Write(p[:max(room, 0)])

		return len(p), nil
	}

	return w.buf.Write(p)
}

func conclusionOf(res runner.Result) string {
	switch {
	case res.Interrupted, res.Signal == syscall.SIGINT, res.Signal == syscall.SIGTERM, res.Signal == syscall.SIGHUP:
		return checks.Cancelled
	case res.ExitCode == 0:
		return checks.Success
	default:
		return checks.Failure
	}
}

func summaryOf(res runner.Result, d time.Duration) string {
	took := d.Round(time.Millisecond)

	switch {
	case res.Signal != 0:
		return fmt.Sprintf("Killed by %s after %s.", res.Signal, took)
	case res.Interrupted:
		return fmt.Sprintf("Interrupted, then exited with code %d after %s.", res.ExitCode, took)
	default:
		return fmt.Sprintf("Exit code %d after %s.", res.ExitCode, took)
	}
}

func (c *RunCmd) checkName(argv []string) string {
	if c.Name != "" {
		return c.Name
	}

	return filepath.Base(argv[0])
}

func newReporter(ctx context.Context, cfg config.Config, log logger) (checks.Reporter, error) {
	if cfg.DryRun {
		return warnLongNames{Reporter: &checks.DryRun{Log: log.notice}, log: log}, nil
	}

	var token string

	switch cfg.Credential() {
	case config.CredentialCheckmuxerToken:
		token = cfg.CheckmuxerToken
	case config.CredentialGitHubToken:
		token = cfg.GitHubToken
	case config.CredentialApp:
		app := auth.App{
			APIURL:     cfg.APIURL,
			ClientID:   cfg.AppClientID,
			PrivateKey: cfg.AppPrivateKey,
			Owner:      cfg.Owner(),
			Repo:       cfg.Name(),
		}

		minted, err := app.InstallationToken(ctx)
		switch {
		case err == nil:
			token = minted
		case cfg.GitHubToken != "":
			log.warning(fmt.Sprintf("the GitHub App's token: %v; using GITHUB_TOKEN", err))
			token = cfg.GitHubToken
		default:
			return nil, fmt.Errorf("the GitHub App's token: %w", err)
		}
	case config.CredentialNone:
		return nil, errors.New("no credential")
	default:
		return nil, errors.New("no credential")
	}

	client, err := github.NewClient(github.Options{APIURL: cfg.APIURL, Token: token})
	if err != nil {
		return nil, err
	}

	reporter := checks.GitHub{Client: client, Owner: cfg.Owner(), Repo: cfg.Name(), HeadSHA: cfg.HeadSHA}

	return warnLongNames{Reporter: reporter, log: log}, nil
}

func exitCode(code int) error {
	if code == 0 {
		return nil
	}

	return exitCodeError(code)
}
