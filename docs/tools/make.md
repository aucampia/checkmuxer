# make

## Summary

[GNU make](https://www.gnu.org/software/make/) runs the recipes of a
`Makefile`'s targets, each line in a shell of its own, with `-j` running
targets in parallel. Its recipes are commands, so all three
[methods](../integration.md) work with it, the last two under
`.ONESHELL:`. [`examples/make/`](../../examples/make/) is its example.

## Wrapping a command

`$@` names the target, and a recursively expanded variable (`=`, not `:=`)
expands it inside each recipe. A pipeline goes through `bash -c`:

<!-- example: examples/make/Makefile -->

```make
CM = checkmuxer run --name $@ --

lint:
	$(CM) ruff check .

test:
	checkmuxer run --name test-unit -- pytest tests/unit
	checkmuxer run --name test-integration -- pytest tests/integration

shellcheck:
	$(CM) bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
```

`make -k lint typecheck ...` keeps going after a failure, so every check
reports rather than only those before the first failure.

- **Benefits**: the check's name comes from the target's, with `$@`, and
  nothing but the prefix is in the recipes.
- **Drawbacks**: a check of several lines needs one of the methods below.

## Bracketing commands

A recipe of several lines that make one check brackets them with `begin` and
`end`, and needs the `end` after a failing line. Each line runs in a shell of
its own, with nothing like go-task's `defer:`. GNU make's `.ONESHELL:` runs
each recipe as one script, so an `EXIT` trap can do the end, as in a shell
script. It applies to every recipe in the makefile, which changes how the
others run. `SHELL := bash` with
`-Eeuo pipefail` in `.SHELLFLAGS` runs each recipe in bash's strict mode:
`pipefail` keeps a command's exit code when it pipes into `tee`, and `-e`
stops the recipe at its first failing line. The traps for `HUP`, `INT`
and `TERM` are there for [cancelled runs](../integration.md#cancelled-runs):

<!-- example: examples/make/Makefile -->

```make
SHELL := bash
.SHELLFLAGS := -Eeuo pipefail -c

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

`docs-fifo` is the same with `$(IO)` in place of `$(TEE)` and
`begin --fifo`, redirecting each line into the FIFOs, and needs no
`pipefail`.

- **Benefits**: each line of the recipe stays a line of its own.
- **Drawbacks**: `.ONESHELL:` changes every recipe in the makefile, and each
  line carries its `$(TEE)` or `$(IO)`.

## Redirecting a script

Under `.ONESHELL:`, `eval` can also redirect the rest of the recipe at once:

<!-- example: examples/make/Makefile -->

```make
docs-eval:
	eval "$$(checkmuxer begin --fifo --eval $@)"
	uv sync --group docs
	sphinx-build -W -b html docs build/html
	sphinx-build -b doctest docs build/doctest
```

- **Benefits**: the recipe's lines are written as they are, with one line
  of setup.
- **Drawbacks**: it needs `.ONESHELL:`, as bracketing does.

## The example

[`examples/make/`](../../examples/make/) runs its checks with
`make -s validate`, whose recipe runs `make -k` on the checks so every check
runs after a failure:

```sh
task example:make:gha:exec -- make -s validate
task example:make:gha:exec -- make -s docs
```
