package cli

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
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

	gogh "github.com/google/go-github/v94/github"
	"golang.org/x/term"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
	"github.com/aucampia/checkmuxer/internal/values"
)

const (
	defaultHost = "github.com"
	// The longest any wait on the browser lasts; GitHub's manifest codes
	// last an hour too.
	browserWait = time.Hour
)

// appFlags are the flags every `github app` command takes.
type appFlags struct {
	Hostname values.Host `cmenv:"CHECKMUXER_APP_HOSTNAME" help:"The GitHub server, as gh's --hostname. Defaults to GH_HOST, then the remote of the working directory's repository with --current-repo or --current-org, then gh's default host." placeholder:"HOST"`
	DataDir  *string     `cmenv:"CHECKMUXER_DATA_DIR" help:"The directory of the App record and key files. Defaults to CHECKMUXER_DATA_DIR, then $XDG_DATA_HOME/checkmuxer, then ~/.local/share/checkmuxer." placeholder:"DIR"`
	Verbose  bool        `cmenv:"CHECKMUXER_APP_VERBOSE" help:"Also show the commands and calls that only read."                                                                                                                                short:"v"`
}

// appSession is one run of a `github app` command.
type appSession struct {
	// downloadDir is --download-dir, when given.
	downloadDir string
	env         *Env
	ctx         context.Context //nolint:containedctx // One per command run.
	flags       appFlags
	apply       bool
	browse      bool
	gh          *ghRunner
	// ghClient calls GitHub with gh's token; client makes it.
	ghClient *gogh.Client
	// limits keeps the first rate limit any call hits, which cancels ctx
	// and refuses every change after it.
	limits *github.RateLimits
	echo   echoer
	// self is how checkmuxer was run, to start the commands it suggests.
	self    string
	host    string
	server  string
	apiURL  string
	login   string
	scopes  []string
	dataDir string
	// dataDirArg says the data directory goes in suggested commands as
	// --data-dir, since it isn't the default one.
	dataDirArg bool

	steps []string
	done  int
	// partly and notDone are the steps a fallback took the place of: those
	// that stopped part way, and those that stopped before any change.
	partly  []string
	notDone []string
	// changes counts the changes run, and changesAtDone those run when the
	// last step was done, so a step stopped part way shows.
	changes       int
	changesAtDone int

	// appGone says GitHub no longer knows the app the stored key signs as.
	appGone bool
	// unrecorded is an app findApp found that the App record doesn't have.
	unrecorded *ghapp.App

	// varCache holds the variables read, until something changes.
	varCache map[string]map[string]string

	// browsers are the browsers being opened, which the command doesn't
	// wait on, since one run straight from BROWSER can stay running until
	// its window closes.
	browsers sync.WaitGroup
}

// browserGrace is how long a command, once done, waits for the browsers it
// opened to start.
const browserGrace = 2 * time.Second

// runApp runs fn in a session, and reports what was done and what wasn't
// when it stops part way. A rate limit that any call hit is in what it
// returns, whatever fn returned.
func runApp(env *Env, flags appFlags, apply, noBrowser bool, fn func(*appSession) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), interrupts()...)
	defer stop()

	ctx, limits := github.NewRateLimits(ctx)

	s := &appSession{env: env, ctx: ctx, flags: flags, apply: apply, browse: !noBrowser, self: env.Self, limits: limits}
	if s.self == "" {
		s.self = "checkmuxer"
	}
	s.echo = echoer{w: env.Stdout, paint: env.Out.Notice}
	s.gh = &ghRunner{environ: env.environ(), limits: limits}

	if flags.Verbose {
		s.gh.trace = func(line string) { fmt.Fprintln(env.Stderr, env.Err.Dim(line)) }
	}

	err := s.withRateLimit(fn(s))

	if err != nil && s.apply && len(s.steps) > 0 {
		s.reportStop()
	}

	s.waitBrowsers()

	return err
}

// withRateLimit is err, given the rate limit the session keeps: err as it
// is when it says the rate limit already, the rate limit alone in place of
// the context it cancelled, and both otherwise, so that a failure after it,
// such as to keep a key, still shows.
func (s *appSession) withRateLimit(err error) error {
	rl := s.limits.Err()

	switch {
	case rl == nil || errors.Is(err, rl):
		return err
	case err == nil || onlyCancelled(err) && errors.Is(context.Cause(s.ctx), rl):
		return rl
	default:
		return errors.Join(rl, err)
	}
}

// onlyCancelled says whether err says nothing but that a context was
// cancelled: one that joins it to another failure says more.
func onlyCancelled(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			if !onlyCancelled(e) {
				return false
			}
		}

		return true
	}

	if next := errors.Unwrap(err); next != nil {
		return onlyCancelled(next)
	}

	return errors.Is(err, context.Canceled)
}

// keepRateLimit keeps a rate limit that err holds from a call made outside
// the session, such as the manifest conversion's, as one a call through it
// hit.
func (s *appSession) keepRateLimit(err error) {
	if rl, ok := errors.AsType[*github.RateLimitError](err); ok {
		s.limits.Keep(rl)
	}
}

// interrupts are the signals a `github app` command stops on rather than
// dies of: Ctrl-C, SIGTERM and the SIGHUP of a closed terminal. A SIGHUP
// ignored, as under nohup, stays ignored, since catching it would undo that.
func interrupts() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}

	return signals
}

// samePress is how soon after an interrupt another is taken for the same
// press of Ctrl-C: under `go tool`, it arrives both from the terminal and
// forwarded by go.
const samePress = 500 * time.Millisecond

// holdInterrupts covers a call that an interrupt mustn't cut short: the
// first one only says so, and the next one aborts the call. A SIGHUP never
// aborts it, nor counts as the first: a closing terminal can send several,
// and leaves nobody to have meant it. done ends the cover.
func (s *appSession) holdInterrupts(abort context.CancelFunc) (done func()) {
	return s.holdInterruptsFor(samePress, abort)
}

// holdInterruptsFor is holdInterrupts, taking an interrupt within window of
// the first for the same press.
func (s *appSession) holdInterruptsFor(window time.Duration, abort context.CancelFunc) (done func()) {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, interrupts()...)

	stop := make(chan struct{})

	var watching sync.WaitGroup

	watching.Go(func() {
		// When the first interrupt that someone meant came.
		var first time.Time

		more := "again"

		select {
		case sig := <-signals:
			if sig == syscall.SIGHUP {
				more = "twice"
			} else {
				first = time.Now()
			}
		case <-stop:
			return
		}

		s.warnf("getting the new app's id and key, which an interrupt would lose; waiting for it. Interrupt %s to abort.", more)

		for {
			select {
			case sig := <-signals:
				switch {
				case sig == syscall.SIGHUP:
				case first.IsZero():
					first = time.Now()
				case time.Since(first) >= window:
					abort()
					return
				}
			case <-stop:
				return
			}
		}
	})

	return func() {
		signal.Stop(signals)
		close(stop)
		watching.Wait()
	}
}

// openBrowser opens u in the background, so that the command goes on, such
// as to serve the page the browser loads, while the browser runs. Once a
// rate limit stopped the session, it opens nothing.
func (s *appSession) openBrowser(u string) {
	if s.limits.Err() != nil {
		return
	}

	s.browsers.Go(func() {
		if err := ghapp.OpenBrowser(context.WithoutCancel(s.ctx), s.lookup("BROWSER"), u, s.env.Stderr, s.env.Stderr); err != nil {
			s.warnf("couldn't open a browser (%v); open the URL yourself", err)
		}
	})
}

// waitBrowsers gives the browsers opened a moment to start, or to fail,
// and leaves those still running.
func (s *appSession) waitBrowsers() {
	done := make(chan struct{})

	go func() {
		s.browsers.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(browserGrace):
	}
}

// plan names the steps a command with --apply takes, in order, for the
// report when it stops part way.
// Steps already done stay, so setup's registration comes before install's
// steps.
func (s *appSession) plan(steps ...string) { s.steps = append(s.steps[:s.done:s.done], steps...) }

// stepDone marks the next planned step done, unless a rate limit stopped
// the session, after which a step's changes may not all have gone through.
func (s *appSession) stepDone() {
	if s.limits.Err() != nil {
		return
	}

	s.markDone()
}

// markDone marks the next planned step done, even after a rate limit, for
// a fallback whose change is known to have gone through.
func (s *appSession) markDone() {
	if s.done < len(s.steps) {
		s.done++
	}

	s.changesAtDone = s.changes
}

// fallBack takes the next planned step, which stopped, off the plan, to be
// reported as done part way or not at all, and plans the fallback's steps
// in place of it and those after it.
func (s *appSession) fallBack(steps ...string) {
	if s.done < len(s.steps) {
		if stopped := s.steps[s.done]; s.changes > s.changesAtDone {
			s.partly = append(s.partly, stopped)
		} else {
			s.notDone = append(s.notDone, stopped)
		}
	}

	s.changesAtDone = s.changes
	s.steps = s.steps[:s.done]
	s.plan(steps...)
}

func (s *appSession) reportStop() {
	w := s.env.Stderr
	partly := s.changes > s.changesAtDone

	if s.done == 0 && !partly && len(s.partly) == 0 {
		fmt.Fprintln(w, s.env.Err.Warning("Stopped before changing anything."))

		return
	}

	fmt.Fprintln(w, s.env.Err.Warning("Stopped part way."))

	list := func(title string, steps []string) {
		if len(steps) == 0 {
			return
		}

		fmt.Fprintln(w, title)

		for _, st := range steps {
			fmt.Fprintf(w, "  - %s\n", st)
		}
	}

	rest := s.steps[s.done:]
	partlyDone := s.partly

	if partly && len(rest) > 0 {
		partlyDone = append(slices.Clip(partlyDone), rest[0])
		rest = rest[1:]
	}

	list("Done:", s.steps[:s.done])
	list("Partly done:", partlyDone)
	list("Not done:", append(slices.Clip(s.notDone), rest...))
}

func (s *appSession) lookup(name string) string {
	v, _ := s.env.Lookup(name)

	return strings.TrimSpace(v)
}

func (s *appSession) sayf(format string, args ...any) {
	fmt.Fprintf(s.env.Stdout, format+"\n", args...)
}

func (s *appSession) warnf(format string, args ...any) {
	fmt.Fprintf(s.env.Stderr, "%s %s: %s\n", s.env.Err.Dim("checkmuxer:"), s.env.Err.Warning("warning"), fmt.Sprintf(format, args...))
}

func (s *appSession) trace(line string) {
	if s.gh.trace != nil {
		s.gh.trace(line)
	}
}

func (s *appSession) bold(v string) string   { return s.env.Out.Bold(v) }
func (s *appSession) notice(v string) string { return s.env.Out.Notice(v) }

// change runs a change, echoed first as desc; without --apply it only says
// it would.
func (s *appSession) change(desc string, run func() error) error {
	if err := s.limits.Err(); err != nil {
		return err
	}

	if !s.apply {
		fmt.Fprintf(s.env.Stdout, "  would run: %s\n", desc)

		return nil
	}

	s.echo.line(desc)

	// Counted before it runs, since a change that fails may still have
	// changed something.
	s.changes++

	return run()
}

// local makes a change on this computer, such as deleting a file; without
// --apply it only says it would.
func (s *appSession) local(desc string, run func() error) error {
	if err := s.limits.Err(); err != nil {
		return err
	}

	if !s.apply {
		s.describe(desc)

		return nil
	}

	s.making(desc)

	return run()
}

// removeFile deletes the file at path, as a change on this computer.
func (s *appSession) removeFile(desc, path string) error {
	return s.local(desc, func() error { return os.Remove(path) })
}

// removeFileIfAny is removeFile, for a file that may already be gone.
func (s *appSession) removeFileIfAny(desc, path string) error {
	return s.local(desc, func() error {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return err
	})
}

// writeKeyFile writes pem to a new key file at path, as a change on this
// computer.
func (s *appSession) writeKeyFile(desc, path string, pem []byte) error {
	return s.local(desc, func() error { return ghapp.WriteNewKeyFile(path, pem) })
}

// replaceKeyFile puts key at path in place of the key replaces, as a change
// on this computer; it refuses anything else there.
func (s *appSession) replaceKeyFile(desc, path string, key *ghapp.Key, replaces string) error {
	return s.local(desc, func() error { return ghapp.ReplaceKeyFile(path, key, replaces) })
}

// writeFallbackKey writes a key that would otherwise be lost to the
// default file path, or one beside it when that is taken.
func (s *appSession) writeFallbackKey(owner string, key *ghapp.Key) (string, error) {
	path := s.defaultKeyFile(owner)

	for i := 1; ; i++ {
		err := ghapp.WriteNewKeyFile(path, key.PEM)
		if err == nil {
			key.Path = ghapp.KeyPath(path)
			fmt.Fprintf(s.env.Stderr, "Wrote the private key %s to %s, so it isn't lost.\n", key.Fingerprint, path)

			return path, nil
		}

		if !errors.Is(err, os.ErrExist) || i > 100 {
			return "", err
		}

		path = s.defaultKeyFile(owner) + "." + strconv.Itoa(i)
	}
}

// keyringPut puts key in the system keyring as account, in place of the key
// replaces or of nothing, as a change on this computer; it refuses anything
// else there.
func (s *appSession) keyringPut(desc, account string, key *ghapp.Key, replaces string) error {
	return s.local(desc, func() error { return ghapp.Keyring{}.Put(account, key, replaces) })
}

// keyringDelete deletes account's key from the system keyring, as a change
// on this computer.
func (s *appSession) keyringDelete(desc, account string) error {
	return s.local(desc, func() error { return ghapp.Keyring{}.Delete(account) })
}

// making says a change on this computer is being made, and counts it.
func (s *appSession) making(desc string) {
	fmt.Fprintf(s.env.Stdout, "  %s\n", doing(desc))

	s.changes++
}

// describe says what a dry run would do on this computer, for a change
// that has nothing to run until the steps before it are made.
func (s *appSession) describe(desc string) {
	fmt.Fprintf(s.env.Stdout, "  would: %s\n", desc)
}

// changeRecord changes the App record in memory, which can't fail; without
// --apply it only says it would.
func (s *appSession) changeRecord(desc string, change func()) {
	if !s.apply {
		s.describe(desc)

		return
	}

	s.making(desc)
	change()
}

// cmd is a checkmuxer github app command, run the way checkmuxer was,
// with the host and data directory the session uses, so that it acts on
// the same server and App record wherever it is run.
func (s *appSession) cmd(args string) string {
	args += " --hostname " + s.host
	if s.dataDirArg {
		args += " --data-dir " + shellWord(s.dataDir)
	}

	return s.self + " github app " + args
}

// A suggested command carries, as options, what it relies on that a set
// variable could change, so it does the same whatever the variables say.

// ownerArg is --owner for a suggested command about owner's app: always for
// an organization's. For a personal account's, when CHECKMUXER_APP_OWNER is
// set, it is your own login, the only one create takes.
func (s *appSession) ownerArg(owner string, isOrg bool) string {
	switch {
	case isOrg:
		return " --owner " + owner
	case s.lookup("CHECKMUXER_APP_OWNER") != "":
		return " --owner " + cmp.Or(s.login, owner)
	}

	return ""
}

// keyStoreArg is --key-store for a suggested create, when
// CHECKMUXER_APP_KEY_STORE is set: its store, or keyring where create
// refuses it, as it does none, and org for a personal account.
func (s *appSession) keyStoreArg(isOrg bool) string {
	switch store := s.lookup("CHECKMUXER_APP_KEY_STORE"); {
	case store == ghapp.StoreNone || store == ghapp.StoreOrg && !isOrg:
		return " --key-store " + ghapp.StoreKeyring
	case store == ghapp.StoreOrg || store == ghapp.StoreFile || store == ghapp.StoreKeyring:
		return " --key-store " + store
	case store != "":
		return " --key-store " + ghapp.StoreKeyring
	}

	return ""
}

// keySourceArg is --key-source for a suggested install, when
// CHECKMUXER_APP_KEY_SOURCE is set: source, or when source is empty, the
// variable's own.
func (s *appSession) keySourceArg(source string) string {
	v := s.lookup("CHECKMUXER_APP_KEY_SOURCE")

	switch v {
	case "":
		return ""
	case sourceAuto, sourceRepo, sourceOrg, sourceRecord, sourceNew:
		return " --key-source " + cmp.Or(source, v)
	}

	// Not one install takes, so the suggestion mustn't read it.
	return " --key-source " + sourceAuto
}

// newAppSourceArg is keySourceArg for installing an app just registered,
// auto in place of a source that can't have its key: no repository has it
// yet, only key store org put it in the organization's secret, and new is
// refused where installing the organization would write over that one.
func (s *appSession) newAppSourceArg(store string, wholeOrg bool) string {
	v := s.lookup("CHECKMUXER_APP_KEY_SOURCE")
	if v == sourceRepo || v == sourceOrg && store != ghapp.StoreOrg || v == sourceNew && store == ghapp.StoreOrg && wholeOrg {
		return s.keySourceArg(sourceAuto)
	}

	return s.keySourceArg("")
}

// appArg is --client-id for a suggested install of the app, when a variable
// that names an app is set, and could name another.
func (s *appSession) appArg(clientID string) string {
	if clientID == "" || s.lookup("CHECKMUXER_APP_CLIENT_ID") == "" && s.lookup("CHECKMUXER_APP_ID") == "" {
		return ""
	}

	return " --client-id " + shellWord(clientID)
}

// doing turns a change's description, which starts with a verb, as in
// "delete the key", into what is being done, as in "deleting the key".
func doing(desc string) string {
	verb, rest, _ := strings.Cut(desc, " ")
	if ing, ok := gerunds[verb]; ok {
		return ing + " " + rest
	}

	return desc
}

var gerunds = map[string]string{
	"delete": "deleting", "drop": "dropping", "keep": "keeping", "mark": "marking", "put": "putting",
	"record": "recording", "replace": "replacing", "write": "writing",
}

// openPage opens u in the browser, or with --no-browser prints it, and
// says what the user is to do there, action, unless it is empty. Once a
// rate limit stopped the session, it does nothing, since nothing is left to
// do there.
func (s *appSession) openPage(page, action, u string) {
	if s.limits.Err() != nil {
		return
	}

	if !s.apply {
		if action == "" {
			s.sayf("  would open %s: %s", page, s.notice(u))
		} else {
			s.sayf("  would open %s, for you to %s: %s", page, action, s.notice(u))
		}

		return
	}

	if s.browse {
		s.sayf("Opening %s: %s", page, s.notice(u))
	} else {
		s.sayf("Required user action: go to %s: %s", page, s.notice(u))
	}

	if action != "" {
		s.sayf("Required user action: %s.", action)
	}

	if s.browse {
		s.openBrowser(u)
	}
}

// stdinTerminal is stdin, when it is a terminal.
func (s *appSession) stdinTerminal() io.Reader {
	if f, ok := s.env.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return f
	}

	return nil
}

// waitEnter waits for Enter on the terminal.
func (s *appSession) waitEnter(prompt string) error {
	in := s.stdinTerminal()
	if in == nil {
		return errors.New("stdin isn't a terminal, so checkmuxer can't wait for Enter")
	}

	fmt.Fprint(s.env.Stderr, prompt+" Press Enter once done. ")

	line := make(chan error, 1)

	go func() {
		_, err := bufio.NewReader(in).ReadString('\n')
		line <- err
	}()

	select {
	case err := <-line:
		// A closing terminal ends the read as it hangs up.
		if err != nil && s.ctx.Err() != nil {
			return s.ctx.Err()
		}

		return err
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// resolveHost finds the host every call goes to, as I14 says, and checks
// gh is logged in to it. repoHint is the working directory's repository's
// host, when --current-repo or --current-org found it.
func (s *appSession) resolveHost(repoHint string) error {
	host := string(s.flags.Hostname)
	if host == "" {
		host = s.lookup("GH_HOST")
	}

	if host == "" {
		host = repoHint
	}

	if host == "" {
		host = s.ghDefaultHost()
	}

	s.host = strings.ToLower(host)
	s.server = "https://" + s.host
	s.gh.host = s.host

	if v := s.lookup("GITHUB_SERVER_URL"); v != "" {
		u, err := url.Parse(v)
		if err != nil || !strings.EqualFold(u.Host, s.host) {
			return fmt.Errorf("GITHUB_SERVER_URL is %s, another host than %s; unset it, or give --hostname to match", v, s.host)
		}
	}

	switch {
	case s.lookup("GITHUB_API_URL") != "":
		s.apiURL = strings.TrimRight(s.lookup("GITHUB_API_URL"), "/")
	case s.host == defaultHost:
		s.apiURL = "https://api.github.com"
	case strings.HasSuffix(s.host, ".ghe.com"):
		s.apiURL = "https://api." + s.host
	default:
		s.apiURL = s.server + "/api/v3"
	}

	if err := s.checkLogin(); err != nil {
		return err
	}

	return s.resolveDataDir()
}

// resolveDataDir finds the directory of the App record and key files, as
// an absolute path, so it doesn't depend on the working directory.
func (s *appSession) resolveDataDir() error {
	// The paths are joined as text, not with filepath.Join, which would
	// drop a ".." before physicalPath resolves the symlink before it.
	sep := string(filepath.Separator)

	fromEnv := s.lookup("CHECKMUXER_DATA_DIR")

	lookup := func(name string) (string, bool) { return s.lookup(name), true }
	// With neither, the error below names every way to say where.
	xdg, set, err := ghapp.XDGDir(lookup, "XDG_DATA_HOME", ".local"+sep+"share")
	if err == nil && set && fromEnv == "" {
		fromEnv = xdg + sep + "checkmuxer"
	}

	home := s.lookup("HOME")

	var def string
	if home != "" {
		def = home + sep + ".local" + sep + "share" + sep + "checkmuxer"
	}

	dir := cmp.Or(fromEnv, def)

	if given := s.flags.DataDir; given != nil {
		if *given == "" {
			return errors.New("--data-dir is empty")
		}

		dir = *given
	}

	if dir == "" {
		return errors.New("none of --data-dir, CHECKMUXER_DATA_DIR, XDG_DATA_HOME and HOME is set")
	}

	abs, err := physicalPath(dir)
	if err != nil {
		return fmt.Errorf("the data directory %s: %w", dir, err)
	}

	s.dataDir = abs
	// Suggested commands leave --data-dir out only when they would find
	// the same directory without it, from any directory.
	s.dataDirArg = fromEnv != "" || !filepath.IsAbs(home)
	if !s.dataDirArg {
		// A default that can't be resolved isn't the directory in use.
		// Nor is one that goes through a symlink, which can lead
		// somewhere else when followed from another directory, as
		// /proc/self/cwd does.
		// Nor one with a "..", which cleaning away can hide the symlink
		// before.
		physDef, err := physicalPath(def)
		s.dataDirArg = err != nil || abs != physDef || physDef != filepath.Clean(def) ||
			slices.Contains(strings.Split(def, sep), "..")
	}

	return nil
}

// procMagicLink is a link of /proc that names a directory of a process by
// where it is now, such as /proc/self/cwd, not by a path that holds.
var procMagicLink = regexp.MustCompile(`^/proc/(self|thread-self|[0-9]+)(/task/[0-9]+)?/(cwd|root|exe|fd(/[0-9]+)?)$`)

// leadsToProcLink is the link of /proc that path is, or that a chain of
// symlinks from it, of any hop, leads to.
func leadsToProcLink(path string) (string, bool) {
	for range 40 {
		if procMagicLink.MatchString(path) {
			return path, true
		}

		if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
			return "", false
		}

		target, err := os.Readlink(path)
		if err != nil {
			return "", false
		}

		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}

		path = filepath.Clean(target)
	}

	return "", false
}

// physicalPath is dir as the system finds it, as an absolute path with
// its symlinks resolved: a relative one is taken from the working
// directory, and each ".." from the directory the part before it resolves
// to, rather than by dropping that part, which under a symlink names
// another parent. The parts that don't exist yet are kept as they are.
func physicalPath(dir string) (string, error) {
	// Parts resolved one at a time each get the system's limits on symlinks
	// and on length to themselves, so the system is asked about the whole
	// path, as given, as well.
	if _, err := os.Stat(dir); errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENAMETOOLONG) {
		return "", err
	}

	if !filepath.IsAbs(dir) {
		// The system's directory, not os.Getwd's, which takes $PWD when it
		// names the same directory, through a bind mount perhaps, whose
		// parent is another.
		wd, err := syscall.Getwd()
		if err != nil {
			return "", err
		}

		dir = wd + string(filepath.Separator) + dir
	}

	resolved := string(filepath.Separator)
	exists := true

	for part := range strings.SplitSeq(dir, string(filepath.Separator)) {
		switch part {
		case "", ".":
			continue
		case "..":
			// The system follows ".." only out of a directory that is there.
			if !exists {
				return "", fmt.Errorf("%s doesn't exist, so %s can't be followed out of it", resolved, part)
			}

			// And only one the system lets through.
			if _, err := os.Stat(resolved + string(filepath.Separator) + part); err != nil {
				return "", err
			}

			resolved = filepath.Dir(resolved)

			continue
		}

		resolved = filepath.Join(resolved, part)

		if !exists {
			continue
		}

		_, err := os.Lstat(resolved)
		if errors.Is(err, os.ErrNotExist) {
			exists = false

			continue
		}

		if err != nil {
			return "", err
		}

		if link, ok := leadsToProcLink(resolved); ok {
			return "", fmt.Errorf("%s leads to %s, a link of /proc that leads elsewhere when followed from another process or mount", resolved, link)
		}

		r, err := filepath.EvalSymlinks(resolved)
		if err != nil {
			return "", err
		}

		// The system goes through nothing but a directory, so a ".." after
		// a file names no directory at all. It is asked about the path
		// as it is, since r can name what a symlink doesn't lead to.
		if info, err := os.Stat(resolved); err != nil {
			return "", err
		} else if !info.IsDir() {
			return "", fmt.Errorf("%s isn't a directory", r)
		}

		resolved = r
	}

	return resolved, nil
}

const ghAuthSuccess = "success"

type ghAuthStatus struct {
	Hosts map[string][]struct {
		State  string `json:"state"`
		Active bool   `json:"active"`
		Login  string `json:"login"`
		Scopes string `json:"scopes"`
	} `json:"hosts"`
}

// ghDefaultHost is the host gh uses without GH_HOST: github.com, unless gh
// is logged in to one other host alone.
func (s *appSession) ghDefaultHost() string {
	var st ghAuthStatus

	out, err := s.gh.read(s.ctx, gh("auth", "status", "--json", "hosts"))
	if err != nil || json.Unmarshal(out, &st) != nil || len(st.Hosts) != 1 {
		return defaultHost
	}

	for h := range st.Hosts {
		return h
	}

	return defaultHost
}

func (s *appSession) checkLogin() error {
	var st ghAuthStatus

	out, err := s.gh.read(s.ctx, gh("auth", "status", "--json", "hosts", "--hostname", s.host))
	if err != nil {
		return err
	}

	if err := json.Unmarshal(out, &st); err != nil {
		return fmt.Errorf("gh auth status: reading the answer: %w", err)
	}

	for _, acct := range st.Hosts[s.host] {
		if acct.Active && acct.State == ghAuthSuccess {
			s.login = acct.Login

			for sc := range strings.SplitSeq(acct.Scopes, ",") {
				if sc = strings.TrimSpace(sc); sc != "" {
					s.scopes = append(s.scopes, sc)
				}
			}

			return nil
		}
	}

	return fmt.Errorf("gh isn't logged in to %s; run: gh auth login --hostname %s", s.host, s.host)
}

// requireAdminOrg stops when gh's token lacks admin:org, as far as its
// scopes say; a token without scopes, such as a fine-grained one, is left
// to GitHub to refuse.
func (s *appSession) requireAdminOrg(why string) error {
	if len(s.scopes) == 0 || slices.Contains(s.scopes, "admin:org") {
		return nil
	}

	return s.adminOrgError(why)
}

func (s *appSession) adminOrgError(why string) error {
	return fmt.Errorf("%s needs the admin:org scope on gh's token; run: gh auth refresh --hostname %s -s admin:org", why, s.host)
}

// orgCallError turns a refusal for want of admin:org into the command that
// fixes it.
func (s *appSession) orgCallError(err error, why string) error {
	if needsAdminOrg(err) {
		return s.adminOrgError(why)
	}

	return err
}

// currentRepo is the working directory's repository, as gh finds it, and
// its host. With several GitHub remotes and no default it stops, as R8
// says.
func (s *appSession) currentRepo() (string, string, error) {
	if s.flags.Hostname != "" {
		s.gh.host = string(s.flags.Hostname)
	}

	out, err := s.gh.read(s.ctx, gh("repo", "view", "--json", "nameWithOwner,url"))
	if err != nil {
		return "", "", fmt.Errorf("finding the working directory's repository: %w", err)
	}

	var view struct {
		NameWithOwner string `json:"nameWithOwner"`
		URL           string `json:"url"`
	}

	if err := json.Unmarshal(out, &view); err != nil || view.NameWithOwner == "" {
		return "", "", fmt.Errorf("gh repo view: reading the answer: %s", out)
	}

	u, err := url.Parse(view.URL)
	if err != nil {
		return "", "", fmt.Errorf("gh repo view: reading the URL %q: %w", view.URL, err)
	}

	if s.lookup("GH_REPO") == "" {
		def, err := s.gh.read(s.ctx, gh("repo", "set-default", "--view"))
		if err != nil {
			return "", "", fmt.Errorf("finding the working directory's default repository: %w", err)
		}

		if strings.TrimSpace(string(def)) == "" {
			if remotes := s.githubRemotes(u.Host); len(remotes) > 1 {
				return "", "", fmt.Errorf("the working directory's repository has %d remotes on %s (%s) and no default; "+
					"pick one with gh repo set-default, or give --repo OWNER/NAME", len(remotes), u.Host, strings.Join(remotes, ", "))
			}
		}
	}

	fmt.Fprintf(s.env.Stdout, "Using the working directory's repository, %s.\n", s.bold(view.NameWithOwner))

	return view.NameWithOwner, strings.ToLower(u.Host), nil
}

// githubRemotes lists the git remotes whose URLs are on host.
func (s *appSession) githubRemotes(host string) []string {
	cmd := exec.CommandContext(s.ctx, "git", "remote", "-v")
	cmd.Env = s.env.environ()

	out, err := cmd.Output()
	if err != nil {
		return nil
	}

	var names []string

	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) >= 2 && strings.EqualFold(remoteHost(f[1]), host) && !slices.Contains(names, f[0]) {
			names = append(names, f[0])
		}
	}

	return names
}

// remoteHost is the host of a git remote URL, as https://HOST/..., ssh://
// or scp-like git@HOST:....
func remoteHost(remote string) string {
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		return u.Hostname()
	}

	if at := strings.Index(remote, "@"); at >= 0 {
		remote = remote[at+1:]
	}

	if host, _, ok := strings.Cut(remote, ":"); ok {
		return host
	}

	return ""
}

// appRecord is the App record a command works from: read under its lock
// with --apply, so what the command decides from it holds until it saves it,
// and a snapshot in a dry run, which is never saved. Only openRecord and
// lockRecord make one.
type appRecord struct {
	Path   string
	Record *ghapp.Record
	locked *ghapp.LockedRecord
}

// Close releases the lock, if the record has it.
func (r *appRecord) Close() error {
	if r.locked == nil {
		return nil
	}

	return r.locked.Close()
}

// lockRecord takes the App record's lock for a command that writes it,
// saying so while another command holds it. It makes the record's directory
// and lock file, so not after a rate limit.
func (s *appSession) lockRecord() (*appRecord, error) {
	if err := s.limits.Err(); err != nil {
		return nil, err
	}

	locked, err := ghapp.LockRecord(s.ctx, ghapp.RecordPath(s.dataDir), func() {
		s.warnf("another checkmuxer command has the App record open; waiting for it")
	})
	if err != nil {
		return nil, err
	}

	return &appRecord{Path: locked.Path, Record: &locked.Record, locked: locked}, nil
}

// openRecord opens the App record before the command decides anything from
// it: locked with --apply, since the command writes it then, and read only
// otherwise.
func (s *appSession) openRecord() (*appRecord, error) {
	if s.apply {
		return s.lockRecord()
	}

	snap, err := ghapp.ReadRecord(ghapp.RecordPath(s.dataDir))
	if err != nil {
		return nil, err
	}

	return &appRecord{Path: snap.Path, Record: &snap.Record}, nil
}

// saveRecord saves the record with --apply, which openRecord locked, unless a
// rate limit stopped the session, which leaves the record as it was.
func (s *appSession) saveRecord(rec *appRecord) error {
	if err := s.limits.Err(); err != nil {
		return err
	}

	return s.writeRecord(rec)
}

// rereadRecord puts in rec what the record holds on disk, under the lock rec
// already has, dropping what the command decided since reading it.
func (s *appSession) rereadRecord(rec *appRecord) error {
	snap, err := ghapp.ReadRecord(rec.Path)
	if err != nil {
		return err
	}

	*rec.Record = snap.Record

	return nil
}

// saveRecordOfChanges saves the record with --apply even after a rate limit,
// for a record that holds only what the changes that went through made it
// hold, such as an app GitHub registered and its key, and nothing a read
// decided.
func (s *appSession) saveRecordOfChanges(rec *appRecord) error {
	return s.writeRecord(rec)
}

func (s *appSession) writeRecord(rec *appRecord) error {
	if !s.apply {
		return nil
	}

	if rec.locked == nil {
		return errors.New("saving the App record without its lock")
	}

	return rec.locked.Save()
}

// client is the GitHub client for the calls made with gh's token, made once
// the host is known, with the `github app` commands' policy: each call is
// made once, and a rate limit stops the session.
func (s *appSession) client() (*gogh.Client, error) {
	if s.ghClient != nil {
		return s.ghClient, nil
	}

	client, err := s.clientWith(&ghToken{gh: s.gh, host: s.host}, "", true)
	if err != nil {
		return nil, err
	}

	s.ghClient = client

	return client, nil
}

// clientWith is a GitHub client for the calls made with auth, with the
// session's policy, each call traced with --verbose followed by as, and
// with bodies its answer. Calls signed as the app, or as an installation,
// are traced without their answers, which can hold an installation token.
func (s *appSession) clientWith(auth github.TokenSource, as string, bodies bool) (*gogh.Client, error) {
	if s.host == "" || s.apiURL == "" {
		return nil, errors.New("calling GitHub before the host is known")
	}

	opts := github.Options{APIURL: s.apiURL, Auth: auth, Stop: s.limits}
	if s.flags.Verbose {
		opts.Trace = func(call string, status int, body []byte) {
			s.trace(fmt.Sprintf("%s%s: %d", call, as, status))

			if b := strings.TrimSpace(string(body)); bodies && b != "" {
				s.trace("  " + strings.ReplaceAll(b, "\n", "\n  "))
			}
		}
	}

	return github.NewClient(opts)
}

// callError is err from a call to GitHub, with the rate limit that stopped
// the session in place of the cancellation it caused.
func (s *appSession) callError(err error) error { return github.CallError(s.ctx, err) }
