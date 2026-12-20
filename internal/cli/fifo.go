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

	"github.com/aucampia/checkmuxer/internal/capture"
	"github.com/aucampia/checkmuxer/internal/state"
)

const (
	streamStdout = "stdout"
	streamStderr = "stderr"
)

// FifoCmd is `checkmuxer fifo`.
type FifoCmd struct {
	Name   string `arg:"" help:"The check run's name."`
	Stream string `arg:"" enum:"stdout,stderr"         help:"stdout or stderr."`
}

// CollectCmd is the collector `begin --fifo` starts. It isn't for people
// to run.
type CollectCmd struct {
	Dir   string `required:""`
	Key   string `required:""`
	Scope string `required:""`
}

// Run implements the command.
func (c *FifoCmd) Run(env *Env) error {
	fallback := "/dev/" + c.Stream

	cfg, log := loadConfig(env)
	if !cfg.ReportingEnabled() {
		fmt.Fprintln(env.Stdout, fallback)
		return nil
	}

	journal := state.Journal{Dir: cfg.JobDir()}
	records, errs := journal.Read()
	for _, e := range errs {
		log.warning(c.Name + ": " + e.Error())
	}

	s := state.FindOpen(records, c.Name, state.CurrentScope(cfg.Scope).String())
	if s == nil || !collectorRunning(s) {
		log.warning(fmt.Sprintf("%s: no open check run from begin --fifo, so this %s only goes to the job log", c.Name, c.Stream))
		fmt.Fprintln(env.Stdout, fallback)

		return nil
	}

	fmt.Fprintln(env.Stdout, journal.SessionFIFO(s.Key, c.Stream))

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

	journal := state.Journal{Dir: c.Dir}
	err := capture.Collector{
		Streams: []capture.Stream{
			{FIFO: journal.SessionFIFO(c.Key, streamStdout), Echo: env.Stdout},
			{FIFO: journal.SessionFIFO(c.Key, streamStderr), Echo: env.Stderr},
		},
		Log:  journal.SessionLog(c.Key),
		Stop: stop,
		Gone: func() bool { return scopeStale(c.Scope) },
	}.Run()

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
// it before end.
func (sc *sessionContext) startCollector(env *Env, opened *state.Record, eval bool) error {
	for _, stream := range []string{streamStdout, streamStderr} {
		if err := unix.Mkfifo(sc.journal.SessionFIFO(opened.Key, stream), 0o600); err != nil {
			return fmt.Errorf("mkfifo: %w", err)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}

	//nolint:gocritic // The collector outlives begin on purpose, in a session of its own.
	cmd := exec.Command(exe, "collect", "--dir", sc.journal.Dir, "--key", opened.Key, "--scope", opened.Scope)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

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

	if err := cmd.Start(); err != nil {
		return err
	}

	pid := cmd.Process.Pid
	if err := cmd.Process.Release(); err != nil {
		sc.warnf("could not release the collector process: %v", err)
	}

	return sc.journal.Append(state.Record{Event: state.EventCollector, Key: opened.Key, PID: pid, Host: state.Hostname()})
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
	if !s.FIFO || s.CollectorPID == 0 || s.CollectorStopped {
		return false
	}

	return collectorAlive(s)
}

// collectorAlive says the session's collector process still runs, which
// only this host can tell, so one on another host always counts as alive.
func collectorAlive(s *state.Session) bool {
	return !state.OnThisHost(s.CollectorHost) || unix.Kill(s.CollectorPID, 0) == nil
}

// waitForCollector waits for the session's opening begin to start its
// collector, as when begins run in parallel.
func (sc *sessionContext) waitForCollector(key string) *state.Session {
	return sc.waitFor(key, func(s *state.Session) bool { return !s.FIFO || s.CollectorPID != 0 })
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
		if err := unix.Kill(s.CollectorPID, unix.SIGTERM); err != nil && err != unix.ESRCH {
			sc.warnf("could not stop the collector: %v", err)
		}
	}

	s = sc.waitFor(s.Key, func(s *state.Session) bool { return s.CollectorStopped || !collectorAlive(s) })

	switch {
	case s != nil && s.CollectorStopped:
		return s
	case s != nil && !collectorAlive(s):
		// As when it couldn't write to the journal.
		sc.warnf("the collector exited without recording that it stopped, so some output may be missing")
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

		time.Sleep(50 * time.Millisecond) //nolint:gocritic // A poll of at most createdWait, in a command a signal ends at once.
	}
}

// signalTraps give the EXIT trap a signal's exit code: bash otherwise runs
// it with $? 0 when a signal stops the script, which end would report as
// success, and busybox sh doesn't run it at all.
const signalTraps = "trap 'exit 129' HUP\ntrap 'exit 130' INT\ntrap 'exit 143' TERM\n"

// printEval prints the shell code for begin --fifo --eval: redirects into
// the session's FIFOs when its collector runs, and a trap that ends the
// check on exit.
func (c *BeginCmd) printEval(env *Env, sc *sessionContext, s *state.Session) {
	if !c.Eval {
		return
	}

	var b strings.Builder

	if s != nil && collectorRunning(s) {
		fmt.Fprintf(&b, "exec 3>&1 4>&2 >%s 2>%s\n",
			shellQuote(sc.journal.SessionFIFO(s.Key, streamStdout)),
			shellQuote(sc.journal.SessionFIFO(s.Key, streamStderr)))
		b.WriteString(signalTraps)
		fmt.Fprintf(&b, "trap %s EXIT\n", shellQuote(
			"rc=$?; exec >&3 2>&4 3>&- 4>&-; "+selfCommand()+" end "+shellWord(c.Name)+` "$rc"`))
	} else {
		b.WriteString(signalTraps)
		fmt.Fprintf(&b, "trap %s EXIT\n", shellQuote(selfCommand()+" end "+shellWord(c.Name)+` "$?"`))
	}

	if _, err := io.WriteString(env.Stdout, b.String()); err != nil {
		sc.warnf("could not print the shell code for --eval, so the shell won't run end: %v", err)
	}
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
