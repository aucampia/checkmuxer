package cli

import (
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/config"
	"github.com/aucampia/checkmuxer/internal/values"
)

// jobFlags is embedded in each command that reports: what is the same for
// every check of a job.
type jobFlags struct {
	StateDir           string           `cmenv:"CHECKMUXER_STATE_DIR" nonempty:"" help:"The directory that keeps the job's state. Defaults to $RUNNER_TEMP/checkmuxer under GitHub Actions, else .cache/checkmuxer." name:"state-dir" placeholder:"DIR" type:"path"`
	Namespace          values.Namespace `cmenv:"CHECKMUXER_NAMESPACE" lenient:"" help:"Name every check NS/NAME, and keep its state apart from other namespaces'." placeholder:"NS"`
	NamespaceSeparator values.Separator `cmenv:"CHECKMUXER_NAMESPACE_SEPARATOR" lenient:"" untrimmed:"" help:"What goes between the namespace and the name, / by default." placeholder:"SEP"`
	// Pointers, so that an option given as false is told from none.
	Verbose *bool `cmenv:"CHECKMUXER_VERBOSE" lenient:"" help:"Say what isn't reported, and why, also where that is expected." negatable:"" short:"v"`
	Report  *bool `cmenv:"CHECKMUXER_REPORT" lenient:"" help:"Report, in a GitHub Actions job that can, which is the default; with --no-report, don't." negatable:""`
}

const defaultSeparator = "/"

// useJobFlags takes the job's settings from a command's options. Those given
// as options are passed on to what the command starts, as the variables.
func (e *Env) useJobFlags(f jobFlags) {
	e.passed = nil

	pass := func(option, variable, value string) {
		if e.used[option] == "" {
			e.passed = append(e.passed, [2]string{variable, value})
		}
	}

	if f.StateDir != "" {
		e.stateDir = f.StateDir
		pass("state-dir", "CHECKMUXER_STATE_DIR", f.StateDir)
	}

	e.separator = defaultSeparator

	if f.NamespaceSeparator.Given {
		if strings.TrimSpace(f.NamespaceSeparator.Value) != "" {
			e.separator = f.NamespaceSeparator.Value
		}

		pass("namespace-separator", "CHECKMUXER_NAMESPACE_SEPARATOR", f.NamespaceSeparator.Value)
	}

	e.namespace = f.Namespace.Trimmed()

	if f.Namespace.Given {
		pass("namespace", "CHECKMUXER_NAMESPACE", f.Namespace.Value)
	}

	if f.Verbose != nil {
		e.verbose = *f.Verbose
		pass("verbose", "CHECKMUXER_VERBOSE", strconv.FormatBool(*f.Verbose))
	}

	if f.Report != nil {
		e.report = f.Report
		pass("report", "CHECKMUXER_REPORT", strconv.FormatBool(*f.Report))
	}
}

// variable is the value of an environment variable, or "".
func (e *Env) variable(name string) string {
	if e.Lookup == nil {
		return ""
	}

	value, _ := e.Lookup(name)

	return value
}

// configure puts the job's settings from the options into cfg.
func (e *Env) configure(cfg *config.Config) {
	if e.stateDir != "" {
		cfg.StateDirOverride = e.stateDir
	}

	if e.report != nil {
		cfg.ReportOff = !*e.report
	}

	cfg.Namespace, cfg.Separator = e.namespace, e.separator
}

// quiet says whether to leave out what is only of interest where checkmuxer is
// expected to report.
func (e *Env) quiet(cfg config.Config) bool { return !cfg.ReportingExpected() && !e.verbose }

// sayUnreported says why the check label isn't reported. Where a report was
// expected, a command that warns does; any other only says so with --verbose.
func (e *Env) sayUnreported(cfg config.Config, log logger, label string, warns bool) {
	msg := label + ": not reported: " + strings.Join(cfg.NotReporting(), "; ")

	switch {
	case warns && cfg.ReportingExpected():
		log.warning(msg)
	case e.verbose:
		log.notice(msg)
	}
}

// checkVariables are those that set up one check, so what run starts, and the
// rest of a script after begin --eval, don't take them for their own.
var checkVariables = []string{
	"CHECKMUXER_NAME",
	"CHECKMUXER_FINDINGS_FORMAT",
	"CHECKMUXER_FINDINGS_FILE",
	"CHECKMUXER_CODE_SCANNING",
}

// CheckVariables returns the names of the environment variables that set up
// one check.
func CheckVariables() []string {
	return slices.Clone(checkVariables)
}

// childEnviron is the environment for a command run starts.
func (e *Env) childEnviron() []string {
	base := e.environ()
	if base == nil {
		base = os.Environ()
	}

	env := slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(checkVariables, name)
	})

	for _, kv := range e.passed {
		env = append(env, kv[0]+"="+kv[1])
	}

	return env
}
