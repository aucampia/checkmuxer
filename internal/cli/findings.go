package cli

import (
	"errors"
	"io"
	"os"
	"time"

	"github.com/alecthomas/kong"

	"github.com/aucampia/checkmuxer/internal/findings"
)

// FindingsCmd is `checkmuxer findings`.
type FindingsCmd struct {
	stateFlags

	Format       string  `cmenv:"CHECKMUXER_RUN_FINDINGS_FORMAT" default:"" enum:",sarif,gitlab" help:"What the document is, SARIF or GitLab Code Quality. Required." placeholder:"sarif|gitlab"`
	File         string  `cmenv:"CHECKMUXER_RUN_FINDINGS_FILE" help:"The file the document is in. Without it, stdin." placeholder:"PATH"`
	CodeScanning bool    `cmenv:"CHECKMUXER_RUN_CODE_SCANNING" help:"With --format sarif, also upload the SARIF to code scanning." name:"code-scanning"`
	NameArg      *string `arg:"" optional:"" name:"name" help:"The check run's name. Without it, $$CHECKMUXER_RUN_NAME."`
}

// Validate implements kong's validation hook, as RunCmd's does.
func (c *FindingsCmd) Validate(kctx *kong.Context) error {
	if c.CodeScanning && c.Format != findings.SARIF {
		if !fromVariable(kctx, "code-scanning") {
			return errors.New("--code-scanning needs --format sarif")
		}

		c.CodeScanning = false
	}

	return nil
}

// Run implements the command.
func (c *FindingsCmd) Run(env *Env) error {
	env.useStateDir(c.StateDir)

	name, err := env.checkRunName("findings", c.NameArg)
	if err != nil {
		return err
	}

	switch {
	case c.Format == "":
		return usageError("findings: no format: give --format or set CHECKMUXER_RUN_FINDINGS_FORMAT")
	case c.File == "" && isTerminal(env.Stdin):
		return usageError("findings: stdin is a terminal: pipe the document in, or name it with --file")
	}

	d := c.read(env, time.Time{})
	d.printUnreported(env, name)

	return d.exit()
}

// read reads the document, from --file or stdin. A file older than since
// counts as not written.
func (c *FindingsCmd) read(env *Env, since time.Time) *document {
	d := &document{format: c.Format, source: "stdin"}
	d.dir, d.dirErr = os.Getwd()

	if c.File != "" {
		d.source, d.fromFile = "the findings file "+c.File, true
		d.readFile(c.File, since, "it doesn't exist", "it is older than the check's begin")
	} else {
		in := &capped{limit: maxDocument}

		_, d.err = io.Copy(in, env.Stdin)
		d.raw = in.buf.Bytes()

		if in.over {
			d.err = tooLarge()
		}
	}

	d.parse()

	return d
}

// exit is findings' exit code: 1 for a document with findings or one that
// can't be read.
func (d *document) exit() error {
	if d.failed() {
		return exitCodeError(1)
	}

	return nil
}
