//go:build rulecases

package cases

import (
	"context"
	"errors"
	"fmt"
	"github.com/aucampia/checkmuxer/internal/signals"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/alecthomas/kong"
	gogh "github.com/google/go-github/v94/github"
	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
)

func keyPathCompare(a, b ghapp.KeyPath, s string) {
	_ = a == b                             // want `compare key paths with SameFile`
	_ = a != b                             // want `compare key paths with SameFile`
	_ = a == ghapp.KeyPath("keys/app.pem") // want `compare key paths with SameFile`
	_ = "keys/app.pem" != b                // want `compare key paths with SameFile`
	_ = a == "" || "" != b
	_ = string(a) == s // want `compare key paths with SameFile`
	_ = s != string(b) // want `compare key paths with SameFile`
	_ = string(a) == ""
	_ = slices.Contains([]ghapp.KeyPath{b}, a) // want `compare key paths with SameFile`
	_ = slices.Index([]ghapp.KeyPath{b}, a)    // want `compare key paths with SameFile`
	_ = slices.Contains([]string{s}, s)
	_ = a.SameFile(b)

	switch a { // want `compare key paths with SameFile`
	case b:
	}

	_ = map[ghapp.KeyPath]bool{a: true, b: false} // want `key paths as map keys are compared by spelling`
	_ = make(map[ghapp.KeyPath]bool, 1)           // want `key paths as map keys are compared by spelling`
	_ = map[string]bool{s: true}
	kept := map[ghapp.KeyPath]bool{} // want `key paths as map keys are compared by spelling`
	kept[a] = true                   // want `key paths as map keys are compared by spelling`
	_ = kept[b]                      // want `key paths as map keys are compared by spelling`
	_ = map[string]bool{}[s]
}

const truncate = os.O_WRONLY | os.O_CREATE | os.O_TRUNC

func overwriteInPlace(path string) {
	_ = os.WriteFile(path, nil, 0o600) // want `don't overwrite a file in place`
	_, _ = os.Create(path)             // want `don't overwrite a file in place`

	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_TRUNC, 0o600)
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|os.O_EXCL, 0o600) // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL, 0o600)
	_, _ = os.OpenFile(path, syscall.O_WRONLY|syscall.O_TRUNC|syscall.O_EXCL, 0o600) // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, os.O_RDWR|os.O_EXCL, 0o600)                             // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, truncate, 0o600)                                        // want `spell os.OpenFile's flags out at the call`
	_, _ = os.OpenFile(path, os.O_CREATE|truncate, 0o600)                            // want `spell os.OpenFile's flags out at the call`
	_, _ = os.OpenFile(path, os.O_RDONLY|0x200, 0)                                   // want `spell os.OpenFile's flags out at the call`
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_TRUNC, 0o600) // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)            // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, os.O_RDWR, 0o600)                          // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, os.O_RDONLY, 0)
	_ = os.Truncate(path, 0) // want `don't overwrite a file in place`

	if f, err := os.Open(path); err == nil {
		_ = f.Truncate(0) // want `don't overwrite a file in place`
	}
	_, _ = os.CreateTemp("", "x")
}

func errorText(err error, s string) {
	_ = strings.Contains(err.Error(), "404")                  // want `don't decide from an error's text`
	_ = strings.HasPrefix(err.Error(), "HTTP")                // want `don't decide from an error's text`
	_ = strings.HasSuffix(err.Error(), "limit")               // want `don't decide from an error's text`
	_ = strings.EqualFold(err.Error(), "eof")                 // want `don't decide from an error's text`
	_ = strings.Index(err.Error(), "limit")                   // want `don't decide from an error's text`
	_ = strings.Contains("a 404 b", err.Error())              // want `don't decide from an error's text`
	_ = err.Error() == "EOF"                                  // want `don't decide from an error's text`
	_ = "EOF" != err.Error()                                  // want `don't decide from an error's text`
	_ = regexp.MustCompile("40[34]").MatchString(err.Error()) // want `don't decide from an error's text`
	_, _ = regexp.MatchString("40[34]", err.Error())          // want `don't decide from an error's text`

	switch err.Error() { // want `don't decide from an error's text`
	case "EOF":
	}

	_ = strings.Contains(s, "404")
	_ = strings.TrimSpace(err.Error())
	_ = errors.Is(err, os.ErrNotExist)
}

func records() ([]string, []error) { return nil, nil }

func record() (string, error) { return "", nil }

func check() []error { return nil }

func pages() ([]string, int, []error) { return nil, 0, nil }

func (cases) records() ([]string, []error) { return nil, nil }

type cases struct{}

func droppedErrors(c cases) {
	r, _ := records()  // want `handle the \[\]error result`
	r, _ = records()   // want `handle the \[\]error result`
	r, _ = c.records() // want `handle the \[\]error result`
	_ = check()        // want `handle the \[\]error result`
	p, n, _ := pages() // want `handle the \[\]error result`
	p, n, _ = pages()  // want `handle the \[\]error result`
	check()            // want `handle the \[\]error result`
	records()          // want `handle the \[\]error result`
	c.records()        // want `handle the \[\]error result`
	pages()            // want `handle the \[\]error result`
	defer check()      // want `handle the \[\]error result`
	go records()       // want `handle the \[\]error result`
	record()
	r, errs := records()
	errs = check()
	p, n, errs = pages()
	_, _, _, _ = r, errs, p, n
	_, _ = record()
}

func uncancellableWait(ctx context.Context) {
	time.Sleep(time.Second)  // want `a wait can be cancelled`
	_ = exec.Command("true") // want `a wait can be cancelled`
	_ = exec.CommandContext(ctx, "true")
	_ = exec.CommandContext(context.Background(), "true") // want `pass exec.CommandContext the caller's context`
	_ = exec.CommandContext(context.TODO(), "true")       // want `pass exec.CommandContext the caller's context`

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
	}
}

type appSession struct{}

func (appSession) getAppAs(context.Context) (ghapp.AppInfo, error) { return ghapp.AppInfo{}, nil }

func appIdentity(ctx context.Context, s appSession, c *gogh.Client) (ghapp.AppInfo, error) {
	info, err := s.getAppAs(ctx) // want `take GET /app's answer as the app's only through acceptIdentity`
	_ = info
	info, _ = s.getAppAs(ctx) // want `take GET /app's answer as the app's only through acceptIdentity`
	_, err = s.getAppAs(ctx)
	_ = err

	if _, err := s.getAppAs(ctx); err != nil {
		return info, err
	}

	var got, _ = s.getAppAs(ctx) // want `take GET /app's answer as the app's only through acceptIdentity`
	_ = got

	var _, probe = s.getAppAs(ctx)
	_ = probe

	_, _ = ghapp.GetApp(ctx, c) // want `call GET /app through the session's getAppAs`

	return s.getAppAs(ctx) // want `take GET /app's answer as the app's only through acceptIdentity`
}

func getAppReadsItsAnswer(ctx context.Context, c *gogh.Client) {
	_, _, _ = c.Apps.Get(ctx, "")       // want `call GET /app with ghapp.GetApp`
	_, _, _ = c.Apps.Get(ctx, "an-app") // want `call GET /app with ghapp.GetApp`
	_, _, _ = c.Apps.GetInstallation(ctx, 1)
}

func isRateLimit(err error) bool { return err != nil }

func rateLimitIsTheSessions(err error) {
	var rl *github.RateLimitError
	_ = errors.As(err, &rl)                           // want `a rate limit is the session's`
	_, _ = errors.AsType[*github.RateLimitError](err) // want `a rate limit is the session's`
	_, _ = err.(*github.RateLimitError)               // want `a rate limit is the session's`
	_ = isRateLimit(err)                              // want `a rate limit is the session's`

	var er *gogh.ErrorResponse
	_ = errors.As(err, &er)
	_, _ = errors.AsType[*gogh.ErrorResponse](err)
	_, _ = err.(*gogh.ErrorResponse)
	_ = github.Status(err)
	_ = errors.Is(err, ghapp.ErrAppGone)
}

type session struct{}

func (session) saveRecordOfChanges(*ghapp.LockedRecord) error { return nil }
func (session) saveRecord(*ghapp.LockedRecord) error          { return nil }
func (session) sayf(string, ...any)                           {}
func (session) warnf(string, ...any)                          {}
func (session) notice(string)                                 {}
func (session) warning(string)                                {}
func (session) change(string, func() error) error             { return nil }
func (session) waitEnter(string) error                        { return nil }

func saveAfterARateLimit(s session, rec *ghapp.LockedRecord) {
	_ = s.saveRecordOfChanges(rec) // want `only what changes made is saved after a rate limit`
	_ = s.saveRecord(rec)
}

func processAlive(pid int) {
	_ = syscall.Kill(pid, 0) == nil // want `kill\(pid, 0\) also finds a zombie`
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

func cutOffMessage(s session, name string) {
	_ = errors.New("give --force to")                       // want `the message stops mid-sentence`
	_ = fmt.Errorf("%s has a key; give --force to ", name)  // want `the message stops mid-sentence`
	_ = fmt.Errorf("%s has a key, "+"which shadows the", s) // want `the message stops mid-sentence`
	s.sayf("Would remove %s and", name)                     // want `the message stops mid-sentence`
	s.warnf("%s has a key or", name)                        // want `the message stops mid-sentence`
	_ = errors.New(`give --force to`)                       // want `the message stops mid-sentence`
	_ = errors.New("give --force to\n")                     // want `the message stops mid-sentence`
	_ = errors.New("%s has a key\nand")                     // want `the message stops mid-sentence`
	_ = fmt.Sprintf("%s has a key and", name)               // want `the message stops mid-sentence`
	fmt.Fprint(os.Stderr, "give --force to")                // want `the message stops mid-sentence`
	fmt.Fprintln(os.Stderr, "give --force to")              // want `the message stops mid-sentence`
	fmt.Fprintf(os.Stderr, "%s: give --force to\n", name)   // want `the message stops mid-sentence`
	s.notice("give --force to")                             // want `the message stops mid-sentence`
	s.warning("give --force to")                            // want `the message stops mid-sentence`
	_ = errors.New( /* want `the message stops mid-sentence` */ `give --force to
`)
	_ = errors.New("give --force to\t")     // want `the message stops mid-sentence`
	_ = fmt.Sprint("give --force to")       // want `the message stops mid-sentence`
	_ = fmt.Sprintln("give --force to")     // want `the message stops mid-sentence`
	_, _ = io.WriteString(os.Stderr, "and") // want `the message stops mid-sentence`
	_ = s.change("DELETE the key and", nil) // want `the message stops mid-sentence`
	_ = s.waitEnter("Press Enter for the")  // want `the message stops mid-sentence`
	_ = errors.New("unknown shell flag -a")
	_ = errors.New("no such file plan-a")
	_ = errors.New("give --force to write over it")
	_ = fmt.Errorf("there is nothing to give %s to", name)
	_ = errors.New("give --key-file or --key-source new")
}

func hangup(ctx context.Context, c chan os.Signal, interrupts []os.Signal) {
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)                // want `catch SIGHUP wherever Ctrl-C is caught`
	signal.Notify(c, syscall.SIGINT)                               // want `catch SIGHUP wherever Ctrl-C is caught`
	_, _ = signal.NotifyContext(ctx, os.Interrupt)                 // want `catch SIGHUP wherever Ctrl-C is caught`
	signal.Notify(c, unix.SIGINT)                                  // want `catch SIGHUP wherever Ctrl-C is caught`
	signal.Notify(c, syscall.SIGINT, syscall.SIGHUP)               // want `leave an ignored Ctrl-C or SIGHUP ignored`
	signal.Notify(c, syscall.SIGHUP)                               // want `leave an ignored Ctrl-C or SIGHUP ignored`
	_, _ = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGHUP) // want `leave an ignored Ctrl-C or SIGHUP ignored`
	signals.Notify(c, os.Interrupt)                                // want `catch SIGHUP wherever Ctrl-C is caught`
	signals.Notify(c, syscall.SIGINT, syscall.SIGHUP)
	signal.Notify(c, syscall.SIGTERM)
	signals.Notify(c, interrupts...)
}

func isNotFound(error) bool { return false }

func readNotFound(err error, status int) {
	_ = isNotFound(err)               // want `read a 404 through failed or readingOf`
	_ = status == http.StatusNotFound // want `read a 404 through failed or readingOf`
	_ = github.Status(err) != 404     // want `read a 404 through failed or readingOf`
	_ = http.StatusNotFound == status // want `read a 404 through failed or readingOf`
	switch github.Status(err) {       // want `read a 404 through failed or readingOf`
	case http.StatusNotFound:
	}
	switch { // want `read a 404 through failed or readingOf`
	case status == 0, status > 404:
	}
	_ = status == http.StatusConflict
	switch status {
	case http.StatusConflict:
	}
}

func identityByHand(vars map[string]string, app *ghapp.App, names []string) bool {
	a := vars["id"] == app.ClientID // want `compare identities with matchIdentity`
	b := app.Slug != vars["slug"]   // want `compare identities with matchIdentity`

	d := vars["app"] == idText(app.ID) // want `compare identities with matchIdentity`

	return a || b || d || names[0] == app.Slug || vars["slug"] == "x"
}

func idText(id int64) string { return strconv.FormatInt(id, 10) }

const varFingerprint = "CHECKMUXER_APP_KEY_FINGERPRINT"

// The whoHoldsIsAsked rule's cases.
func whoHolds(vars map[string]string, byHolder map[string]map[string]string, fp string) (bool, string) {
	held := vars[varFingerprint] == fp                       // want `ask holdersOf who holds a key`
	named := byHolder["a"]["CHECKMUXER_APP_KEY_FINGERPRINT"] // want `ask holdersOf who holds a key`
	delete(vars, varFingerprint)

	return held, named + vars["CHECKMUXER_APP_ID"]
}

type versionCases struct {
	Version kong.VersionFlag // want `kong.VersionFlag exits even for =false`
	Verbose bool
}

func bareErrnoReturned(path string) error {
	return syscall.Rmdir(path) // want `a bare errno doesn't say what failed`
}

func bareErrnoReturnedWithAValue() (string, error) {
	return syscall.Getwd() // want `a bare errno doesn't say what failed`
}

func bareErrnoButOne(pid int) error {
	if err := unix.Kill(pid, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) { // want `a bare errno doesn't say what failed`
		return err
	}

	return nil
}

func bareErrnoAfterAValue() (string, error) {
	wd, err := syscall.Getwd() // want `a bare errno doesn't say what failed`
	if err != nil {
		return "", err
	}

	return wd, nil
}

func bareErrnoInIf(fd int) error {
	if err := unix.Fsync(fd); err != nil { // want `a bare errno doesn't say what failed`
		return err
	}

	err := unix.Close(fd) // want `a bare errno doesn't say what failed`

	return err
}

func bareErrnoAssignedAndReturned(fd int) (err error) {
	err = unix.Close(fd) // want `a bare errno doesn't say what failed`

	return err
}

func bareErrnoAssigned(path string) (fd int, err error) {
	fd, err = unix.Open(path, unix.O_RDONLY, 0) // want `a bare errno doesn't say what failed`
	if err != nil {
		return 0, err
	}

	if err = unix.Fsync(fd); err != nil { // want `a bare errno doesn't say what failed`
		return 0, err
	}

	return fd, nil
}

func wrappedErrno(path string) (int, error) {
	if err := unix.Access(path, unix.R_OK); err != nil {
		return 0, &os.PathError{Op: "access", Path: path, Err: err}
	}

	fd, err := unix.Open(path, unix.O_RDONLY, 0)
	if err != nil {
		return 0, fmt.Errorf("opening %s: %w", path, err)
	}

	if err := unix.Fsync(fd); err != nil {
		err = fmt.Errorf("syncing %s: %w", path, err)

		return 0, err
	}

	if _, err := os.Stat(path); err != nil {
		return 0, err
	}

	return fd, nil
}

func noErrno() int {
	return syscall.Getpid()
}

func noErrnoAssigned() int {
	group := syscall.Getpgrp()

	return group
}

func errnoOnceNotInterrupted(fd int) error {
	for {
		err := unix.Flock(fd, unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
