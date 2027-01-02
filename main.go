// Command checkmuxer splits one monolithic CI job into fine-grained GitHub
// checks: it runs each step of a Taskfile, script or other runner as its own
// check run, uploads SARIF to code scanning, and closes out the checks a
// cancelled job leaves behind.
package main

import (
	"os"
	"runtime/debug"
	"syscall"

	"github.com/aucampia/checkmuxer/internal/cli"
	"github.com/aucampia/checkmuxer/internal/signals"
)

func main() {
	// Without it, InvokedAs suggests commands as arg0 has them.
	exe, err := os.Executable()
	if err != nil {
		exe = ""
	}

	goCache, _ := cli.DeclaredLookup(os.LookupEnv)("GOCACHE")

	build, _ := debug.ReadBuildInfo()

	os.Exit(cli.Main(os.Args[1:], cli.Env{
		Self:    cli.InvokedAs(os.Args[0], exe, goCache, build),
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Lookup:  os.LookupEnv,
		Environ: os.Environ,
		Die:     signals.Die,
		Exec:    syscall.Exec,
	}))
}
