package cli

import (
	"os"
	"slices"
	"strings"
)

// stateFlags is embedded in each command that reports.
type stateFlags struct {
	StateDir string `cmenv:"CHECKMUXER_STATE_DIR" nonempty:"" help:"The directory that keeps the job's state. Defaults to $RUNNER_TEMP/checkmuxer under GitHub Actions, else .cache/checkmuxer." name:"state-dir" placeholder:"DIR" type:"path"`
}

// useStateDir makes dir, when set, the state directory. One given as the
// option is passed on to what the command starts, as the variable.
func (e *Env) useStateDir(dir string) {
	if dir == "" {
		return
	}

	e.stateDir = dir
	e.passStateDir = e.used["state-dir"] == ""
}

// runVariables are those that set up one check, so what run starts, and the
// rest of a script after begin --fifo --eval, don't take them for their own.
var runVariables = []string{
	"CHECKMUXER_RUN_NAME",
	"CHECKMUXER_RUN_FINDINGS_FORMAT",
	"CHECKMUXER_RUN_FINDINGS_FILE",
	"CHECKMUXER_RUN_CODE_SCANNING",
}

// childEnviron is the environment for a command run starts.
func (e *Env) childEnviron() []string {
	base := e.environ()
	if base == nil {
		base = os.Environ()
	}

	env := slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(runVariables, name)
	})

	if e.passStateDir {
		env = append(env, "CHECKMUXER_STATE_DIR="+e.stateDir)
	}

	return env
}
