# make

## Summary

[GNU make](https://www.gnu.org/software/make/) runs the recipes of a
`Makefile`'s targets, each line in a shell of its own, with `-j` running
targets in parallel. Its recipes are commands, so wrapping each command
suits it best. [`examples/make/`](../../examples/make/) is its example.

## Wrapping each command

`$@` names the target, and a recursively expanded variable (`=`, not `:=`)
expands it inside each recipe. A pipeline goes through `sh -c`:

<!-- example: examples/make/Makefile -->

```make
CM = checkmuxer run --name $@ --

lint:
	$(CM) ruff check .

test:
	checkmuxer run --name test-unit -- pytest tests/unit
	checkmuxer run --name test-integration -- pytest tests/integration

shellcheck:
	$(CM) sh -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
```

`make -k lint typecheck ...` keeps going after a failure, so every check
reports rather than only those before the first failure.

A recipe of several lines that make one check needs an `end` after a failing
line, and each line runs in its own shell, with nothing like go-task's
`defer:`. GNU make's `.ONESHELL:` runs each recipe as one script, so an
`EXIT` trap can do the end, as in a shell script. It applies to every recipe
in the makefile, which changes how the others run. `SHELL := bash` with
`pipefail` in `.SHELLFLAGS` keeps a command's exit code when it pipes into
`tee`, since make's `/bin/sh` may be dash, which lacks it before 0.5.13, and
`-e` stops the recipe at its first failing line. The traps for `HUP`, `INT`
and `TERM` are there for [cancelled runs](../integration.md#cancelled-runs):

<!-- example: examples/make/Makefile -->

```make
SHELL := bash
.SHELLFLAGS := -eu -o pipefail -c

TEE = 2>&1 | checkmuxer tee $@
IO = >>"$$(checkmuxer fifo $@ stdout)" 2>>"$$(checkmuxer fifo $@ stderr)"

.ONESHELL:
docs:
	checkmuxer begin $@
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'checkmuxer end $@ "$$?"' EXIT
	uv sync --group docs $(TEE)
	sphinx-build -W -b html docs build/html $(TEE)
	sphinx-build -b doctest docs build/doctest $(TEE)
```

`docs-fifo` is the same with `$(IO)` in place of
`$(TEE)` and `begin --fifo`, and needs no `pipefail`. Under `.ONESHELL:`,
`eval` can also redirect the rest of the recipe at once:

<!-- example: examples/make/Makefile -->

```make
docs-eval:
	eval "$$(checkmuxer begin --fifo --eval $@)"
	uv sync --group docs
	sphinx-build -W -b html docs build/html
	sphinx-build -b doctest docs build/doctest
```

- **Benefits**: exact status and output per check, from a target's name
  with `$@`, with nothing but the prefix in the recipes.
- **Drawbacks**: a check of several lines needs `.ONESHELL:`, which changes
  every recipe in the makefile, and bash for `pipefail`.
- **Each step passes or fails as its own check**: exactly.
- **Each check's details and output**: exactly.

## Methods that don't work

- **Splitting by delimiters or prefixes**: make prints each recipe line
  before running it, unless `-s` or `@` silences it, but no line names the
  target it belongs to, and `-j` interleaves targets' output line by line.
  GNU make's `--output-sync=target` groups each target's output, but with no
  line that names the target; only a failure does, after its output, as
  `make: *** [Makefile:5: b] Error 1` (GNU make 4.4.1).
- **Marker lines, OpenTelemetry spans and JSON event streams**: make has no
  template for a line around each target, no tracing and no structured
  output.

## The example

[`examples/make/`](../../examples/make/) runs its checks with
`make -s validate`, whose recipe runs `make -k` on the checks so every check
runs after a failure:

```sh
task example:make:gha:exec -- make -s validate
task example:make:gha:exec -- make -s docs
```
