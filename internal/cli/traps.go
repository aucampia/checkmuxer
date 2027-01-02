package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aucampia/checkmuxer/internal/config"
)

// EvalTrapsCmd prints the traps for the code begin --eval prints, which only
// the shell that runs it can list, into File. It isn't for people to run.
type EvalTrapsCmd struct {
	File string `arg:""`
	Name string `arg:""`
	// Restore puts stdout and stderr back before end.
	Restore string `arg:"" optional:"" enum:"restore," default:""`
}

// Run implements the command.
func (c *EvalTrapsCmd) Run(env *Env) error {
	settings, settingsErr := readAndRemove(c.File + settingsSuffix)
	listing, err := readAndRemove(c.File)
	err = errors.Join(settingsErr, err)

	if err == nil {
		_, err = fmt.Fprint(env.Stdout, trapCode(scriptTraps(listedTraps(string(listing))), string(settings), c.Name, c.Restore != ""))
	}

	if err != nil {
		// The check is open, so its end still has to run.
		fmt.Fprint(env.Stdout, trapCode(nil, string(settings), c.Name, c.Restore != "")+"false\n")

		return fmt.Errorf("could not keep the script's traps: %w", err)
	}

	return nil
}

// settingsSuffix ends the name of the file with begin's endSettings, beside
// the one that the shell lists its traps into. The code that begin prints runs
// in a shell that may not have them.
const settingsSuffix = ".settings"

func readAndRemove(path string) ([]byte, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	return content, os.Remove(path)
}

// listedTraps is what a shell's trap listed, as "trap -- WORD SIG" commands:
// the body of each signal's trap, still quoted as the shell wrote it.
func listedTraps(listing string) map[string]string {
	traps := map[string]string{}

	for rest := listing; ; {
		var ok bool
		if rest, ok = strings.CutPrefix(rest, "trap -- "); !ok {
			return traps
		}

		n := wordLength(rest)
		word := rest[:n]

		var signal string
		signal, rest, _ = strings.Cut(strings.TrimPrefix(rest[n:], " "), "\n")
		traps[strings.TrimPrefix(signal, "SIG")] = word
	}
}

// scriptTraps replaces checkmuxer's own traps, left from a check the script
// ended itself, with those of the script that they run.
func scriptTraps(listed map[string]string) map[string]string {
	for signal, word := range listed {
		if !strings.HasSuffix(word, ownMark+"'") {
			continue
		}

		v := "_checkmuxer_" + strings.ToLower(signal)
		if strings.Contains(word, `eval "$`+v+"\n") {
			listed[signal] = `"$` + v + `"`
		} else {
			delete(listed, signal)
		}
	}

	return listed
}

// wordLength is the length of the shell word that s starts with.
func wordLength(s string) int {
	// quote is the quote s[i] is within, or 0, with '$' for $'...'.
	var quote byte

	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quote != '\'':
			i++
		case quote == 0 && (c == ' ' || c == '\n'):
			return i
		case quote == 0 && c == '$' && i+1 < len(s) && s[i+1] == '\'':
			quote = '$'
			i++
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
		case quote == '$' && c == '\'', quote != '$' && c == quote:
			quote = 0
		}
	}

	return len(s)
}

var trappedSignals = []struct {
	name string
	code int
}{{"HUP", 129}, {"INT", 130}, {"TERM", 143}}

// selfPID is the shell's own process: in a subshell $$ is the script around
// it, and sh, which has no BASHPID, asks a child.
const selfPID = `"${BASHPID:-$(exec sh -c 'echo $PPID')}"`

// endSettings is the settings that find a check begun with e, as variables
// before end in its trap. The script can have others by then, such as those a
// later begin that doesn't report exports, and the check still has to end.
func (e *Env) endSettings(cfg config.Config) string {
	stateDir, err := filepath.Abs(cfg.StateDir())
	if err != nil {
		stateDir = e.stateDir
	}

	return "CHECKMUXER_REPORT=true CHECKMUXER_STATE_DIR=" + shellQuote(stateDir) +
		" CHECKMUXER_NAMESPACE=" + shellQuote(e.namespace) +
		" CHECKMUXER_NAMESPACE_SEPARATOR=" + shellQuote(e.separator) + " "
}

// trapCode is the code that ends the check name when the shell exits, beside
// the traps the script has, as listedTraps gives them. settings goes before
// end, and restore puts back the streams that were redirected.
func trapCode(theirs map[string]string, settings, name string, restore bool) string {
	end := settings + selfCommand() + " end " + endName(name)
	if restore {
		end = "exec >&3 2>&4 3>&- 4>&-; " + end
	}

	own := slices.ContainsFunc([]string{"EXIT", "HUP", "INT", "TERM"}, func(s string) bool {
		_, ok := theirs[s]
		return ok
	})
	if !own {
		// A parent shell's isn't this one's to restore.
		return "unset _checkmuxer_exit\n" + signalTraps + "trap " + shellQuote(holdSignals+end+` "$rc"`+dieBySignal+ownMark) + " EXIT\n"
	}

	var vars, traps strings.Builder

	var hold, after, die []string

	vars.WriteString("_checkmuxer_sig= _checkmuxer_held= _checkmuxer_end=\n")

	exitWord, exits := theirs["EXIT"]
	exits = exits && exitWord != "''"

	for _, s := range trappedSignals {
		word, ok := theirs[s.name]
		if word == "''" {
			continue
		}

		hold = append(hold, fmt.Sprintf(`trap "_checkmuxer_held=%d" %s; `, s.code, s.name))

		if !ok {
			body := fmt.Sprintf("exit %d", s.code)
			// The script's EXIT trap may exit, which leaves only a shell that
			// is already dying of a signal to end by it. Plain sh would run no
			// EXIT trap then.
			if exits {
				body = fmt.Sprintf(`if [ -n "${BASH_VERSION:-}" ]; then _checkmuxer_held=%d; trap - %s; kill -%s %s; fi; `,
					s.code, s.name, s.name, selfPID) + body
			}

			fmt.Fprintf(&traps, "trap %s %s\n", shellQuote(body+ownMark), s.name)
			after = append(after, "trap - "+s.name+"; ")
			die = append(die, fmt.Sprint(s.code))

			continue
		}

		v := "_checkmuxer_" + strings.ToLower(s.name)
		fmt.Fprintf(&vars, "%s=%s\n", v, word)
		fmt.Fprintf(&traps, "trap %s %s\n", shellQuote(fmt.Sprintf("_checkmuxer_rc=$?; _checkmuxer_sig=%d; ", s.code)+
			withStatus(v)+ownMark), s.name)
		after = append(after, fmt.Sprintf(`trap "$%s" %s; `, v, s.name))
	}

	exit := `_checkmuxer_rc=$?; `
	if exits {
		// Set by a trap of a signal bash is dying of.
		exit += `[ -z "$_checkmuxer_held" ] || { _checkmuxer_rc=$_checkmuxer_held; _checkmuxer_sig=$_checkmuxer_held; }; `
	}

	exit += strings.Join(hold, "") +
		// Its failing mustn't have set -e leave out the script's traps.
		end + ` "${_checkmuxer_sig:-$_checkmuxer_rc}" || _checkmuxer_end=$?; ` +
		strings.Join(after, "")

	if exits && len(die) > 0 {
		// Their trap may exit before the kill below.
		exit += `case $_checkmuxer_held in ` + strings.Join(die, "|") + `) _checkmuxer_rc=$_checkmuxer_held ;; esac; `
	}

	if exits {
		fmt.Fprintf(&vars, "_checkmuxer_exit=%s\n", exitWord)
		exit += withStatus("_checkmuxer_exit") + "; "
	} else {
		vars.WriteString("unset _checkmuxer_exit\n")
	}

	if len(die) > 0 {
		exit += `case $_checkmuxer_rc in ` + strings.Join(die, "|") +
			`) : "${_checkmuxer_held:=$_checkmuxer_rc}" ;; esac; `
	}

	// No exit here: a shell that dies of a signal runs this trap first.
	exit += `[ -z "$_checkmuxer_held" ] || { kill -$((_checkmuxer_held - 128)) ` + selfPID + `; }; ` +
		`[ -z "$_checkmuxer_end" ] || [ "$_checkmuxer_rc" != 0 ] || case $- in *e*) exit "$_checkmuxer_end" ;; esac`

	return vars.String() + traps.String() + "trap " + shellQuote(exit+ownMark) + " EXIT\n"
}

// withStatus is code that runs the trap body in the variable v with $? as
// _checkmuxer_rc, which set -e mustn't stop the shell at first. Nor may it at
// the status of eval, that of a body ending in a failed test, which the : hides.
func withStatus(v string) string {
	return fmt.Sprintf("if [ \"$_checkmuxer_rc\" = 0 ]; then eval \"$%[1]s\n:\"; else (exit \"$_checkmuxer_rc\") || eval \"$%[1]s\n:\"; fi", v)
}
