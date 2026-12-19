// Command checkmuxer splits one monolithic CI job into fine-grained GitHub
// checks: it runs each step of a Taskfile, script or other runner as its own
// check run, uploads SARIF to code scanning, and closes out the checks a
// cancelled job leaves behind.
package main

import (
	"os"

	"github.com/aucampia/checkmuxer/internal/cli"
)

func main() {
	exe, _ := os.Executable()

	os.Exit(cli.Main(os.Args[1:], cli.Env{
		Self:    cli.InvokedAs(os.Args[0], exe, os.Getenv("GOCACHE")),
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Lookup:  os.LookupEnv,
		Environ: os.Environ,
	}))
}
