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
// when it is left out. One given empty is refused, as from a variable of the
// script's that is unset, rather than left to the variable's check.
func (e *Env) checkRunName(command string, given *string) (string, error) {
	if given != nil {
		if strings.TrimSpace(*given) == "" {
			return "", usageError(command + ": NAME is empty")
		}

		return *given, nil
	}

	if e.Lookup != nil {
		if v, _ := e.Lookup(runNameVariable); strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), nil
		}
	}

	return "", usageError(fmt.Sprintf("%s: no check run name: give NAME or set %s", command, runNameVariable))
}

// nameAndLast reads the arguments of a command whose optional NAME comes
// before the required argument called last. A single one is the last.
func (e *Env) nameAndLast(command, last string, first, second *string) (string, string, error) {
	given, value := first, second

	switch {
	case first == nil:
		return "", "", usageError(fmt.Sprintf("%s: %s is missing", command, last))
	case second == nil:
		given, value = nil, first
	}

	name, err := e.checkRunName(command, given)
	if err != nil && given == nil {
		err = usageError(fmt.Sprintf("%s, since one argument alone is %s", err, last))
	}

	return name, *value, err
}

const nameHelp = "The check run's name. Without it, $" + runNameVariable + "."

// shownArguments are the arguments of each command as its help is to show
// them. kong refuses a required argument after an optional one, so these
// commands declare both as optional.
var shownArguments = map[string][]kong.Value{
	"end": {
		{Name: "name", Help: nameHelp},
		{Name: "exit-code", Help: "The exit code of the commands since begin.", Required: true},
	},
	"fifo": {
		{Name: "name", Help: nameHelp},
		{Name: "stream", Help: "stdout or stderr.", Required: true},
	},
}

// printHelp is kong's help, with shownArguments in place of those declared
// while it prints.
func printHelp(options kong.HelpOptions, ctx *kong.Context) error {
	for _, node := range ctx.Model.Children {
		args, ok := shownArguments[node.Name]
		if !ok {
			continue
		}

		declared := node.Positional
		defer func() { node.Positional = declared }()

		node.Positional = nil

		for _, arg := range slices.Clone(args) {
			arg.Tag = &kong.Tag{}
			arg.Target = reflect.ValueOf(new(string)).Elem()
			node.Positional = append(node.Positional, &arg)
		}
	}

	return kong.DefaultHelpPrinter(options, ctx)
}
