package cli

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/alecthomas/kong"
)

const runNameVariable = "CHECKMUXER_RUN_NAME"

// usageError is a mistake in the command line that kong can't see.
type usageError string

func (e usageError) Error() string { return string(e) }

// checkRunName is given, the NAME argument of command, or the variable's
// when it is left out.
func (e *Env) checkRunName(command, given string) (string, error) {
	if given != "" {
		return given, nil
	}

	if e.Lookup != nil {
		if v, _ := e.Lookup(runNameVariable); strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), nil
		}
	}

	return "", usageError(fmt.Sprintf("%s: no check run name: give NAME or set %s", command, runNameVariable))
}

// nameAndLast reads the arguments of a command whose optional NAME comes
// before the required argument called last.
func (e *Env) nameAndLast(command, last string, args []string) (string, string, error) {
	var name string

	switch len(args) {
	case 0:
		return "", "", usageError(fmt.Sprintf("%s: %s is missing", command, last))
	case 1:
	case 2:
		name = args[0]
	default:
		return "", "", usageError(fmt.Sprintf("%s: unexpected argument %s", command, args[2]))
	}

	name, err := e.checkRunName(command, name)

	return name, args[len(args)-1], err
}

const nameHelp = "The check run's name. Without it, $" + runNameVariable + "."

// listArguments are the arguments of each command that takes them as a list,
// since kong refuses a required argument after an optional one, as its help
// is to show them.
var listArguments = map[string][]kong.Value{
	"end": {
		{Name: "name", Help: nameHelp},
		{Name: "exit-code", Help: "The exit code of the commands since begin.", Required: true},
	},
	"fifo": {
		{Name: "name", Help: nameHelp},
		{Name: "stream", Help: "stdout or stderr.", Required: true},
	},
}

// printHelp is kong's help, with listArguments in place of each list while
// it prints.
func printHelp(options kong.HelpOptions, ctx *kong.Context) error {
	for _, node := range ctx.Model.Children {
		args, ok := listArguments[node.Name]
		if !ok {
			continue
		}

		list := node.Positional
		defer func() { node.Positional = list }()

		node.Positional = nil

		for _, arg := range slices.Clone(args) {
			arg.Tag = &kong.Tag{}
			arg.Target = reflect.ValueOf(new(string)).Elem()
			node.Positional = append(node.Positional, &arg)
		}
	}

	return kong.DefaultHelpPrinter(options, ctx)
}
