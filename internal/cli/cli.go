// Package cli is checkmuxer's command line.
package cli

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"

	"github.com/alecthomas/kong"

	"github.com/aucampia/checkmuxer/internal/colour"
	"github.com/aucampia/checkmuxer/internal/config"
)

const description = "Splits one monolithic CI job into fine-grained GitHub checks."

// Env is what a command gets from the process, so tests can give their own.
type Env struct {
	// Self is how checkmuxer was run, as InvokedAs says, for the commands
	// it suggests; empty means checkmuxer.
	Self   string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Lookup func(string) (string, bool)
	// Environ is the whole environment, for a command that hands it on.
	Environ func() []string
	// Die ends the process by a signal, for run to end as its command did.
	// When it is nil, or returns, the exit code is 128 plus the signal's.
	Die func(syscall.Signal)

	// used is the variable each option, by name, took its value from.
	used map[string]string
	// held is the value of each variable that yielded to another.
	held map[string]string
	// stateDir, namespace and separator are the job's settings from the
	// options, and passed the variables to pass on for those given as one.
	stateDir  string
	namespace string
	separator string
	passed    [][2]string
	// verbose and noReport are the job's, as the options give them.
	verbose  bool
	noReport *bool

	// Exec replaces the process with the command, for run to become it. When
	// it is nil, run stays, and starts the command.
	Exec func(path string, argv, environ []string) error

	// Out and Err paint text for stdout and stderr, once --color and the
	// environment have decided whether each gets colour.
	Out, Err colour.Painter
}

// option names the option, or the variable its value came from, for a
// refusal of the value.
func (e *Env) option(name string) string {
	if v := e.used[name]; v != "" {
		return v
	}

	return "--" + name
}

// from says, after a value that came from a variable, which one.
func (e *Env) from(name string) string {
	if v := e.used[name]; v != "" {
		return ", from " + v + ","
	}

	return ""
}

func (e *Env) environ() []string {
	if e.Environ == nil {
		return nil
	}

	return e.Environ()
}

// CLI is the command line.
type CLI struct {
	Color string `cmenv:"CHECKMUXER_COLOR" lenient:"" default:"auto" enum:"auto,always,never" help:"Colour the output: auto, on a terminal or under GitHub Actions unless NO_COLOR is set or FORCE_COLOR is; always; or never." placeholder:"auto|always|never"`

	Version versionFlag `help:"Print the version of checkmuxer and exit."`

	Run      RunCmd      `cmd:"" help:"Run a command as a check run."`
	Begin    BeginCmd    `cmd:"" help:"Open the check run NAME, for the commands until end NAME."`
	Tee      TeeCmd      `cmd:"" help:"Copy stdin to stdout and to the output of the open check run NAME."`
	End      EndCmd      `cmd:"" help:"Complete the check run NAME, once every begin NAME has its end."`
	Fifo     FifoCmd     `cmd:"" help:"Print the path of the FIFO for stdout or stderr of the check run NAME, from begin --fifo."`
	Findings FindingsCmd `cmd:"" help:"Report a SARIF or GitLab Code Quality document, in the open check run NAME or as a check run of its own."`
	Finalize FinalizeCmd `cmd:"" help:"At the end of the job, cancel the check runs it left open and write the step summary."`
	GitHub   GitHubCmd   `cmd:"" help:"Set checkmuxer up on GitHub, or try it against a fake GitHub API, outside CI."             name:"github"`

	Collect   CollectCmd   `cmd:"" hidden:""`
	EvalTraps EvalTrapsCmd `cmd:"" name:"eval-traps" hidden:""`

	resolver *resolver
}

// Validate implements kong's validation hook, for what spans the options of
// the command line: it runs before each command's own.
func (c *CLI) Validate(kctx *kong.Context) error { return c.resolver.check(kctx) }

// exitCodeError carries an exit code out of a command without a message.
type exitCodeError int

func (e exitCodeError) Error() string { return fmt.Sprintf("exit code %d", int(e)) }

// signalError carries out of a command the signal to end by.
type signalError syscall.Signal

func (e signalError) Error() string { return syscall.Signal(e).String() }

// Main runs checkmuxer with args and returns its exit code.
func Main(args []string, env Env) int {
	defer outlast(args)()

	var cli CLI

	exitCode := -1

	if env.Lookup != nil {
		env.Lookup = DeclaredLookup(env.Lookup)
	}

	cli.resolver = &resolver{lookup: env.Lookup}

	parser, err := newParser(&cli,
		kong.Resolvers(cli.resolver),
		kong.Writers(env.Stdout, env.Stderr),
		kong.Exit(func(code int) { exitCode = code }),
		kong.UsageOnError(),
		kong.Help(printHelp),
		kong.Bind(&env),
	)
	if err != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: %v\n", err)
		return 2
	}

	if namesAGroup(parser.Model.Node, args) {
		// A command that has subcommands shows its help, rather than an error.
		args = append(slices.Clone(args), "--help")
	}

	ctx, err := parser.Parse(args)
	if exitCode >= 0 {
		// --help, which kong has already printed.
		return exitCode
	}

	if err != nil {
		parser.Errorf("%s", err)
		refuseEval(args, env.Stdout)

		return 2
	}

	env.used, env.held = cli.resolver.used, cli.resolver.held
	env.Out = colour.New(colour.Enabled(cli.Color, env.Stdout, env.Lookup))
	env.Err = colour.New(colour.Enabled(cli.Color, env.Stderr, env.Lookup))

	// The collector's caller has warned of them already.
	if !strings.HasPrefix(ctx.Command(), "collect") {
		actions := false
		if env.Lookup != nil {
			v, _ := env.Lookup("GITHUB_ACTIONS")
			actions = strings.TrimSpace(v) == "true"
		}

		log := logger{w: env.Stderr, actions: actions, paint: env.Err}
		for _, w := range cli.resolver.warnings {
			log.warning(w)
		}
	}

	defer catchSIGPIPE()()

	err = ctx.Run()

	var (
		code  exitCodeError
		usage usageError
		ended signalError
	)

	switch {
	case err == nil:
		return 0
	case errors.As(err, &code):
		return int(code)
	case errors.As(err, &ended):
		if env.Die != nil {
			env.Die(syscall.Signal(ended))
		}

		return 128 + int(ended)
	case errors.As(err, &usage):
		parser.Errorf("%s", usage)
		refuseEval(args, env.Stdout)
		return 2
	default:
		fmt.Fprintf(env.Stderr, "%s %s\n", env.Err.Dim("checkmuxer:"), env.Err.Error(err.Error()))
		return 1
	}
}

// refuseEval prints code that fails, when args are a begin --eval that is
// refused: eval of no code succeeds, so the script would go on with no check.
func refuseEval(args []string, stdout io.Writer) {
	begin := slices.Index(args, "begin")
	if begin >= 0 && slices.ContainsFunc(args[begin:], func(a string) bool { return a == "--eval" || strings.HasPrefix(a, "--eval=") }) {
		fmt.Fprintln(stdout, "false")
	}
}

func newParser(cli *CLI, options ...kong.Option) (*kong.Kong, error) {
	return kong.New(cli, append([]kong.Option{
		kong.Name("checkmuxer"), kong.Description(description),
		kong.ValueFormatter(helpValue),
		kong.Vars{"version": buildVersion(debug.ReadBuildInfo())},
		kong.KindMapper(reflect.Bool, boolMapper{}),
		kong.NamedMapper("path", kong.MapperFunc(pathMapper)),
	}, options...)...)
}

// Model is the command line's definition: its commands and flags, as kong
// reads them from CLI.
func Model() (*kong.Application, error) {
	parser, err := newParser(&CLI{})
	if err != nil {
		return nil, err
	}

	return parser.Model, nil
}

// namesAGroup says whether args are only the names of commands down from
// node, ending at one that has subcommands, such as none at all. A --color
// among them is passed over, as is --version unless the last one is true.
func namesAGroup(node *kong.Node, args []string) bool {
	version := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "--color=") {
			continue
		}

		if arg == "--version" {
			version = true

			continue
		}

		if value, ok := strings.CutPrefix(arg, "--version="); ok {
			// A bad value is left for kong to refuse.
			if on, ok := config.ParseBool(value); ok {
				version = on

				continue
			}
		}

		if arg == "--color" {
			i++

			continue
		}

		var next *kong.Node

		for _, child := range node.Children {
			if child.Type == kong.CommandNode && (child.Name == arg || slices.Contains(child.Aliases, arg)) {
				next = child
			}
		}

		if next == nil {
			return false
		}

		node = next
	}

	return !version && slices.ContainsFunc(node.Children, func(n *kong.Node) bool { return n.Type == kong.CommandNode })
}

// logger writes checkmuxer's own messages to stderr, as workflow commands
// under GitHub Actions so they stand out in the job log.
type logger struct {
	w       io.Writer
	actions bool
	paint   colour.Painter
}

func newLogger(env *Env, cfg config.Config) logger {
	return logger{w: env.Stderr, actions: cfg.Actions, paint: env.Err}
}

func (l logger) notice(msg string)  { l.write("notice", msg) }
func (l logger) warning(msg string) { l.write("warning", msg) }
func (l logger) error(msg string)   { l.write("error", msg) }

// loadConfig reads the environment, logging what it had to leave out.
func loadConfig(env *Env) (config.Config, logger) {
	cfg, warnings := config.Load(env.Lookup)
	env.configure(&cfg)

	log := newLogger(env, cfg)

	for _, w := range warnings {
		log.warning(w)
	}

	return cfg, log
}

// escapeCommand escapes a workflow command's message, as the Actions toolkit
// does.
func escapeCommand(msg string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(msg)
}

func (l logger) write(level, msg string) {
	if l.actions {
		fmt.Fprintf(l.w, "::%s::[checkmuxer] %s\n", level, escapeCommand(msg))
		return
	}

	painted := l.paint.Notice(level)
	switch level {
	case "warning":
		painted = l.paint.Warning(level)
	case "error":
		painted = l.paint.Error(level)
	}

	fmt.Fprintf(l.w, "%s %s: %s\n", l.paint.Dim("checkmuxer:"), painted, msg)
}
