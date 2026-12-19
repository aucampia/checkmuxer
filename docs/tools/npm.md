# npm

## Summary

[npm](https://docs.npmjs.com/) runs the `scripts` of a `package.json`, each
a shell command line, with `npm run`. Its scripts are commands, and it names
the running script in `npm_lifecycle_event`, so wrapping each command suits
it best. [`examples/npm/`](../../examples/npm/) is its example.

## Wrapping each command

npm sets `npm_lifecycle_event` to the script's name, which `run` also takes
as the check name. A script that makes two checks names them:

<!-- example: examples/npm/package.json -->

```json
{
  "scripts": {
    "validate": "run-p --continue-on-error lint typecheck test shellcheck docs docs-fifo docs-eval",
    "lint": "checkmuxer run -- ruff check .",
    "typecheck": "checkmuxer run -- mypy src",
    "test": "checkmuxer run --name test-unit -- pytest tests/unit && checkmuxer run --name test-integration -- pytest tests/integration",
    "shellcheck": "checkmuxer run -- sh -c 'git ls-files \"*.sh\" | xargs shellcheck --severity=error'",
    "docs": "checkmuxer run -- npm run -s docs:build",
    "docs-fifo": "checkmuxer run -- npm run -s docs:build",
    "docs-eval": "eval \"$(checkmuxer begin --fifo --eval docs-eval)\" && npm run -s docs:build",
    "docs:build": "uv sync --group docs && sphinx-build -W -b html docs build/html && sphinx-build -b doctest docs build/doctest"
  },
  "devDependencies": {
    "npm-run-all2": "^9.1.0"
  }
}
```

Several commands make one check by going in a script of their own,
`docs:build` here, which the check's script runs under `checkmuxer run`.
`run` takes the check name from the outer script, and keeps stdout and
stderr apart, so `docs-fifo` needs nothing more. `docs-eval` does the same
with `begin --fifo --eval`, whose `EXIT` trap ends the check when the
script's shell exits, after a failure too. `begin`, `tee` and `end` inline
need traps and `pipefail`, which a one-line script can't hold readably:
[the shell page](shell.md) shows them.

`validate` runs every script in parallel with `run-p` from
[npm-run-all2](https://github.com/bcomnes/npm-run-all2), a dev dependency;
`--continue-on-error` carries on after a failure so every check reports,
which chaining them with `&&` wouldn't. `run-s --continue-on-error` runs them
one at a time.

- **Benefits**: exact status and output per check, with the check's name
  from `npm_lifecycle_event`; several commands as one check is a sub-script,
  which is how npm groups commands anyway.
- **Drawbacks**: carrying on after a failure takes a dev dependency such as
  npm-run-all2; a check of several commands with `begin` and `end` inline is
  unreadable in one line.
- **Each step passes or fails as its own check**: exactly.
- **Each check's details and output**: exactly.

## Splitting by prefixes

**Planned**, as [Splitting by prefixes](../integration.md#splitting-by-prefixes)
describes. `run-p --print-label` prefixes each line of a script's output,
stdout and stderr alike, with the script's name, and ends with an `ERROR:`
line naming a script that failed, as tried with npm-run-all2 9.1.0:

```text
[a] a1
[b] b1
[a] a2
ERROR: "b" exited with 3.
```

So `checkmuxer run --split` around
`run-p --continue-on-error --print-label` could report each script as a
check with no `checkmuxer run` in the scripts themselves. Without
`--continue-on-error`, `run-p` stops the other scripts when one fails, with
no line to say so, so they would look as if they had passed. With
several scripts failing, though, the `ERROR:` line names only one of them,
`"b"` when `a` exited 2 and `b` 3, so the others can't be told from the
scripts that passed.

- **Benefits**: the scripts stay free of checkmuxer, and one `run` covers
  them all.
- **Drawbacks**: a script that makes two checks, such as `test`, reports as
  one, and findings need `--findings-file` per check; wrapping each command
  is exact and needs nothing new.
- **Each step passes or fails as its own check**: only while at most one
  script fails; with more, `run-p`'s exit code says some failed but not
  which.
- **Each check's details and output**: per script, from the labels.

## Methods that don't work

- **Splitting by delimiters**: `npm run` prints a `> name` header before a
  script, but scripts run in parallel interleave their lines, so the header
  doesn't say which script a later line belongs to.
- **OpenTelemetry spans and JSON event streams**: npm exports no spans and
  writes no events about the scripts it runs.

## The example

[`examples/npm/`](../../examples/npm/) runs its checks with
`npm run -s validate`; its tasks run `npm ci` first to install
`npm-run-all2`:

```sh
task example:npm:gha:exec -- npm run -s validate
task example:npm:gha:exec -- npm test -s
task example:npm:gha:exec -- npm run -s docs-eval
```
