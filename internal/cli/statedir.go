package cli

import "os"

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

// childEnviron is the environment for a command checkmuxer runs, or nil to
// hand it checkmuxer's own.
func (e *Env) childEnviron() []string {
	if !e.passStateDir {
		return nil
	}

	base := e.environ()
	if base == nil {
		base = os.Environ()
	}

	return append(base, "CHECKMUXER_STATE_DIR="+e.stateDir)
}
