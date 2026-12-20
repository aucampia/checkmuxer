// Command ghpace runs the real gh, paced for the integration tests with the
// run's other calls to GitHub, as package pace says: CHECKMUXER_IT_STATE is
// the pace's state directory, each call starts at least
// CHECKMUXER_IT_GH_SPACING after the last one ended, and a run makes at most
// CHECKMUXER_IT_GH_MAX. Nothing is retried.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aucampia/checkmuxer/tests/support/integration/pace"
)

var rateLimited = regexp.MustCompile(`(?i)rate limit|abuse detection`)

func main() {
	os.Exit(run())
}

func run() int {
	realGH := os.Getenv("CHECKMUXER_IT_GH_REAL")

	spacing, err := time.ParseDuration(os.Getenv("CHECKMUXER_IT_GH_SPACING"))
	if err != nil {
		return fail("CHECKMUXER_IT_GH_SPACING: %v", err)
	}

	maxCalls, err := strconv.Atoi(os.Getenv("CHECKMUXER_IT_GH_MAX"))
	if err != nil {
		return fail("CHECKMUXER_IT_GH_MAX: %v", err)
	}

	call, err := pace.Begin(os.Getenv("CHECKMUXER_IT_STATE"), spacing, maxCalls)
	if err != nil {
		return fail("%v", err)
	}

	var stderr bytes.Buffer

	cmd := exec.Command(realGH, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, io.MultiWriter(os.Stderr, &stderr)
	runErr := cmd.Run()

	limited := ""
	if runErr != nil && rateLimited.Match(stderr.Bytes()) {
		limited = stderr.String()
	}

	if err := call.End("gh "+strings.Join(os.Args[1:], " "), runErr, limited); err != nil {
		return fail("%v", err)
	}

	if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
		return exitErr.ExitCode()
	}

	if runErr != nil {
		return fail("%v", runErr)
	}

	return 0
}

func fail(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "ghpace: "+format+"\n", args...)

	return 1
}
