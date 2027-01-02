package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
	"github.com/aucampia/checkmuxer/internal/capture"
	"github.com/aucampia/checkmuxer/internal/state"
)

const (
	streamStdout = "stdout"
	streamStderr = "stderr"
)

// FifoCmd is `checkmuxer fifo`.
type FifoCmd struct {
	jobFlags

	First  *string `arg:"" optional:""`
	Second *string `arg:"" optional:""`
}

// CollectCmd is the collector `begin --fifo` starts. It isn't for people
// to run.
type CollectCmd struct {
	Dir   string `required:""`
	Key   string `required:""`
	Scope string `required:""`
	// ReadyFD is the pipe begin waits on, told "ready" once the collector
	// reads its FIFOs, or why it couldn't start.
	ReadyFD int `name:"ready-fd"`
}

// collectorReady is what the collector sends begin once it reads its FIFOs.
const collectorReady = "ready\n"

// Run implements the command.
func (c *FifoCmd) Run(env *Env) error {
	env.useJobFlags(c.jobFlags)

	name, stream, err := env.nameAndLast("fifo", "the stream", c.First, c.Second)
	if err != nil {
		return err
	}

	if stream != streamStdout && stream != streamStderr {
		alone := ""
		if c.Second == nil {
			alone = ", and one argument alone is the stream"
		}

		return usageError(fmt.Sprintf("fifo: stream %q isn't one of stdout, stderr%s", stream, alone))
	}

	fallback := "/dev/" + stream

	cfg, log := loadConfig(env)
	if !cfg.ReportingEnabled() {
		env.sayUnreported(cfg, log, cfg.FullName(name), false)
		fmt.Fprintln(env.Stdout, fallback)
		return nil
	}

	label := cfg.FullName(name)
	journal := state.Journal{Dir: cfg.JobDir()}
	records, errs := journal.Read()
	for _, e := range errs {
		log.warning(label + ": " + e.Error())
	}

	s := state.FindOpen(records, name, state.CurrentScope(cfg.Scope).String())
	const noCheck = "no open check run from begin --fifo"

	why := noCheck
	if s != nil {
		switch down := collectorDown(s); {
		case down == "":
			why = ""
		case s.CheckRunID != 0 && !s.Completed:
			why = "the check is open, but " + down
		}
	}

	if why != "" {
		log.warning(fmt.Sprintf("%s: %s, so this %s only goes to the job log", label, why, stream))
		fmt.Fprintln(env.Stdout, fallback)

		return nil
	}

	fmt.Fprintln(env.Stdout, journal.SessionFIFO(s.Key, stream))

	return nil
}

// Run implements the command.
func (c *CollectCmd) Run(env *Env) error {
	signal.Ignore(syscall.SIGPIPE, syscall.SIGINT, syscall.SIGHUP)

	stop := make(chan struct{})
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)

	go func() {
		<-sigs
		close(stop)
	}()

	var ready *os.File
	if c.ReadyFD > 0 {
		ready = os.NewFile(uintptr(c.ReadyFD), "ready")
	}

	// tell sends begin msg, once; begin takes a message it doesn't get as
	// a failure to start.
	var (
		tellErr error
		started bool
	)

	tell := func(msg string) {
		if ready == nil {
			return
		}

		_, err := io.WriteString(ready, msg)
		tellErr = errors.Join(err, ready.Close())
		ready = nil
	}

	journal := state.Journal{Dir: c.Dir}
	err := capture.Collector{
		Streams: []capture.Stream{
			{FIFO: journal.SessionFIFO(c.Key, streamStdout), Echo: env.Stdout},
			{FIFO: journal.SessionFIFO(c.Key, streamStderr), Echo: env.Stderr},
		},
		Log:   journal.SessionLog(c.Key),
		Stop:  stop,
		Gone:  func() bool { return scopeStale(c.Scope) },
		Ready: func() { started = true; tell(collectorReady) },
	}.Run()

	if err != nil {
		tell(err.Error())
	}

	err = errors.Join(err, tellErr)

	// begin records a collector that never started, once it has stopped it.
	if c.ReadyFD > 0 && !started {
		return err
	}

	// Its stderr is /dev/null unless the output goes live to the job log,
	// so the journal tells end and finalize what failed.
	stopped := state.Record{Event: state.EventCollectorStopped, Key: c.Key}
	if err != nil {
		stopped.Error = err.Error()
	}

	return errors.Join(err, journal.Append(stopped))
}

// startCollector makes the session's FIFOs and starts a collector for them
// in a session of its own, so a terminal's Ctrl-C or hangup doesn't stop
// it before end. When it can't, it records the collector as stopped, so
// joining begins and end don't wait for it.
func (sc *sessionContext) startCollector(env *Env, opened *state.Record, eval bool) error {
	pid, err := sc.launchCollector(env, opened, eval)
	if err != nil {
		stopped := state.Record{Event: state.EventCollectorStopped, Key: opened.Key, Error: err.Error()}

		return errors.Join(err, sc.journal.Append(stopped))
	}

	return sc.journal.Append(state.Record{Event: state.EventCollector, Key: opened.Key, PID: pid, Host: state.Hostname()})
}

// launchCollector returns the pid of a collector that reads the session's
// FIFOs.
func (sc *sessionContext) launchCollector(env *Env, opened *state.Record, eval bool) (int, error) {
	for _, stream := range []string{streamStdout, streamStderr} {
		if err := unix.Mkfifo(sc.journal.SessionFIFO(opened.Key, stream), 0o600); err != nil {
			return 0, fmt.Errorf("mkfifo: %w", err)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}

	ready, readyW, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer ready.Close()

	//nolint:gocritic // The collector outlives begin on purpose, in a session of its own.
	cmd := exec.Command(exe, "collect", "--dir", sc.journal.Dir, "--key", opened.Key, "--scope", opened.Scope, "--ready-fd", "3")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{readyW}

	if opened.JobLog == state.JobLogLive {
		// $(...) around begin --eval waits for its stdout to close, so the
		// collector echoes both streams to stderr then.
		if eval {
			cmd.Stdout = fileOf(env.Stderr)
		} else {
			cmd.Stdout = fileOf(env.Stdout)
		}

		cmd.Stderr = fileOf(env.Stderr)
	}

	err = cmd.Start()
	if closeErr := readyW.Close(); closeErr != nil {
		sc.warnf("could not close the collector's ready pipe: %v", closeErr)
	}

	if err != nil {
		return 0, err
	}

	// Until the collector has its FIFOs open, a writer that opens one
	// would block, and for ever if the collector then fails.
	if err := awaitReady(ready); err != nil {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			sc.warnf("could not stop the collector: %v", err)
		}

		_ = cmd.Wait() //nolint:errcheck // It was killed, or has failed and said why.

		return 0, err
	}

	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		sc.warnf("could not release the collector process: %v", err)
	}

	return pid, nil
}

// awaitReady waits a few seconds for the collector to say it is ready, and
// returns why it isn't when it doesn't.
func awaitReady(ready *os.File) error {
	if err := ready.SetReadDeadline(time.Now().Add(createdWait)); err != nil {
		return err
	}

	msg, err := io.ReadAll(ready)

	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return errors.New("the collector didn't start in time")
	case err != nil:
		return err
	case string(msg) == collectorReady:
		return nil
	case len(msg) == 0:
		return errors.New("the collector exited before it started")
	default:
		return errors.New(string(msg))
	}
}

// fileOf hands a stream to a child as is, which only works for a file. A
// child given nil gets /dev/null.
func fileOf(w io.Writer) io.Writer {
	if f, ok := w.(*os.File); ok {
		return f
	}

	return nil
}

func collectorRunning(s *state.Session) bool {
	return collectorDown(s) == ""
}

// collectorDown says why the session has no running collector, or is empty
// when it has one.
func collectorDown(s *state.Session) string {
	switch {
	case !s.FIFO:
		return "its first begin had no --fifo"
	case s.CollectorPID == 0 && s.CollectorStopped:
		return "its collector couldn't start"
	case s.CollectorPID == 0:
		return "its collector hasn't started"
	case s.CollectorStopped:
		return "its collector has stopped"
	case !collectorAlive(s):
		return "its collector died"
	default:
		return ""
	}
}

// collectorAlive says the session's collector process still runs, which
// only this host can tell, so one on another host always counts as alive.
func collectorAlive(s *state.Session) bool {
	return !state.OnThisHost(s.CollectorHost) || state.ProcessRuns(s.CollectorPID)
}

func (sc *sessionContext) collectorAlive(s *state.Session) bool {
	if sc.alive != nil {
		return sc.alive(s)
	}

	return collectorAlive(s)
}

// waitForCollector waits for the session's opening begin to start its
// collector, as when begins run in parallel, or for the collector to
// record that it couldn't.
func (sc *sessionContext) waitForCollector(key string) *state.Session {
	return sc.waitFor(key, func(s *state.Session) bool { return !s.FIFO || s.CollectorPID != 0 || s.CollectorStopped })
}

// stopCollector stops the session's collector, waits for it to have read
// everything, and warns of what it couldn't keep or echo.
func (sc *sessionContext) stopCollector(s *state.Session) {
	if !s.FIFO {
		return
	}

	s = sc.waitForCollector(s.Key)
	if s == nil || s.CollectorPID == 0 {
		return
	}

	if !s.CollectorStopped {
		s = sc.signalCollector(s)
	}

	if s != nil && s.CollectorError != "" {
		sc.warnf("the collector couldn't keep or echo all the output: %s", s.CollectorError)
	}
}

// signalCollector tells the session's collector to stop, and returns the
// session once it has, or nil when it doesn't in time.
func (sc *sessionContext) signalCollector(s *state.Session) *state.Session {
	if state.OnThisHost(s.CollectorHost) {
		if err := unix.Kill(s.CollectorPID, unix.SIGTERM); err != nil && !errors.Is(err, unix.ESRCH) {
			sc.warnf("could not stop the collector: %v", err)
		}
	}

	s = sc.waitFor(s.Key, func(s *state.Session) bool { return s.CollectorStopped || !sc.collectorAlive(s) })

	if s != nil && !s.CollectorStopped && !sc.collectorAlive(s) {
		// It may have recorded collector_stopped between the read and its
		// exit, so read again now that it can't append any more.
		s = state.FindByKey(sc.read(), s.Key)
		if s != nil && !s.CollectorStopped {
			// As when it couldn't write to the journal.
			sc.warnf("the collector exited without recording that it stopped, so some output may be missing")
			return s
		}
	}

	if s != nil && s.CollectorStopped {
		return s
	}

	sc.warnf("the collector didn't stop, so some output may be missing")

	return nil
}

// waitFor waits a few seconds for the session to satisfy done, and returns
// it as it last read it.
func (sc *sessionContext) waitFor(key string, done func(*state.Session) bool) *state.Session {
	deadline := time.Now().Add(createdWait)

	for {
		s := state.FindByKey(sc.read(), key)
		if s == nil || done(s) || time.Now().After(deadline) {
			return s
		}

		time.Sleep(50 * time.Millisecond) //nolint:gocritic // A poll of at most createdWait.
	}
}

// signalTraps give the EXIT trap a signal's exit code: bash otherwise runs
// it with $? 0 when a signal stops the script, which end would report as
// success, and busybox sh doesn't run it at all.
const signalTraps = "trap 'exit 129" + ownMark + "' HUP\ntrap 'exit 130" + ownMark + "' INT\ntrap 'exit 143" + ownMark + "' TERM\n"

// ownMark ends the body of every trap checkmuxer prints, so a later begin
// --eval in the same shell doesn't take one for the script's.
const ownMark = " #checkmuxer"

// holdSignals starts the EXIT trap: one of signalTraps' signals that arrives
// while end runs would exit the trap before dieBySignal, so it is only noted.
const holdSignals = `rc=$?; trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM; `

// dieBySignal ends the EXIT trap, after an end that a signal may have killed: after one of signalTraps, the shell dies of
// the signal, so that a script that called it stops too. In a subshell $$ is
// the script around it, and sh, which has no BASHPID, asks a child.
const dieBySignal = ` || [ "$rc" -ge 129 ]; case $rc in 129|130|143) trap - HUP INT TERM; ` +
	`kill -$((rc - 128)) ` + selfPID + ` ;; esac`

// printUnset unsets, for the rest of the script begin --eval is in, the
// variables set for this check, reporting or not.
func printUnset(env *Env) {
	var set []string

	for _, name := range checkVariables {
		if _, ok := env.Lookup(name); ok {
			set = append(set, name)
		}
	}

	if len(set) == 0 {
		return
	}

	if _, err := fmt.Fprintf(env.Stdout, "unset %s\n", strings.Join(set, " ")); err != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: could not print the shell code for --eval: %v\n", err)
	}
}

// exports is the shell code that passes on what was given as options.
func (e *Env) exports() string {
	var b strings.Builder

	for _, kv := range e.passed {
		fmt.Fprintf(&b, "export %s=%s\n", kv[0], shellQuote(kv[1]))
	}

	return b.String()
}

// printEval prints the shell code for begin --eval: with --fifo, redirects
// into the session's FIFOs when its collector runs, and the traps that end the
// check on exit.
func (c *BeginCmd) printEval(env *Env, sc *sessionContext, s *state.Session) {
	if !c.Eval {
		return
	}

	var b strings.Builder

	// The script's own calls, such as tee, and the end on exit read it.
	b.WriteString(env.exports())

	redirect := s != nil && collectorRunning(s)
	if redirect {
		fmt.Fprintf(&b, "exec 3>&1 4>&2 >%s 2>%s\n",
			shellQuote(sc.journal.SessionFIFO(s.Key, streamStdout)),
			shellQuote(sc.journal.SessionFIFO(s.Key, streamStderr)))
	}

	b.WriteString(c.keepTraps(env, sc, redirect))

	if _, err := io.WriteString(env.Stdout, b.String()); err != nil {
		sc.warnf("could not print the shell code for --eval, so the shell won't run end: %v", err)
	}
}

// keepTraps is code that has the shell list its traps into a file, which
// dash only does in full into one, and sets the ones eval-traps then prints.
// A bash subshell lists its parent's until it sets or resets one, so one that
// little uses is reset, and set again, which in a subshell installs a
// parent's trap for it. Without a file, the script's traps are replaced.
func (c *BeginCmd) keepTraps(env *Env, sc *sessionContext, redirect bool) string {
	path, err := trapsFile(sc.journal.Dir, env.endSettings(sc.cfg))
	if err != nil {
		sc.warnf("the script's own traps are replaced: %v", err)

		return trapCode(nil, env.endSettings(sc.cfg), c.Name, redirect)
	}

	restore := ""
	if redirect {
		restore = " restore"
	}

	return fmt.Sprintf(`[ "${BASH_SUBSHELL:-0}" = 0 ] || { _checkmuxer_urg=$(trap -p URG); trap - URG; eval "$_checkmuxer_urg"; }
trap >|%[1]s
eval "$(%[2]s eval-traps -- %[1]s %[4]s%[3]s || echo false)"
`, shellQuote(path), selfCommand(), restore, shellWord(c.Name))
}

// trapsFile makes an empty file for a shell to list its traps into, and one
// beside it with settings, for eval-traps.
func trapsFile(dir, settings string) (string, error) {
	f, err := os.CreateTemp(dir, "traps-*")
	if err != nil {
		f, err = os.CreateTemp("", "checkmuxer-traps-*")
	}

	if err != nil {
		return "", err
	}

	err = errors.Join(f.Close(), atomicfile.WriteFile(f.Name()+settingsSuffix, []byte(settings)))
	if err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}

	return f.Name(), nil
}

// endName is name as an argument of end, which would take one that starts
// with a dash for a flag.
func endName(name string) string {
	if strings.HasPrefix(name, "-") {
		return "-- " + shellWord(name)
	}

	return shellWord(name)
}

// selfCommand is how a shell runs this checkmuxer: by name when that finds
// it on PATH, else by its path.
func selfCommand() string {
	exe, err := os.Executable()
	if err != nil {
		return "checkmuxer"
	}

	if found, err := exec.LookPath("checkmuxer"); err == nil {
		a, errA := filepath.EvalSymlinks(found)
		b, errB := filepath.EvalSymlinks(exe)

		if errA == nil && errB == nil && a == b {
			return "checkmuxer"
		}
	}

	return shellQuote(exe)
}

var plainShellWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// shellWord quotes s for a shell only when it needs it, so the common case
// reads as typed.
func shellWord(s string) string {
	if plainShellWord.MatchString(s) {
		return s
	}

	return shellQuote(s)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
