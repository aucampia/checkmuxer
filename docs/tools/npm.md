# npm

## Summary

[npm](https://docs.npmjs.com/) runs the `scripts` of a `package.json`, each
a shell command line, with `npm run`, and names the running script in
`npm_lifecycle_event`. Wrapping a command and redirecting a script work
with it. Bracketing commands isn't covered: it needs `EXIT` traps, which don't
fit in a one-line script, and a script of its own is redirected instead.

npm runs scripts with `/bin/sh`, which on macOS is a bash that checkmuxer
doesn't support for `--eval`, so set npm's
[`script-shell`](https://docs.npmjs.com/cli/using-npm/config#script-shell)
to a newer one there; see [Shells](../installing.md#shells).

## Integration methods

### Wrapping a command

`run` [takes findings](../integration.md#wrapping-a-command) with
`--findings-format`.

Without `--name`, `run` names a check after the command, so a script passes
npm's name for it on, with `--name "$npm_lifecycle_event"`. A script that makes
two checks spells their names out, and several commands that
make one check go in a script of their own, which the check's script wraps:

<!-- snippet: npm/code/package.jsonc -->
```json
{
  "private": true,
  "scripts": {
    "validate": "run-p --continue-on-error lint test docs docs-eval workflows-eval",
    "lint": "checkmuxer run --name \"$npm_lifecycle_event\" -- ruff check .",
    "test": "checkmuxer run --name test-unit -- pytest tests/unit && checkmuxer run --name test-integration -- pytest tests/integration",
    "docs": "checkmuxer run --name \"$npm_lifecycle_event\" -- npm run -s docs:build",
    "docs-eval": "eval \"$(checkmuxer begin --fifo --eval docs-eval)\" && npm run -s docs:build",
    "workflows-eval": "eval \"$(checkmuxer begin --fifo --eval workflows-eval)\" && uv sync --group lint && zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval",
    "docs:build": "uv sync --group docs && sphinx-build -W -b html docs build/html"
  },
  "devDependencies": {
    "npm-run-all2": "^9.1.0"
  }
}
```
<!-- endSnippet -->

`run-p` from [npm-run-all2](https://github.com/bcomnes/npm-run-all2) runs the
checks in parallel, and `--continue-on-error` carries on after a failure so
every check reports, which chaining them with `&&` wouldn't;
`run-s --continue-on-error` runs them one at a time.

### Redirecting a script

`begin --fifo --eval` sets the check up for the rest of the script's line,
and its `EXIT` trap ends it when the script's shell exits, after a failure
too:

<!-- snippet: npm/code/package.jsonc#redirect -->
```json
"docs-eval": "eval \"$(checkmuxer begin --fifo --eval docs-eval)\" && npm run -s docs:build",
```
<!-- endSnippet -->

A tool that writes SARIF or GitLab Code Quality to stdout is piped into
[`checkmuxer findings`](../cli.md#findings), which adds its findings to the
open check. `--eval` unsets `CHECKMUXER_NAME`, so give it the check's name:

<!-- snippet: npm/code/package.jsonc#findings -->
```json
"workflows-eval": "eval \"$(checkmuxer begin --fifo --eval workflows-eval)\" && uv sync --group lint && zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval",
```
<!-- endSnippet -->

## Example

[`examples/npm/`](../../examples/npm/) has a `package.json` that uses each of
these, and runs against a fake GitHub API with:

```sh
task example:npm:gha:exec -- npm run -s validate
task example:npm:gha:exec -- npm run -s docs-eval
```

The code above is copied from
[`npm/code/package.jsonc`](npm/code/package.jsonc), which runs the same way,
with `task doc-example:npm:gha:exec`, and with `task doc-examples` along with
the other pages' code.
