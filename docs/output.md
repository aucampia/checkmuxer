# Output

## The result line

When `run`, `end` or `findings` completes a check, or `run` runs a command it
doesn't report, checkmuxer prints one line on its result to stderr, such as
`checkmuxer: ✅ lint: success in 1.2s` or
`checkmuxer: ❌ test: failure (exit code 2) in 3.4s`, so the job log and a
terminal show where each check ended and how. NAME there is the full name,
with its [namespace](cli.md#the-namespace), as in
`checkmuxer: ✅ linux/lint: success in 1.2s`. After a check of `end` or
`findings` that failed on its findings alone, with every exit code 0, the number
of them takes the place of the exit code, as in
`checkmuxer: ❌ workflows: failure (2 findings) in 0.4s`, or
`unreadable findings` when a document couldn't be read and there are none to
count. `finalize` prints one for each check run it cancels.

## Colour

checkmuxer colours what it prints for people to read: its log lines by level,
the result line by conclusion, the findings `run --findings-format` and
`findings` print by level with their locations, `github fake`'s request log by
status and its check runs by conclusion, and the URLs, names and `gh` commands
of `github app setup`. It never colours what programs read: workflow commands
such as `::warning::`, the output of the command it runs, which passes through
byte for byte, what it sends to GitHub, `github fake`'s reports and the exports
`serve` prints, `fifo`'s paths and `begin --eval`'s shell code. Help stays
plain, as `kong`, the command line library, has no colour.

`--color`, before the command, decides for stdout and stderr apart. With `auto`,
the default, a stream gets colour when `NO_COLOR` is unset or empty and either
`FORCE_COLOR` is neither empty nor `0`, `GITHUB_ACTIONS` is `true`, whose job
log renders colour, or the stream is a terminal. `always` and `never` win over
the environment. Without the option, `CHECKMUXER_COLOR` takes the same values;
a bad one is warned of and left out.
