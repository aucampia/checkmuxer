package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/alecthomas/kong"

	"github.com/aucampia/checkmuxer/internal/atomicfile"

	"github.com/aucampia/checkmuxer/internal/checks"
	"github.com/aucampia/checkmuxer/internal/findings"
	"github.com/aucampia/checkmuxer/internal/state"
)

// FindingsCmd is `checkmuxer findings`.
type FindingsCmd struct {
	jobFlags

	Format       string  `cmenv:"CHECKMUXER_FINDINGS_FORMAT" default:"" enum:",sarif,gitlab" help:"What the document is, SARIF or GitLab Code Quality. Required." placeholder:"sarif|gitlab"`
	File         string  `cmenv:"CHECKMUXER_FINDINGS_FILE" help:"The file the document is in. Without it, stdin." placeholder:"PATH"`
	CodeScanning bool    `cmenv:"CHECKMUXER_CODE_SCANNING" help:"With --format sarif, also upload the SARIF to code scanning." name:"code-scanning"`
	NameArg      *string `arg:"" optional:"" name:"name" help:"The check run's name. Without it, $$CHECKMUXER_NAME."`
}

// Validate implements kong's validation hook, as RunCmd's does.
func (c *FindingsCmd) Validate(kctx *kong.Context) error {
	if c.CodeScanning && c.Format != findings.SARIF {
		if !fromVariable(kctx, "code-scanning") {
			return errors.New("--code-scanning needs --format sarif")
		}

		c.CodeScanning = false
	}

	return nil
}

// Run implements the command.
func (c *FindingsCmd) Run(env *Env) error {
	env.useJobFlags(c.jobFlags)

	name, err := env.checkRunName("findings", c.NameArg)
	if err != nil {
		return err
	}

	switch {
	case c.Format == "":
		return usageError("findings: no format: give --format or set CHECKMUXER_FINDINGS_FORMAT")
	case c.File == "" && isTerminal(env.Stdin):
		return usageError("findings: stdin is a terminal: pipe the document in, or name it with --file")
	}

	cfg, log := loadConfig(env)
	if !cfg.ReportingEnabled() {
		env.sayUnreported(cfg, log, cfg.FullName(name), true)

		d := c.read(env)
		d.quiet = env.quiet(cfg)
		d.printUnreported(env, cfg.FullName(name))

		return d.exit()
	}

	// An open check takes the document without a token, as it takes tee's
	// output, for the last end to report.
	sc := stateContext(cfg, log, name)

	var key string

	started := time.Now().UTC()

	// Looked up before the token and the document, which can take long enough
	// for an end.
	records := sc.read()
	if s := takingFindings(records, sc.name, sc.scope); s != nil {
		key = s.Key
	}

	elsewhere := state.FindOpenElsewhere(records, sc.name, sc.scope) != nil
	// One whose end may complete while the document is read.
	ending := state.EndedSince(records, sc.name, started)

	return c.report(env, sc, key, elsewhere, ending, started)
}

// takingFindings is the open session of the name that an end is still to
// report, if any.
func takingFindings(records []state.Record, name, scope string) *state.Session {
	if s := state.FindOpen(records, name, scope); s != nil && !s.EndUnreported {
		return s
	}

	return nil
}

// report reads the document and reports it: in the open check of the name,
// which key names if one was open at the start, or as a check run of its own.
func (c *FindingsCmd) report(env *Env, sc *sessionContext, key string, elsewhere, ending bool, started time.Time) error {
	d := c.read(env)

	// Minted after the document, which can take longer than a token lasts.
	reporter, err := newReporter(context.Background(), sc.cfg, sc.log)
	if err != nil {
		sc.warnf("no token, so only an open check can take the findings: %v", err)
	} else {
		sc.reporter = reporter
	}

	if key != "" && c.addToSession(env, sc, key, d) {
		return d.exit()
	}

	var failed, open, ended bool

	err = sc.locked(func(records []state.Record) error {
		// One begun since the first read.
		if s := takingFindings(records, sc.name, sc.scope); s != nil {
			key, open = s.Key, true
		}

		// One that ended while the document was read, or is still ending.
		ended = !open && (ending || state.EndedSince(records, sc.name, started))

		elsewhere = elsewhere || state.FindOpenElsewhere(records, sc.name, sc.scope) != nil
		failed = state.BeginFailed(records, sc.name)

		return nil
	})

	added := err == nil && open && c.addToSession(env, sc, key, d)

	switch {
	case added:
		return d.exit()
	case err != nil:
		sc.warnf("not reported: %v", err)
	case failed:
		sc.warnf("a begin of it couldn't report or was refused, so no check run is made")
	// A check run of its own could pass in place of one that just ended.
	case key != "" || ended:
		sc.warnf("the check ended before the findings could be added, or its end didn't complete it, so no check run is made")
	case elsewhere:
		sc.warnf("no open check run from begin in this session, but there is or was one in another, so no check run is made; " +
			"set CHECKMUXER_SCOPE to the same value for begin and findings if a tool runs them in different sessions")
	case sc.reporter == nil:
		sc.warnf("no open check, so it isn't reported")
	default:
		c.reportAlone(env, sc, d)

		return d.exit()
	}

	c.noteNoUpload(sc, d)

	d.printUnreported(env, sc.label)

	return d.exit()
}

// addToSession adds the document to the session with the key, for its last
// end to report, and says false when the session is no longer open. A
// signal that stops it before the record is appended adds nothing.
func (c *FindingsCmd) addToSession(env *Env, sc *sessionContext, key string, d *document) bool {
	// The opening begin may run in parallel, still creating the check run.
	s := sc.waitFor(key, func(s *state.Session) bool { return s.CheckRunID != 0 || s.CreateFailed })
	if s == nil || !s.Open() {
		return false
	}

	if d.fromFile && !d.modTime.IsZero() && before(d.modTime, s.Opened) {
		d.drop(staleDocument)
	}

	// An upload needs no check run, so one still being created doesn't stop it.
	if !s.CreateFailed && c.CodeScanning && d.err == nil && !d.uploaded {
		if sc.reporter == nil {
			sc.warnf("no token, so the SARIF isn't uploaded to code scanning")
		} else {
			d.uploaded = true
			upload(context.Background(), sc.cfg, sc.log, sc.reporter, s.Shown(), d, s.Opened)
		}
	}

	rec := state.Record{Event: state.EventDocument, Key: key, Format: d.format, Source: d.source, Dir: d.dir}
	if d.err != nil {
		rec.Error = d.err.Error()
	}

	closed := false
	err := sc.locked(func(records []state.Record) error {
		if now := state.FindByKey(records, key); now == nil || !now.Open() || now.EndUnreported {
			closed = true
			return nil
		}

		if len(d.raw) > 0 {
			rec.File = state.NewKey()

			if err := atomicfile.WriteFile(sc.journal.SessionDocument(key, rec.File), d.raw); err != nil {
				return err
			}
		}

		return sc.journal.Append(rec)
	})

	switch {
	case closed:
		return false
	case err != nil:
		sc.warnf("could not keep the document for the check run: %v", err)

		// The check still fails for it, where the journal takes that much.
		rec.File, rec.Error, rec.Lost = "", err.Error(), true
		if err := sc.locked(func([]state.Record) error { return sc.journal.Append(rec) }); err != nil {
			sc.warnf("could not write to the journal: %v", err)
		}

		d.printUnreported(env, sc.label)
	case s.CreateFailed:
		sc.warnf("the check run was never created, so the findings aren't reported")
		c.noteNoUpload(sc, d)
		d.printUnreported(env, sc.label)
	case s.CheckRunID == 0:
		sc.warnf("the check run isn't created yet, so the findings may not reach it")
		d.printUnreported(env, sc.label)
	case d.err != nil:
		d.print(env, sc.label)
	default:
		fmt.Fprintf(env.Stderr, "checkmuxer: %s: %s\n", sc.label, findings.Count(d.findings))
	}

	return true
}

// sessionDocuments reads back the documents findings added to the session.
func (sc *sessionContext) sessionDocuments(s *state.Session) []*document {
	docs := make([]*document, 0, len(s.Documents))

	for _, r := range s.Documents {
		d := &document{format: r.Format, source: r.Source, dir: r.Dir, fromFile: r.Source != stdinSource}
		if d.dir == "" {
			d.dirErr = errors.New("findings couldn't read it")
		}

		if r.File != "" {
			raw, err := os.ReadFile(sc.journal.SessionDocument(s.Key, r.File))
			if err != nil {
				sc.warnf("could not read a document of findings: %v", err)
				d.err, d.lost = err, true
			}

			d.raw = raw
		}

		if r.Error != "" {
			d.err, d.lost = errors.New(r.Error), r.Lost
		}

		d.parse()
		docs = append(docs, d)
	}

	return docs
}

// listDocuments prints what findings added to the session, for when its
// check run won't show it: the job log only ever had their count.
func (sc *sessionContext) listDocuments(env *Env, name string, docs []*document) {
	for _, d := range docs {
		if len(d.findings) > 0 {
			d.print(env, name)
		}

		d.printRaw(env, name)
	}
}

// noteNoUpload warns that --code-scanning uploads nothing, where it hasn't.
func (c *FindingsCmd) noteNoUpload(sc *sessionContext, d *document) {
	if c.CodeScanning && d.err == nil && !d.uploaded {
		sc.warnf("the SARIF isn't uploaded to code scanning either")
	}
}

// reportAlone makes a check run of the document's own, and completes it at
// once. Where it can't, it lists the findings on stderr.
func (c *FindingsCmd) reportAlone(env *Env, sc *sessionContext, d *document) {
	ctx := context.Background()
	key := state.NewKey()
	started := time.Now().UTC()

	if err := sc.journal.Append(state.Record{Key: key, Event: state.EventStart, Name: sc.name, CheckName: checkName(sc.cfg, sc.name)}); err != nil {
		sc.warnf("could not write to the journal, so it isn't reported: %v", err)
		c.noteNoUpload(sc, d)
		d.printUnreported(env, sc.label)

		return
	}

	appendRecord := func(rec state.Record) {
		rec.Key = key
		if err := sc.journal.Append(rec); err != nil {
			sc.warnf("could not write to the journal: %v", err)
		}
	}

	id, err := sc.reporter.Create(ctx, checks.Start{Name: sc.label, StartedAt: started, DetailsURL: sc.cfg.DetailsURL()})
	if err != nil {
		sc.warnf("could not create the check run, so it isn't reported: %v", err)
		c.noteNoUpload(sc, d)
		d.printUnreported(env, sc.label)

		return
	}

	appendRecord(state.Record{Event: state.EventCreated, CheckRunID: id})

	conclusion, detail := checks.Success, ""
	if d.failed() {
		conclusion = checks.Failure
	}

	if d.err != nil {
		detail = unreadableDetail
		d.print(env, sc.label)
	} else if d.failed() {
		detail = findingsDetail(len(d.findings))
	}

	completed := time.Now().UTC()
	duration := completed.Sub(started)
	completion := checks.Completion{
		Name: sc.label, Conclusion: conclusion, CompletedAt: completed, Title: sc.label + ": " + conclusion,
	}
	describeOne(&completion, sc.cfg, d, "")

	// Nothing came in to show.
	if d.err != nil && len(d.raw) == 0 {
		completion.Text = ""
	}

	if c.CodeScanning && d.err == nil {
		upload(ctx, sc.cfg, sc.log, sc.reporter, sc.label, d, started)
	}

	printResult(env, sc.label, conclusion, detail, duration)

	missing, err := complete(ctx, sc.reporter, id, completion, sc.warnf)
	if err != nil {
		sc.warnf("could not complete the check run: %v", err)
		// Its problem is already printed, and its stream is yet to be.
		if d.err == nil {
			d.print(env, sc.label)
		} else {
			d.printRaw(env, sc.label)
		}

		return
	}

	appendRecord(state.Record{
		Event: state.EventCompleted, CheckRunID: id, Conclusion: conclusion,
		DurationS: duration.Round(time.Millisecond).Seconds(),
	})

	if missing {
		d.print(env, sc.label)
	}
}

// unreadableDetail takes the count's place when there are no findings to
// count.
const unreadableDetail = "unreadable findings"

// stdinSource is what a document piped in is called.
const stdinSource = "stdin"

// findingsDetail is a count of findings, for the result line.
func findingsDetail(n int) string {
	if n == 1 {
		return "1 finding"
	}

	return fmt.Sprintf("%d findings", n)
}

const staleDocument = "it is older than the check's begin"

// read reads the document, from --file or stdin.
func (c *FindingsCmd) read(env *Env) *document {
	d := &document{format: c.Format, source: stdinSource}
	d.dir, d.dirErr = os.Getwd()

	if c.File != "" {
		d.source, d.fromFile = "the findings file "+c.File, true
		d.readFile(c.File, time.Time{}, "it doesn't exist", staleDocument)
	} else {
		in := &capped{limit: maxDocument}

		_, d.err = io.Copy(in, env.Stdin)
		d.raw = in.buf.Bytes()

		if in.over {
			d.err = tooLarge()
		}
	}

	d.parse()

	return d
}

// exit is findings' exit code: 1 for a document with findings or one that
// can't be read.
func (d *document) exit() error {
	if d.failed() {
		return exitCodeError(1)
	}

	return nil
}
