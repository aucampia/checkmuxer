package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/aucampia/checkmuxer/internal/capture"
	"github.com/aucampia/checkmuxer/internal/checks"
	"github.com/aucampia/checkmuxer/internal/config"
	"github.com/aucampia/checkmuxer/internal/runner"
	"github.com/aucampia/checkmuxer/internal/state"
)

// createdWait is how long the last `end` waits for the opening `begin` to
// record its check run, or that it couldn't create one.
const createdWait = 10 * time.Second

// BeginCmd is `checkmuxer begin`.
type BeginCmd struct {
	jobFlags

	FIFO    bool    `help:"Open a FIFO each for stdout and stderr, which fifo NAME prints, read by a collector in the background."   name:"fifo"`
	Eval    bool    `help:"Print shell code that runs end on exit, keeping the script's own traps, and with --fifo redirects the rest of the script into the FIFOs."`
	JobLog  string  `cmenv:"CHECKMUXER_JOB_LOG" lenient:"" default:"live" enum:"live,at-end" help:"With --fifo, when the output reaches the job log: live, as the collector reads it, or at-end, printed by end." name:"job-log"`
	NameArg *string `arg:"" optional:"" name:"name" help:"The check run's name. Without it, $$CHECKMUXER_NAME."`

	// Name is NameArg, or the variable's.
	Name string `kong:"-"`
}

// TeeCmd is `checkmuxer tee`.
type TeeCmd struct {
	jobFlags

	NameArg *string `arg:"" optional:"" name:"name" help:"The check run's name. Without it, $$CHECKMUXER_NAME."`

	// Name is NameArg, or the variable's.
	Name string `kong:"-"`
}

// EndCmd is `checkmuxer end`.
type EndCmd struct {
	jobFlags

	First  *string `arg:"" optional:""`
	Second *string `arg:"" optional:""`
}

// sessionContext is what begin and end share once reporting is on.
type sessionContext struct {
	cfg      config.Config
	log      logger
	reporter checks.Reporter
	journal  state.Journal
	scope    string
	name     string
	// label is what messages call the check: name in full.
	label string
	// warned holds the journal's unreadable lines read warned of already.
	warned map[string]bool
	// alive stands in for collectorAlive in tests.
	alive func(*state.Session) bool
}

// newSessionContext is the context of a command on the check name, which
// warns says is warned of when a job can't report it.
func newSessionContext(env *Env, name string, warns bool) (*sessionContext, bool) {
	cfg, log := loadConfig(env)

	return reportingContext(env, cfg, log, name, cfg.FullName(name), warns)
}

// newJobContext is newSessionContext for a command that isn't about one
// check, so its messages name no namespace.
func newJobContext(env *Env, command string) (*sessionContext, bool) {
	cfg, log := loadConfig(env)

	return reportingContext(env, cfg, log, command, command, false)
}

func reportingContext(env *Env, cfg config.Config, log logger, name, label string, warns bool) (*sessionContext, bool) {
	if !cfg.ReportingEnabled() {
		env.sayUnreported(cfg, log, label, warns)

		return nil, false
	}

	reporter, err := newReporter(context.Background(), cfg, log)
	if err != nil {
		log.warning(fmt.Sprintf("%s: reporting is off: %v", label, err))
		return nil, false
	}

	sc := stateContext(cfg, log, name)
	sc.label = label
	sc.reporter = reporter

	return sc, true
}

// stateContext is a session context without a reporter, for what only the
// journal needs.
func stateContext(cfg config.Config, log logger, name string) *sessionContext {
	return &sessionContext{
		cfg:     cfg,
		log:     log,
		journal: state.Journal{Dir: cfg.JobDir()},
		scope:   state.CurrentScope(cfg.Scope).String(),
		name:    name,
		label:   cfg.FullName(name),
	}
}

func (sc *sessionContext) warnf(format string, args ...any) {
	sc.log.warning(sc.label + ": " + fmt.Sprintf(format, args...))
}

// locked runs f under the job's lock, with the journal as it stands.
func (sc *sessionContext) locked(f func(records []state.Record) error) error {
	unlock, err := sc.journal.Lock()
	if err != nil {
		return fmt.Errorf("%w: %w", errNoLock, err)
	}
	defer func() {
		if err := unlock(); err != nil {
			sc.warnf("could not release the lock: %v", err)
		}
	}()

	return f(sc.read())
}

// errNoLock is the error locked returns when it can't take the lock.
var errNoLock = errors.New("could not take the lock")

// read reads the journal, warning of each line it can't read once, however
// often the command reads it.
func (sc *sessionContext) read() []state.Record {
	records, errs := sc.journal.Read()
	for _, e := range errs {
		if msg := e.Error(); !sc.warned[msg] {
			if sc.warned == nil {
				sc.warned = map[string]bool{}
			}

			sc.warned[msg] = true
			sc.warnf("%s", msg)
		}
	}

	return records
}

// Run implements the command.
func (c *BeginCmd) Run(env *Env) error {
	env.useJobFlags(c.jobFlags)

	name, err := env.checkRunName("begin", c.NameArg)
	if err != nil {
		return err
	}

	c.Name = name

	sc, ok := newSessionContext(env, c.Name, true)
	if !ok {
		recordUnreported(env, c.Name)
		c.unsetCheckVariables(env)
		// What the script runs later may report, so it needs them still.
		if c.Eval {
			fmt.Fprint(env.Stdout, env.exports())
		}

		return nil
	}

	member := state.NewKey()

	var shell string
	if c.Eval {
		shell = state.ReadingShell()
	}

	var opened *state.Record

	var joined, already *state.Session

	var alreadyIn string

	if c.Eval {
		already, alreadyIn = sc.elsewhere(func(records []state.Record) *state.Session {
			return state.FindOpenInShell(records, shell)
		})
	}

	elsewhere := already != nil

	err = sc.locked(func(records []state.Record) error {
		if c.Eval {
			if already == nil {
				already, alreadyIn = state.FindOpenInShell(records, shell), sc.cfg.Namespace
			}

			if already != nil {
				return nil
			}
		}

		if s := state.FindOpen(records, c.Name, sc.scope); s != nil && !scopeStale(s.Scope) {
			joined = s

			return sc.journal.Append(state.Record{Event: state.EventJoined, Key: s.Key, Member: member, Shell: shell, FIFO: c.FIFO && c.Eval})
		}

		opened = &state.Record{
			Event: state.EventOpened, Key: state.NewKey(), At: time.Now().UTC(),
			Name: c.Name, CheckName: checkName(sc.cfg, c.Name), Scope: sc.scope, Member: member, Shell: shell, FIFO: c.FIFO,
		}
		if c.FIFO {
			opened.JobLog = c.JobLog
		}

		return sc.journal.Append(*opened)
	})
	// Without the lock, the journal as it stands still tells.
	if errors.Is(err, errNoLock) && already == nil {
		already, alreadyIn = state.FindOpenInShell(sc.read(), shell), sc.cfg.Namespace
	}

	if already != nil {
		// The open check's own name stays open to findings.
		if elsewhere || c.Name != already.Name {
			recordUnreported(env, c.Name)
		}

		return c.refuseSecond(env, sc, already, alreadyIn, shell)
	}

	c.unsetCheckVariables(env)

	if err != nil {
		sc.warnf("not reported: %v", err)
		recordUnreported(env, c.Name)
		c.printEval(env, sc, nil)

		return nil
	}

	if joined != nil {
		if c.FIFO {
			c.printEval(env, sc, sc.waitForCollector(joined.Key))
		} else {
			c.printEval(env, sc, nil)
		}

		return nil
	}

	if err := os.MkdirAll(sc.journal.SessionDir(opened.Key), 0o700); err != nil {
		sc.warnf("%v", err)
	}

	if c.FIFO {
		if err := sc.startCollector(env, opened, c.Eval); err != nil {
			sc.warnf("could not start collecting output, so it only goes to the job log: %v", err)
		}

		c.printEval(env, sc, state.FindByKey(sc.read(), opened.Key))
	} else {
		c.printEval(env, sc, nil)
	}

	id, err := sc.reporter.Create(context.Background(), checks.Start{
		Name: sc.label, StartedAt: opened.At, DetailsURL: sc.cfg.DetailsURL(),
	})
	if err != nil {
		sc.warnf("could not create the check run, so it isn't reported: %v", err)

		failed := state.Record{Event: state.EventCreateFailed, Key: opened.Key, Error: err.Error()}
		if err := sc.journal.Append(failed); err != nil {
			sc.warnf("could not write to the journal: %v", err)
		}

		return nil
	}

	if err := sc.journal.Append(state.Record{Event: state.EventCreated, Key: opened.Key, CheckRunID: id}); err != nil {
		sc.warnf("could not write to the journal: %v", err)
	}

	return nil
}

// recordUnreported records that the begin of name couldn't report, when
// reporting is on.
func recordUnreported(env *Env, name string) {
	cfg, _ := config.Load(env.Lookup)
	env.configure(&cfg)

	if !cfg.ReportingEnabled() {
		return
	}

	rec := state.Record{Event: state.EventUnreported, Key: state.NewKey(), Name: name, Scope: state.CurrentScope(cfg.Scope).String()}
	if err := (state.Journal{Dir: cfg.JobDir()}).Append(rec); err != nil {
		newLogger(env, cfg).warning(fmt.Sprintf("%s: could not write to the journal: %v", cfg.FullName(name), err))
	}
}

// refuseSecond refuses a begin --eval in a shell that has a check open: its
// EXIT trap would replace the open check's, which would then never end. An
// eval of nothing succeeds, so it prints false, and annotates the job for a
// script without set -e.
func (c *BeginCmd) refuseSecond(env *Env, sc *sessionContext, open *state.Session, namespace, shell string) error {
	// The status is saved before anything overwrites it, and the trap would
	// otherwise end the check again.
	end := `rc=$?; trap "${_checkmuxer_exit:--}" EXIT; `
	// Only a begin whose collector ran redirected the shell.
	if slices.Contains(open.Redirected, shell) && open.CollectorPID != 0 {
		end += "{ true >&3; } 2>/dev/null && exec >&3 2>&4 3>&- 4>&-; "
	}

	// end looks only in its own scope.
	if scope, ok := state.ParseScope(open.Scope); ok && open.Scope != sc.scope {
		end += "CHECKMUXER_SCOPE=" + shellWord(scope.Override) + " "
	}

	// Nor does end look outside its own namespace and state directory. The
	// shell's variables are those of a begin since, or not this begin's.
	if namespace != sc.cfg.Namespace || namespace != strings.TrimSpace(env.variable("CHECKMUXER_NAMESPACE")) {
		end += "CHECKMUXER_NAMESPACE=" + shellWord(namespace) + " "
	}

	if env.stateDir != env.variable("CHECKMUXER_STATE_DIR") {
		end += "CHECKMUXER_STATE_DIR=" + shellWord(env.stateDir) + " "
	}

	if strings.TrimSpace(env.variable("CHECKMUXER_REPORT")) != "" {
		end += "CHECKMUXER_REPORT=true "
	}

	end += selfCommand() + " end " + endName(open.Name) + ` "$rc"`

	// The command comes last, so copying it takes no punctuation with it.
	sooner := "To end that one sooner, run: " + end
	// Its end would pair with that begin first, and leave this shell refused.
	if open.Plain > 0 {
		sooner = "That one can end sooner only once the begin without --eval has had its end"
	}

	sc.log.error(fmt.Sprintf("%s: not started, as this shell already has the check %q open. "+
		"To run both at once, begin this one in a subshell, ( ... ). %s", sc.label, open.Shown(), sooner))
	fmt.Fprintln(env.Stdout, "false")

	return exitCodeError(1)
}

func (c *BeginCmd) unsetCheckVariables(env *Env) {
	if c.Eval {
		printUnset(env)
	}
}

func scopeStale(scope string) bool {
	s, ok := state.ParseScope(scope)
	return ok && s.Stale()
}

// Run implements the command.
func (c *TeeCmd) Run(env *Env) error {
	env.useJobFlags(c.jobFlags)

	cfg, log := loadConfig(env)

	name, err := env.checkRunName("tee", c.NameArg)
	if err != nil {
		// What is piped in still reaches the job log. A terminal has nothing
		// to lose, and would only hold the error back.
		if !isTerminal(env.Stdin) {
			c.Name = "tee"
			c.copyThrough(env, log, c.Name)
		}

		return err
	}

	c.Name = name
	label := cfg.FullName(name)

	if !cfg.ReportingEnabled() {
		env.sayUnreported(cfg, log, label, false)
		c.copyThrough(env, log, label)

		return nil
	}

	journal := state.Journal{Dir: cfg.JobDir()}
	scope := state.CurrentScope(cfg.Scope).String()
	records, errs := journal.Read()
	for _, e := range errs {
		log.warning(label + ": " + e.Error())
	}

	s := state.FindOpen(records, c.Name, scope)
	if s == nil {
		log.warning(label + ": no open check run from begin, so this output only goes to the job log")
		c.copyThrough(env, log, label)

		return nil
	}

	outErr, logErr := capture.Tee(env.Stdin, env.Stdout, journal.SessionLog(s.Key))
	if outErr != nil {
		log.warning(fmt.Sprintf("%s: some of the output didn't reach the job log: %v", label, outErr))
	}

	if logErr != nil {
		log.warning(fmt.Sprintf("%s: could not keep the output for the check run: %v", label, logErr))
	}

	return nil
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// copyThrough copies stdin to the job log alone. Where no report is expected,
// a stdout closed early is no concern, as it isn't the plain tee's.
func (c *TeeCmd) copyThrough(env *Env, log logger, label string) {
	cfg, _ := config.Load(env.Lookup)
	env.configure(&cfg)

	_, err := io.Copy(env.Stdout, env.Stdin)
	if err != nil && (cfg.ReportingExpected() || !errors.Is(err, syscall.EPIPE)) {
		log.warning(fmt.Sprintf("%s: some of the output didn't reach the job log: %v", label, err))
	}
}

// Run implements the command.
func (c *EndCmd) Run(env *Env) error {
	env.useJobFlags(c.jobFlags)

	name, code, err := env.nameAndLast("end", "the exit code", c.First, c.Second)
	if err != nil {
		return err
	}

	exitCode, parsed := parseExitCode(code)
	// Alone, it is more likely a NAME whose exit code was forgotten, which
	// would otherwise fail the variable's check.
	if !parsed && c.Second == nil {
		return usageError(fmt.Sprintf("end: exit code %q isn't a number, and one argument alone is the exit code", code))
	}

	sc, ok := newSessionContext(env, name, false)
	if !ok {
		listUnendedDocuments(env, name)
		return nil
	}

	if !parsed {
		sc.warnf("exit code %q isn't a number, so it counts as a failure", code)
	}

	var (
		session *state.Session
		last    bool
	)

	shell := state.ParentShell()

	err = sc.locked(func(records []state.Record) error {
		session = state.FindOpen(records, name, sc.scope)
		if session == nil {
			other, _ := sc.elsewhere(func(records []state.Record) *state.Session {
				return cmp.Or(state.FindOpen(records, name, sc.scope), state.FindOpenElsewhere(records, name, sc.scope))
			})

			switch {
			case state.FindOpenElsewhere(records, name, sc.scope) != nil:
				sc.warnf("no open check run from begin in this session, but there is one in another; " +
					"set CHECKMUXER_SCOPE to the same value for begin and end if a tool runs them in different sessions")
			case other != nil:
				sc.warnf("no open check run from begin in this namespace, but there is one in another; " +
					"set CHECKMUXER_NAMESPACE to the same value for begin and end")
			default:
				sc.log.notice(sc.label + ": no open check run from begin, so there is nothing to end")
			}

			return nil
		}

		if err := sc.journal.Append(state.Record{
			Event: state.EventLeft, Key: session.Key, Member: state.NewKey(), Shell: shell, ExitCode: exitCode,
		}); err != nil {
			return err
		}

		if session.Members > 1 {
			return nil
		}

		last = true

		return sc.journal.Append(state.Record{Event: state.EventClosing, Key: session.Key})
	})
	if err != nil {
		sc.warnf("not reported: %v", err)
		sc.flushUnreported(env, name, session)

		return nil
	}

	if !last {
		return nil
	}

	sc.finish(env, session.Key)

	return nil
}

// finish stops the session's collector, prints its output when it was kept
// for the end, and completes the check run once the opening begin has
// recorded it, unless it records that it couldn't create one.
func (sc *sessionContext) finish(env *Env, key string) {
	if s := state.FindByKey(sc.read(), key); s != nil {
		sc.flush(env, s)
	}

	session := sc.waitFor(key, func(s *state.Session) bool { return s.CheckRunID != 0 || s.CreateFailed })
	if session == nil || session.CheckRunID == 0 {
		sc.warnf("the check run was never created, so it isn't completed")
		return
	}

	docs := sc.sessionDocuments(session)

	size := tailBytes
	if len(docs) > 0 {
		size = formatTailBytes
	}

	tail := runner.NewTail(tailLines, size)
	if err := capture.ReadTail(sc.journal.SessionLog(key), 2*int64(size), tail); err != nil {
		sc.warnf("could not read the output: %v", err)
	}

	completed := time.Now().UTC()
	duration := completed.Sub(session.Opened)
	conclusion := checks.ConclusionOfParts(session.ExitCodes)

	// Where every command succeeded, the documents decide.
	detail := ""

	switch {
	case conclusion != checks.Success:
		detail = exitCodesText(session.ExitCodes)
	case slices.ContainsFunc(docs, (*document).failed):
		conclusion = checks.Failure

		n := 0
		for _, d := range docs {
			n += len(d.findings)
		}

		detail = findingsDetail(n)
		if n == 0 {
			detail = unreadableDetail
		}
	}

	completion := checks.Completion{
		Name:        session.Shown(),
		Conclusion:  conclusion,
		CompletedAt: completed,
		Title:       session.Shown() + ": " + conclusion,
		Summary:     sessionSummary(session.ExitCodes, duration),
	}

	switch text := tail.String(); {
	case len(docs) > 0:
		tailBlock := ""
		if text != "" {
			tailBlock = "\n\nThe tail of the output:\n\n" + checks.CodeBlock(text)
		}

		describeSession(&completion, sc.cfg, docs, tailBlock)
	case text != "":
		completion.Text = checks.CodeBlock(text)
	}

	printResult(env, session.Shown(), conclusion, detail, duration)

	missing, err := complete(context.Background(), sc.reporter, session.CheckRunID, completion, sc.warnf)
	if err != nil {
		sc.warnf("could not complete the check run: %v", err)

		sc.listDocuments(env, session.Shown(), docs)

		return
	}

	if err := sc.journal.Append(state.Record{
		Event: state.EventCompleted, Key: key, CheckRunID: session.CheckRunID, Conclusion: conclusion,
		DurationS: duration.Round(time.Millisecond).Seconds(),
	}); err != nil {
		sc.warnf("could not write to the journal: %v", err)
	}

	// Listed once the completion is recorded, so an interrupt while listing
	// doesn't leave the check to finalize.
	if missing {
		for _, d := range docs {
			if len(d.findings) > 0 {
				d.print(env, session.Shown())
			}
		}
	}
}

// listUnendedDocuments is for an end that can't report, as without a token:
// it lists the documents of the check it would have completed.
func listUnendedDocuments(env *Env, name string) {
	// Its warnings were already given.
	cfg, _ := config.Load(env.Lookup)
	env.configure(&cfg)

	if !cfg.ReportingEnabled() {
		return
	}

	sc := stateContext(cfg, newLogger(env, cfg), name)
	// Such an end records no leaving, so each of several lists them.
	if s := state.FindOpen(sc.read(), name, sc.scope); s != nil {
		sc.listDocuments(env, sc.label, sc.sessionDocuments(s))

		if err := sc.journal.Append(state.Record{Event: state.EventEndUnreported, Key: s.Key}); err != nil {
			sc.warnf("could not write to the journal: %v", err)
		}
	}
}

// flushUnreported is what an end that couldn't record leaving does: when
// the journal, read without the lock if it couldn't take it, has it as the
// session's last member, it stops the collector and prints the output kept
// for the end, so the output isn't lost with the report.
func (sc *sessionContext) flushUnreported(env *Env, name string, s *state.Session) {
	if s == nil {
		s = state.FindOpen(sc.read(), name, sc.scope)
	}

	if s != nil && s.Members <= 1 {
		sc.flush(env, s)
		sc.listDocuments(env, sc.label, sc.sessionDocuments(s))
	}

	// The journal may still take this where it took nothing else.
	if s != nil {
		if err := sc.journal.Append(state.Record{Event: state.EventEndUnreported, Key: s.Key}); err != nil {
			sc.warnf("could not write to the journal: %v", err)
		}
	}
}

// flush stops the session's collector and prints its output when it was
// kept for the end.
func (sc *sessionContext) flush(env *Env, s *state.Session) {
	sc.stopCollector(s)

	if s.FIFO && s.JobLog == state.JobLogAtEnd {
		sc.printLog(env, s.Key)
	}
}

func (sc *sessionContext) printLog(env *Env, key string) {
	f, err := os.Open(sc.journal.SessionLog(key))
	if errors.Is(err, os.ErrNotExist) {
		return
	}

	if err != nil {
		sc.warnf("could not print the output: %v", err)
		return
	}
	defer f.Close()

	if _, err := io.Copy(env.Stdout, f); err != nil {
		sc.warnf("could not print the output: %v", err)
	}
}

func parseExitCode(s string) (*int, bool) {
	code, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return nil, false
	}

	return &code, true
}

// exitCodesText is a session's exit codes, as in "exit code 2" or
// "exit codes 0, 2".
func exitCodesText(codes []*int) string {
	texts := make([]string, len(codes))
	for i, c := range codes {
		if c == nil {
			texts[i] = "not a number"
		} else {
			texts[i] = strconv.Itoa(*c)
		}
	}

	if len(texts) == 1 {
		return "exit code " + texts[0]
	}

	return "exit codes " + strings.Join(texts, ", ")
}

func sessionSummary(codes []*int, d time.Duration) string {
	took := d.Round(time.Millisecond)
	text := exitCodesText(codes)

	if len(codes) == 1 {
		return fmt.Sprintf("E%s after %s.", text[1:], took)
	}

	return fmt.Sprintf("E%s, from %d begin and end pairs, after %s.", text[1:], len(codes), took)
}
