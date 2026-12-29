package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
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
	listedFindings  = 50
	maxAnnotations  = 1_000
	maxDocument     = 64 << 20
)

// RunCmd is `checkmuxer run`.
type RunCmd struct {
	stateFlags

	Name         string   `cmenv:"CHECKMUXER_RUN_NAME" help:"The check run's name. Defaults to MISE_TASK_NAME, then npm_lifecycle_event, then the command's base name." short:"n"`
	Format       string   `cmenv:"CHECKMUXER_RUN_FINDINGS_FORMAT" default:"" enum:",sarif,gitlab" help:"Read stdout as a SARIF or GitLab Code Quality document: summarise and annotate its findings, and fail on any." name:"findings-format" placeholder:"sarif|gitlab"`
	FindingsFile string   `cmenv:"CHECKMUXER_RUN_FINDINGS_FILE" help:"With --findings-format, read the document from this file the command writes, rather than from stdout." name:"findings-file" placeholder:"PATH"`
	CodeScanning bool     `cmenv:"CHECKMUXER_RUN_CODE_SCANNING" help:"With --findings-format sarif, also upload the SARIF to code scanning." name:"code-scanning"`
	Command      []string `arg:"" help:"The command to run and its arguments, after --." passthrough:""`
}

// Validate implements kong's validation hook. A variable that doesn't apply
// to the format is ignored, so it can be set for a whole job, while its
// option is refused.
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
	env.useStateDir(c.StateDir)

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
	name := c.checkName(env, argv)

	if !cfg.ReportingEnabled() {
		return c.runUnreported(context.Background(), env, name, argv, opts)
	}

	reporter, err := newReporter(context.Background(), cfg, log)
	if err != nil {
		log.warning(fmt.Sprintf("%s: reporting is off: %v", name, err))
		return c.runUnreported(context.Background(), env, name, argv, opts)
	}

	return c.runReported(env, cfg, log, reporter, name, argv, opts)
}

// output is what --findings-format made of the command's stdout, or of
// --findings-file.
type output struct {
	findings []findings.Finding
	raw      []byte
	// err says why the output isn't a document of the format.
	err error
	// fromFile says the document was read from --findings-file.
	fromFile bool
}

// execute runs the command and, with --findings-format, reads its stdout,
// or with --findings-file the file, as a document, exiting 1 when the command exited 0 with findings or with
// output that isn't one.
func (c *RunCmd) execute(ctx context.Context, argv []string, opts runner.Options) (runner.Result, *output, error) {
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

	var out *output

	if stdout != nil {
		out = &output{raw: stdout.buf.Bytes()}
		if stdout.over {
			out.err = fmt.Errorf("it is over %d MiB", maxDocument>>20)
		}
	} else {
		out = c.readFindingsFile(started)
	}

	if out.err == nil {
		out.findings, out.err = findings.Parse(c.Format, out.raw)
	}

	if res.ExitCode == 0 && res.StartErr == nil && (out.err != nil || len(out.findings) > 0) {
		res.ExitCode = 1
	}

	return res, out, nil
}

// readFindingsFile reads --findings-file, which counts as not written when
// it is older than the command, as a report left from an earlier run is.
func (c *RunCmd) readFindingsFile(started time.Time) *output {
	out := &output{fromFile: true}

	info, err := os.Stat(c.FindingsFile)

	switch {
	case errors.Is(err, os.ErrNotExist):
		out.err = errors.New("the command didn't write it")
	case err != nil:
		out.err = err
	case info.ModTime().Before(started.Truncate(time.Second)):
		out.err = errors.New("it is older than the command, so the command didn't write it")
	case info.Size() > maxDocument:
		out.err = fmt.Errorf("it is over %d MiB", maxDocument>>20)
	default:
		out.raw, out.err = os.ReadFile(c.FindingsFile)
	}

	return out
}

// source says where the document came from, for messages.
func (c *RunCmd) source() string {
	if c.FindingsFile != "" {
		return "the findings file " + c.FindingsFile
	}

	return "the output"
}

// runUnreported runs the command without reporting it. With --findings-format, the
// findings go to stderr in place of the document.
func (c *RunCmd) runUnreported(ctx context.Context, env *Env, name string, argv []string, opts runner.Options) error {
	started := time.Now()

	res, out, err := c.execute(ctx, argv, opts)
	if err != nil {
		return err
	}

	defer func() {
		conclusion := conclusionOf(res)
		printResult(env, name, conclusion, exitDetail(conclusion, res.ExitCode), time.Since(started))
	}()

	if res.StartErr != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: %v\n", res.StartErr)
	}

	if res.SignalErr != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: %s: %v\n", name, res.SignalErr)
	}

	if out != nil {
		if out.err != nil {
			fmt.Fprintf(env.Stderr, "checkmuxer: %s: %s isn't %s: %v\n", name, c.source(), c.Format, out.err)

			if !out.fromFile {
				if _, err := env.Stdout.Write(out.raw); err != nil {
					fmt.Fprintf(env.Stderr, "checkmuxer: %s: could not print the output: %v\n", name, err)
				}
			}
		} else {
			fmt.Fprintf(env.Stderr, "%s: %s\n%s", name, findings.Count(out.findings), findings.ListStyled(out.findings, len(out.findings), findingsStyle(env.Err)))
		}
	}

	return exitCode(res.ExitCode)
}

func (c *RunCmd) runReported(env *Env, cfg config.Config, log logger, reporter checks.Reporter, name string, argv []string, opts runner.Options) error {
	ctx := context.Background()
	journal := state.Journal{Dir: cfg.JobDir()}
	key := state.NewKey()
	started := time.Now().UTC()

	appendRecord := func(rec state.Record) {
		rec.Key = key
		if err := journal.Append(rec); err != nil {
			log.warning(fmt.Sprintf("%s: could not write to the journal: %v", name, err))
		}
	}

	if err := journal.Append(state.Record{Key: key, Event: state.EventStart, Name: name}); err != nil {
		log.warning(fmt.Sprintf("%s: could not write to the journal, so it isn't reported: %v", name, err))
		return c.runUnreported(ctx, env, name, argv, opts)
	}

	id, err := reporter.Create(ctx, checks.Start{Name: name, StartedAt: started, DetailsURL: cfg.DetailsURL()})
	if err != nil {
		log.warning(fmt.Sprintf("%s: could not create the check run, so it isn't reported: %v", name, err))
		return c.runUnreported(ctx, env, name, argv, opts)
	}

	appendRecord(state.Record{Event: state.EventCreated, CheckRunID: id})

	tailSize := tailBytes
	if c.Format != "" {
		tailSize = formatTailBytes
	}

	tail := runner.NewTail(tailLines, tailSize)
	opts.Tail = tail
	res, out, runErr := c.execute(ctx, argv, opts)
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

	if out != nil {
		c.describe(&completion, cfg, out, tail.String())

		if c.CodeScanning && out.err == nil {
			c.upload(ctx, cfg, log, reporter, name, out.raw, started)
		}
	}

	printResult(env, name, conclusion, exitDetail(conclusion, res.ExitCode), duration)

	if err := reporter.Complete(ctx, id, completion); err != nil {
		log.warning(fmt.Sprintf("%s: could not complete the check run: %v", name, err))
	} else {
		exitCode := res.ExitCode
		appendRecord(state.Record{
			Event: state.EventCompleted, CheckRunID: id, Conclusion: conclusion,
			ExitCode: &exitCode, DurationS: duration.Round(time.Millisecond).Seconds(),
		})
	}

	return exitCode(res.ExitCode)
}

// describe puts the findings, or the output that wasn't a document, into
// the completion.
func (c *RunCmd) describe(completion *checks.Completion, cfg config.Config, out *output, tail string) {
	tailBlock := ""
	if tail != "" {
		label := "stderr"
		if out.fromFile {
			label = "the output"
		}

		tailBlock = "\n\nThe tail of " + label + ":\n\n" + checks.CodeBlock(tail)
	}

	if out.err != nil {
		source := c.source()
		completion.Summary += fmt.Sprintf(" %s isn't %s: %v.", strings.ToUpper(source[:1])+source[1:], c.Format, out.err)

		if out.fromFile {
			completion.Text = strings.TrimSpace(tailBlock)
			return
		}

		raw := runner.NewTail(tailLines, formatTailBytes)
		raw.Add(out.raw)
		completion.Text = "The output:\n\n" + checks.CodeBlock(raw.String()) + tailBlock

		return
	}

	completion.Summary += " " + findings.Count(out.findings)
	completion.Text = strings.TrimSpace(findings.List(out.findings, listedFindings) + tailBlock)

	dir, err := os.Getwd()
	if err != nil {
		completion.Summary += fmt.Sprintf(" They aren't annotated, since the working directory can't be read: %v.", err)
		return
	}

	workspace := cfg.Workspace
	if workspace == "" {
		workspace = dir
	}

	for _, f := range out.findings {
		path, ok := f.Path(dir, workspace)
		if !ok || f.StartLine < 1 {
			continue
		}

		if len(completion.Annotations) == maxAnnotations {
			completion.Summary += fmt.Sprintf(" Only the first %d are annotated.", maxAnnotations)
			break
		}

		completion.Annotations = append(completion.Annotations, checks.Annotation{
			Path: path, StartLine: f.StartLine, EndLine: f.EndLine, StartColumn: f.StartCol, EndColumn: f.EndCol,
			Level: f.Level, Title: f.Rule, Message: f.Message,
		})
	}
}

func (c *RunCmd) upload(ctx context.Context, cfg config.Config, log logger, reporter checks.Reporter, name string, raw []byte, started time.Time) {
	ref := cfg.SARIFRef()
	if ref == "" {
		log.warning(name + ": GITHUB_REF isn't set, so the SARIF isn't uploaded to code scanning")
		return
	}

	sarif, err := findings.WithCategory(raw, name+"/")
	if err != nil {
		log.warning(fmt.Sprintf("%s: could not upload the SARIF to code scanning: %v", name, err))
		return
	}

	dir, err := os.Getwd()
	if err != nil {
		log.warning(fmt.Sprintf("%s: could not upload the SARIF to code scanning: %v", name, err))
		return
	}

	id, err := reporter.UploadSARIF(ctx, checks.Upload{
		SARIF: sarif, Ref: ref, CheckoutURI: (&url.URL{Scheme: "file", Path: dir}).String(), ToolName: name, StartedAt: started,
	})
	if err != nil {
		log.warning(fmt.Sprintf("%s: could not upload the SARIF to code scanning: %v", name, err))
		return
	}

	log.notice(fmt.Sprintf("%s: uploaded the SARIF to code scanning as %s", name, id))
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

func (c *RunCmd) checkName(env *Env, argv []string) string {
	if c.Name != "" {
		return c.Name
	}

	for _, v := range []string{"MISE_TASK_NAME", "npm_lifecycle_event"} {
		if name, ok := env.Lookup(v); ok && name != "" {
			return name
		}
	}

	return filepath.Base(argv[0])
}

func newReporter(ctx context.Context, cfg config.Config, log logger) (checks.Reporter, error) {
	if cfg.DryRun {
		return &checks.DryRun{Log: log.notice}, nil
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

	return checks.GitHub{Client: client, Owner: cfg.Owner(), Repo: cfg.Name(), HeadSHA: cfg.HeadSHA}, nil
}

func exitCode(code int) error {
	if code == 0 {
		return nil
	}

	return exitCodeError(code)
}
