# npm

## Summary

[npm](https://docs.npmjs.com/) runs the `scripts` of a `package.json`, each
a shell command line, with `npm run`. Its scripts are commands, and it names
the running script in `npm_lifecycle_event`, so wrapping a
command and redirecting a script work with it; bracketing commands doesn't
fit in one line. [`examples/npm/`](../../examples/npm/) is its example.

## Wrapping a command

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
stderr apart, so `docs` and `docs-fifo` need nothing more.

`validate` runs every script in parallel with `run-p` from
[npm-run-all2](https://github.com/bcomnes/npm-run-all2), a dev dependency;
`--continue-on-error` carries on after a failure so every check reports,
which chaining them with `&&` wouldn't. `run-s --continue-on-error` runs them
one at a time.

- **Benefits**: the check's name comes from `npm_lifecycle_event`, and
  several commands as one check is a sub-script, which is how npm groups
  commands anyway.
- **Drawbacks**: carrying on after a failure takes a dev dependency such as
  npm-run-all2.

## Bracketing commands

`begin`, `tee` and `end` inline in a script need traps and `pipefail`, which
a one-line script can't hold readably, so the example doesn't bracket
commands: wrapping a sub-script does the same. [The bash page](bash.md)
shows bracketing in a script.

## Redirecting a script

`docs-eval` sets up the check with `begin --fifo --eval`, whose `EXIT` trap
ends it when the script's shell exits, after a failure too, and then runs
the sub-script:

<!-- example: examples/npm/package.json -->

```json
    "docs-eval": "eval \"$(checkmuxer begin --fifo --eval docs-eval)\" && npm run -s docs:build",
```

- **Benefits**: shows checkmuxer's own one-line form inside npm.
- **Drawbacks**: wrapping the sub-script gives the same with less.

## The example

[`examples/npm/`](../../examples/npm/) runs its checks with
`npm run -s validate`; its tasks run `npm ci` first to install
`npm-run-all2`:

```sh
task example:npm:gha:exec -- npm run -s validate
task example:npm:gha:exec -- npm test -s
task example:npm:gha:exec -- npm run -s docs-eval
```
