//go:build ruleguard

// Package gorules holds checkmuxer's ruleguard rules, which golangci-lint's
// gocritic runs; see https://go-ruleguard.github.io/by-example/.
//
// A rule sees one expression, statement or fixed run of statements, so a
// value passed through a variable of another type, such as a key path turned
// into a string first, escapes it.
package gorules

import (
	"strings"

	"github.com/quasilyte/go-ruleguard/dsl"
)

// keyPathCompare refuses comparing key paths by their spelling: two
// spellings, such as a/./b or a symbolic link, can name one file. Only a
// comparison with "", for a path that isn't set, is let be.
func keyPathCompare(m dsl.Matcher) {
	m.Import("github.com/aucampia/checkmuxer/internal/ghapp")

	m.Match(`$a == $b`, `$a != $b`).
		Where(m["a"].Type.Is("ghapp.KeyPath") && m["b"].Type.Is("ghapp.KeyPath") &&
			m["a"].Text != `""` && m["b"].Text != `""`).
		Report(`compare key paths with SameFile: two spellings can name one file`)

	m.Match(`string($a) == $b`, `string($a) != $b`, `$b == string($a)`, `$b != string($a)`).
		Where(m["a"].Type.Is("ghapp.KeyPath") && m["b"].Text != `""`).
		Report(`compare key paths with SameFile: two spellings can name one file`)

	m.Match(`switch $a { $*_ }`).
		Where(m["a"].Type.Is("ghapp.KeyPath")).
		Report(`compare key paths with SameFile: two spellings can name one file`)

	m.Match(`$m[$a]`).
		Where(m["a"].Type.Is("ghapp.KeyPath") && m["m"].Type.Is("map[ghapp.KeyPath]$_")).
		Report(`key paths as map keys are compared by spelling: two spellings can name one file`)

	m.Match(`$_{$*_}`, `make($_, $*_)`).
		Where(m["$$"].Type.Is("map[ghapp.KeyPath]$_")).
		Report(`key paths as map keys are compared by spelling: two spellings can name one file`)

	m.Match(`slices.Contains($_, $a)`, `slices.Index($_, $a)`).
		Where(m["a"].Type.Is("ghapp.KeyPath")).
		Report(`compare key paths with SameFile: two spellings can name one file`)
}

// overwriteInPlace refuses writing over a file in place, which a failure
// leaves half written and which writes over what may not be the command's
// own: a file is made with O_EXCL, appended to, or replaced whole.
func overwriteInPlace(m dsl.Matcher) {
	m.Match(`os.WriteFile($*_)`, `os.Create($*_)`, `os.Truncate($*_)`).
		Report(`don't overwrite a file in place: make it with O_EXCL, or replace it whole with atomicfile.WriteFile`)

	m.Match(`$f.Truncate($_)`).
		Where(m["f"].Type.Is("*os.File")).
		Report(`don't overwrite a file in place: make it with O_EXCL, or replace it whole with atomicfile.WriteFile`)

	// Truncating, or writing from the start of a file that is there. O_EXCL
	// makes the open fail on a file that is there only with O_CREATE, which
	// syscall and unix spell O_CREAT.
	m.Match(`os.OpenFile($_, $flags, $_)`).
		Where(!(m["flags"].Text.Matches(`\bO_EXCL\b`) && m["flags"].Text.Matches(`\bO_CREATE?\b`)) &&
			(m["flags"].Text.Matches(`\bO_TRUNC\b`) ||
				m["flags"].Text.Matches(`\b(O_WRONLY|O_RDWR)\b`) && !m["flags"].Text.Matches(`\bO_APPEND\b`))).
		Report(`don't overwrite a file in place: make it with O_EXCL, append to it, or replace it whole with atomicfile.WriteFile`)

	// The rule above reads the flags' spelling, which a name for them, or for
	// any of them, hides: every operand is a flag of os, syscall or unix.
	m.Match(`os.OpenFile($_, $flags, $_)`).
		Where(!m["flags"].Text.Matches(`^((os|syscall|unix)\.O_[A-Z]+)(\s*\|\s*(os|syscall|unix)\.O_[A-Z]+)*$`)).
		Report(`spell os.OpenFile's flags out at the call, so whether it overwrites can be seen`)
}

// errorText refuses deciding anything from an error's text, which changes
// between versions and callers; use errors.Is or errors.As.
func errorText(m dsl.Matcher) {
	m.Match(`strings.$f($e.Error(), $*_)`, `strings.$f($_, $e.Error())`).
		Where(m["e"].Type.Implements("error") &&
			m["f"].Text.Matches(`^(Contains|ContainsAny|ContainsFunc|ContainsRune|Count|Cut|CutPrefix|CutSuffix|EqualFold|HasPrefix|HasSuffix|Index|IndexAny|IndexByte|IndexFunc|IndexRune|LastIndex|LastIndexAny|LastIndexByte|LastIndexFunc|Compare)$`)).
		Report(`don't decide from an error's text: use errors.Is or errors.As`)

	m.Match(`$e.Error() == $_`, `$e.Error() != $_`, `$_ == $e.Error()`, `$_ != $e.Error()`).
		Where(m["e"].Type.Implements("error")).
		Report(`don't decide from an error's text: use errors.Is or errors.As`)

	m.Match(`switch $e.Error() { $*_ }`).
		Where(m["e"].Type.Implements("error")).
		Report(`don't decide from an error's text: use errors.Is or errors.As`)

	m.Match(`$re.MatchString($e.Error())`, `regexp.MatchString($_, $e.Error())`).
		Where(m["e"].Type.Implements("error")).
		Report(`don't decide from an error's text: use errors.Is or errors.As`)
}

// droppedErrors refuses a list of errors left unread, which errcheck's
// check-blank doesn't see.
func droppedErrors(m dsl.Matcher) {
	m.Match(`_ = $f($*_)`).
		Where(m["f"].Type.Is(`func($*_) []error`)).
		Report(`handle the []error result`)

	m.Match(`$f($*_)`).
		Where(m["f"].Type.Is(`func($*_) []error`) && m["$$"].Node.Parent().Is(`ExprStmt`)).
		Report(`handle the []error result`)

	m.Match(`$_, _ := $f($*_)`, `$_, _ = $f($*_)`).
		Where(m["f"].Type.Is(`func($*_) ($_, []error)`)).
		Report(`handle the []error result`)

	m.Match(`$f($*_)`).
		Where(m["f"].Type.Is(`func($*_) ($_, []error)`) && m["$$"].Node.Parent().Is(`ExprStmt`)).
		Report(`handle the []error result`)

	m.Match(`$_, $_, _ := $f($*_)`, `$_, $_, _ = $f($*_)`).
		Where(m["f"].Type.Is(`func($*_) ($_, $_, []error)`)).
		Report(`handle the []error result`)

	m.Match(`$f($*_)`).
		Where(m["f"].Type.Is(`func($*_) ($_, $_, []error)`) && m["$$"].Node.Parent().Is(`ExprStmt`)).
		Report(`handle the []error result`)

	m.Match(`go $f($*_)`, `defer $f($*_)`).
		Where(m["f"].Type.Is(`func($*_) []error`) || m["f"].Type.Is(`func($*_) ($_, []error)`) ||
			m["f"].Type.Is(`func($*_) ($_, $_, []error)`)).
		Report(`handle the []error result`)
}

// uncancellableWait refuses waits that no context can stop: time.Sleep,
// exec.Command, and exec.CommandContext with a context nothing cancels.
func uncancellableWait(m dsl.Matcher) {
	m.Match(`time.Sleep($_)`).
		Report(`a wait can be cancelled: select on time.After and the context's Done`)

	m.Match(`exec.Command($*_)`).
		Report(`a wait can be cancelled: use exec.CommandContext`)

	m.Match(`exec.CommandContext(context.Background(), $*_)`, `exec.CommandContext(context.TODO(), $*_)`).
		Report(`a wait can be cancelled: pass exec.CommandContext the caller's context`)
}

// appIdentity refuses taking GET /app's answer as the app's anywhere but in
// acceptIdentity, which checks it against what is known and the owner, as
// B10 says. Calling it only to see whether a key still works is let be.
// ghapp.GetApp is called only by the session's getAppAs, in app_api.go,
// whose answer goes on to acceptIdentity, in app_identity.go.
func appIdentity(m dsl.Matcher) {
	m.Match(`$info, $_ := $s.getAppAs($*_)`, `$info, $_ = $s.getAppAs($*_)`, `var $info, $_ = $s.getAppAs($*_)`).
		Where(m["info"].Text != "_" && !m.File().Name.Matches(`^app_identity\.go$`)).
		Report(`take GET /app's answer as the app's only through acceptIdentity, in app_identity.go`)

	m.Match(`$s.getAppAs($*_)`).
		Where(!m["$$"].Node.Parent().Is(`AssignStmt`) && !m["$$"].Node.Parent().Is(`ValueSpec`) && !m.File().Name.Matches(`^app_identity\.go$`)).
		Report(`take GET /app's answer as the app's only through acceptIdentity, in app_identity.go`)

	m.Match(`ghapp.GetApp($*_)`).
		Where(!(m.File().PkgPath.Matches(`/internal/cli$`) && m.File().Name.Matches(`^app_api\.go$`))).
		Report(`call GET /app through the session's getAppAs, whose answer goes to acceptIdentity`)
}

// isGitHubClient matches go-github's *Client of any major version. Type.Is
// compares whole import paths, so one naming a major version stops matching,
// with no error, once the code moves to the next.
func isGitHubClient(ctx *dsl.VarFilterContext) bool {
	t := ctx.Type.String()

	return strings.HasPrefix(t, "*github.com/google/go-github/") && strings.HasSuffix(t, "/github.Client")
}

// getAppReadsItsAnswer refuses GET /app other than through ghapp.GetApp,
// which reads GitHub's 401 as a key it refuses and its 404 as an app that
// is gone, so no caller takes either for another failure.
func getAppReadsItsAnswer(m dsl.Matcher) {
	m.Match(`$c.Apps.Get($*_)`).
		Where(m["c"].Filter(isGitHubClient) && !m.File().PkgPath.Matches(`/internal/ghapp$`)).
		Report(`call GET /app with ghapp.GetApp, which reads its 401 and 404`)
}

// rateLimitIsTheSessions refuses reading a rate limit out of an error
// outside the github app session and the client that reports one to it: the
// session keeps the first, refuses every call and change after it and
// returns it, so a call site that stops on one only repeats the session, and
// one that goes on, as the call sites PR #11 fixed did, can't.
func rateLimitIsTheSessions(m dsl.Matcher) {
	m.Import("github.com/aucampia/checkmuxer/internal/github")

	m.Match(`errors.As($_, $p)`).
		Where(m["p"].Type.Is(`**github.RateLimitError`) &&
			!(m.File().PkgPath.Matches(`/internal/cli$`) && m.File().Name.Matches(`^app_(session|gh)\.go$`)) &&
			!m.File().PkgPath.Matches(`/internal/github$`)).
		Report(`a rate limit is the session's: it stops every later call and change, so leave the error to it`)

	m.Match(`errors.AsType[$t]($_)`).
		Where(m["t"].Text.Matches(`^\*(github\.)?RateLimitError$`) &&
			!(m.File().PkgPath.Matches(`/internal/cli$`) && m.File().Name.Matches(`^app_(session|gh)\.go$`)) &&
			!m.File().PkgPath.Matches(`/internal/github$`)).
		Report(`a rate limit is the session's: it stops every later call and change, so leave the error to it`)

	m.Match(`$_.($t)`).
		Where(m["t"].Type.Is(`*github.RateLimitError`) &&
			!(m.File().PkgPath.Matches(`/internal/cli$`) && m.File().Name.Matches(`^app_(session|gh)\.go$`)) &&
			!m.File().PkgPath.Matches(`/internal/github$`)).
		Report(`a rate limit is the session's: it stops every later call and change, so leave the error to it`)

	m.Match(`isRateLimit($*_)`, `asRateLimit($*_)`).
		Report(`a rate limit is the session's: it stops every later call and change, so leave the error to it`)

	// The one save after a rate limit is create and setup's, of the app
	// GitHub registered; anywhere else, what it saves may come from a read.
	m.Match(`$s.saveRecordOfChanges($*_)`).
		Where(!(m.File().PkgPath.Matches(`/internal/cli$`) && m.File().Name.Matches(`^app_(create|plan)\.go$`))).
		Report(`only what changes made is saved after a rate limit: use saveRecord`)
}

// notThereIsPresences refuses reading a 404 outside the reads that turn one
// into present, absent or unknown: failed, in app_presence.go, and ghapp's
// reads signed as the app. Anywhere else, "couldn't tell" comes to be taken
// for "no".
func notThereIsPresences(m dsl.Matcher) {
	const msg = `read a 404 through failed or readingOf, which tell absent from unknown`

	m.Match(`isNotFound($*_)`).Report(msg)

	m.Match(`$x == http.StatusNotFound`, `$x != http.StatusNotFound`, `http.StatusNotFound == $x`, `http.StatusNotFound != $x`,
		`$x == 404`, `$x != 404`, `isStatus($_, http.StatusNotFound)`, `isStatus($_, 404)`).
		Where(!(m.File().PkgPath.Matches(`/internal/cli$`) && m.File().Name.Matches(`^app_presence\.go$`) ||
			m.File().PkgPath.Matches(`/internal/ghapp$`) && m.File().Name.Matches(`^client\.go$`) ||
			// The fake answers 404s, and the tests expect them.
			m.File().PkgPath.Matches(`/internal/githubfake$`) || m.File().Name.Matches(`_test\.go$`))).
		Report(msg)

	m.Match(`switch $_ { $*_ }`, `switch { $*_ }`).
		Where(m["$$"].Text.Matches(`\bcase [^:\n]*\b(http\.StatusNotFound|404)\b`) &&
			!(m.File().PkgPath.Matches(`/internal/cli$`) && m.File().Name.Matches(`^app_presence\.go$`) ||
				m.File().PkgPath.Matches(`/internal/ghapp$`) && m.File().Name.Matches(`^client\.go$`) ||
				// The fake answers 404s, and the tests expect them.
				m.File().PkgPath.Matches(`/internal/githubfake$`) || m.File().Name.Matches(`_test\.go$`))).
		Report(msg)
}

// processAlive refuses telling whether a process runs from kill(pid, 0)
// alone, which also finds one that has exited but isn't reaped yet, as a
// collector is in a container whose init doesn't reap orphans: use
// state.ProcessRuns, which tells a zombie apart.
func processAlive(m dsl.Matcher) {
	m.Match(`unix.Kill($_, 0)`, `syscall.Kill($_, 0)`).
		Where(!(m.File().PkgPath.Matches(`/internal/state$`) && m.File().Name.Matches(`^process\.go$`))).
		Report(`kill(pid, 0) also finds a zombie: use state.ProcessRuns`)
}

// cutOffMessage refuses a message that stops mid-sentence, at an article, a
// conjunction or a flag's "to", as "give --force to" did. A trailing
// preposition alone is let be: "nothing to give a new key to" ends in one. A
// flag before "to" is refused even where it would be a sentence.
func cutOffMessage(m dsl.Matcher) {
	m.Match(`errors.New($s)`, `fmt.Errorf($s, $*_)`, `fmt.Sprintf($s, $*_)`,
		`fmt.Sprint($s)`, `fmt.Sprintln($s)`, `io.WriteString($_, $s)`,
		`fmt.Fprint($_, $s)`, `fmt.Fprintln($_, $s)`, `fmt.Fprintf($_, $s, $*_)`,
		`$_.sayf($s, $*_)`, `$_.warnf($s, $*_)`, `$_.notice($s)`, `$_.warning($s)`,
		`$_.change($s, $_)`, `$_.waitEnter($s)`).
		Where(m["s"].Text.Matches("(([\\s\"`]|\\\\[nt])(a|an|the|and|or)|--[a-z-]+ to)(\\s|\\\\[nt])*[\"`]$")).
		Report(`the message stops mid-sentence: finish it`)
}

// hangup refuses naming Ctrl-C or SIGHUP to signal.Notify, which catches one
// that was ignored, as under nohup: internal/signals' Notify leaves it out. It
// also refuses catching Ctrl-C without SIGHUP, which a closed terminal sends
// and which would kill checkmuxer part way, losing such as a new app's key.
// The github app commands catch internal/cli's interrupts(), and with
// signals.Notify too: signal.Notify would catch those of them that are ignored.
func hangup(m dsl.Matcher) {
	m.Import("github.com/aucampia/checkmuxer/internal/signals")

	m.Match(`signal.Notify($_, $*sigs)`, `signal.NotifyContext($_, $*sigs)`, `signals.Notify($_, $*sigs)`).
		Where(m.File().Name.Matches(`^(app_.*|github)\.go$`) &&
			m["sigs"].Text.Matches(`\b(os\.Interrupt|(syscall|unix)\.SIG(INT|HUP))\b`)).
		Report(`a github app command catches interrupts()..., with internal/signals' Notify`)

	m.Match(`signal.Notify($_, $*sigs)`, `signal.NotifyContext($_, $*sigs)`).
		Where(m["sigs"].Text.Matches(`\binterrupts\b`)).
		Report(`leave an ignored Ctrl-C or SIGHUP ignored: catch interrupts() with internal/signals' Notify`)

	m.Match(`signal.Notify($_, $*sigs)`, `signal.NotifyContext($_, $*sigs)`, `signals.Notify($_, $*sigs)`).
		Where(m["sigs"].Text.Matches(`\b(os\.Interrupt|(syscall|unix)\.SIGINT)\b`) && !m["sigs"].Text.Matches(`\bSIGHUP\b`)).
		Report(`catch SIGHUP wherever Ctrl-C is caught: in a github app command, pass interrupts()...`)

	m.Match(`signal.Notify($_, $*sigs)`, `signal.NotifyContext($_, $*sigs)`).
		Where(m["sigs"].Text.Matches(`\b(os\.Interrupt|(syscall|unix)\.SIG(INT|HUP))\b`)).
		Report(`leave an ignored Ctrl-C or SIGHUP ignored: catch it with internal/signals' Notify`)
}

// identityByHand refuses comparing a variable with the app's id, client id
// or slug by hand: an app known only in part has "" for one, which a variable
// that isn't set equals.
func identityByHand(m dsl.Matcher) {
	m.Import("github.com/aucampia/checkmuxer/internal/ghapp")

	m.Match(`$m[$k] == $app.ClientID`, `$m[$k] != $app.ClientID`, `$app.ClientID == $m[$k]`, `$app.ClientID != $m[$k]`,
		`$m[$k] == $app.Slug`, `$m[$k] != $app.Slug`, `$app.Slug == $m[$k]`, `$app.Slug != $m[$k]`,
		`$m[$k] == idText($app.ID)`, `$m[$k] != idText($app.ID)`, `idText($app.ID) == $m[$k]`, `idText($app.ID) != $m[$k]`).
		Where(m["app"].Type.Is("*ghapp.App") && m["m"].Type.Is("map[string]string")).
		Report(`compare identities with matchIdentity: an unknown field equals an unset variable`)
}

// whoHoldsIsAsked refuses reading the fingerprint variable outside
// app_holders.go: who holds a key is holderScan.holdersOf's to say, which
// also counts a holder that has the secret but no variable, or that can't be
// read. Comparing the variable alone misses them. namedKey is the key one
// holder's variables name.
func whoHoldsIsAsked(m dsl.Matcher) {
	m.Match(`$_[$name]`).
		Where(m["name"].Text.Matches(`^(varFingerprint|"CHECKMUXER_APP_KEY_FINGERPRINT")$`) &&
			!(m.File().PkgPath.Matches(`/internal/cli$`) && m.File().Name.Matches(`^app_holders\.go$`)) &&
			!m.File().Name.Matches(`_test\.go$`)).
		Report(`ask holdersOf who holds a key, or namedKey what one holder's variables name, both in app_holders.go`)
}

// keyringWaits refuses calling the system keyring directly in a command: it
// takes no context, so an unlock prompt would block with no way to interrupt
// it. internal/cli's appSession.keyring and keyringGet wait for it.
func keyringWaits(m dsl.Matcher) {
	m.Import("github.com/aucampia/checkmuxer/internal/ghapp")

	m.Match(`ghapp.Keyring{}`, `var $_ ghapp.Keyring`, `new(ghapp.Keyring)`).
		Where(m.File().Name.Matches(`^(app_.*|github)\.go$`) && !m.File().Name.Matches(`^app_interrupt\.go$|_test\.go$`)).
		Report(`call the keyring through appSession.keyring or keyringGet, which a second interrupt ends`)
}

// versionFlag refuses kong's VersionFlag, which prints and exits wherever the
// flag is given, even as --version=false, so the command never runs while
// checkmuxer exits 0.
func versionFlag(m dsl.Matcher) {
	m.Import("github.com/alecthomas/kong")

	m.Match(`kong.VersionFlag`).
		Report(`kong.VersionFlag exits even for =false: use a flag type that acts only when true, as versionFlag does`)
}

// returnsError matches a call that returns an error, alone or after other
// values.
func returnsError(ctx *dsl.VarFilterContext) bool {
	t := ctx.Type.String()

	return t == "error" || strings.HasSuffix(t, " error)")
}

// bareErrno refuses returning a syscall or unix function's error as it is: an
// errno, unlike an error of package os, doesn't say what failed or on what. It
// sees only the plain shapes: a call returned directly, or whose error is
// assigned and then returned by name, at once or as all an if starting with
// a "!= nil", whatever it is of, and with no else, does. An if that starts
// with !errors.Is is let be, as lockfile.Flock's is, whose callers add the
// path. The Errno of a raw syscall.Syscall isn't seen.
func bareErrno(m dsl.Matcher) {
	const msg = `a bare errno doesn't say what failed: wrap it, such as with fmt.Errorf`

	m.Match(`return $*_, $call`).
		Where(m["call"].Text.Matches(`^(syscall|unix)\.[A-Z]\w*\(`) && m["call"].Filter(returnsError)).
		Report(msg)

	m.Match(`$*_, $err := $call; return $*_, $err`,
		`$*_, $err = $call; return $*_, $err`).
		Where(m["call"].Text.Matches(`^(syscall|unix)\.[A-Z]\w*\(`) && m["err"].Type.Is("error")).
		Report(msg)

	m.Match(`$*_, $err := $call; if $cond { return $*_, $err }`,
		`$*_, $err = $call; if $cond { return $*_, $err }`,
		`if $*_, $err := $call; $cond { return $*_, $err }`,
		`if $*_, $err = $call; $cond { return $*_, $err }`).
		Where(m["call"].Text.Matches(`^(syscall|unix)\.[A-Z]\w*\(`) && m["err"].Type.Is("error") &&
			m["cond"].Text.Matches(`^\w+ != nil( &&|$)`)).
		Report(msg)
}
