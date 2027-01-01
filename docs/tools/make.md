# make

## Summary

[GNU make](https://www.gnu.org/software/make/) runs the recipes of a
`Makefile`'s targets, each line in a shell of its own, with `-j` running
targets in parallel. All three [methods](../integration.md) work with it,
the last two under `.ONESHELL:`.

[Shells](../installing.md#shells) says which bash the shell code here needs.
macOS also comes with GNU make 3.81, which has no `.ONESHELL:`, so the recipes
that need it take a newer make there, as `brew install make` gives, which
installs it as `gmake`.

## Integration methods

### Wrapping a command

`$@` names the target, so
[`CHECKMUXER_NAME`](../cli.md#variables-of-one-check), exported as a
recursively expanded variable, set with `=` rather than `:=`, names each
recipe's check after its target, for `run`, `begin`, `tee`, `fifo` and `end`
alike. A variable exported for one target also reaches the targets it depends
on, so it is exported for all, and a target of its own for each command keeps
the recipes to one command, which matters under `.ONESHELL:`. A pipeline goes to
`bash -c` as one command:

<!-- snippet: make/code/Makefile#wrap -->
```make
# Each target's check run is named after the target.
export CHECKMUXER_NAME = $@
CM = checkmuxer run --

.PHONY: validate lint test-unit test-integration shellcheck
validate:
	$(MAKE) -k lint test-unit test-integration shellcheck

lint:
	$(CM) ruff check .

test-unit:
	$(CM) pytest tests/unit

test-integration:
	$(CM) pytest tests/integration

shellcheck:
	$(CM) bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
```
<!-- endSnippet -->

`make -k` keeps going after a failure, so every check reports rather than
only those before the first failure.

### Bracketing commands

Each line of a recipe runs in a shell of its own, and make has nothing like
go-task's `defer:` to run the `end` after a failing line. `.ONESHELL:` runs
each recipe as one script instead, so an `EXIT` trap can do the end. It
applies to every recipe in the makefile, which changes how the others run.
`SHELL := bash` with `-Eeuo pipefail` in `.SHELLFLAGS` runs each recipe in
bash's strict mode: `-e` stops the recipe at its first failing line, and
`pipefail` keeps its exit code through the pipe into `tee`. The traps for
`HUP`, `INT` and `TERM` are for
[cancelled runs](../integration.md#cancelled-runs), and `$$` passes a `$` to
the shell, so `$$$$` is its process id:

<!-- snippet: make/code/Makefile#bracket-tee -->
```make
SHELL := bash
.SHELLFLAGS := -Eeuo pipefail -c
.ONESHELL:

TEE = 2>&1 | checkmuxer tee

.PHONY: docs-tee
docs-tee:
	checkmuxer begin
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'rc=$$?
	trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
	checkmuxer end "$$rc" || [ "$$rc" -ge 129 ]
	case $$rc in 129|130|143) trap - HUP INT TERM; kill -$$((rc - 128)) $$$$ ;; esac' EXIT
	uv sync --group docs $(TEE)
	sphinx-build -W -b html docs build/html $(TEE)
```
<!-- endSnippet -->

With `checkmuxer begin --fifo`, each line redirects into the FIFOs
instead, with `$(IO)` in place of `$(TEE)`, which keeps stdout and stderr
apart and needs no `pipefail`:

<!-- snippet: make/code/Makefile#bracket-fifo -->
```make
IO = >>"$$(checkmuxer fifo stdout)" 2>>"$$(checkmuxer fifo stderr)"

.PHONY: docs-fifo
docs-fifo:
	checkmuxer begin --fifo
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'rc=$$?
	trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
	checkmuxer end "$$rc" || [ "$$rc" -ge 129 ]
	case $$rc in 129|130|143) trap - HUP INT TERM; kill -$$((rc - 128)) $$$$ ;; esac' EXIT
	uv sync --group docs $(IO)
	sphinx-build -W -b html docs build/html $(IO)
```
<!-- endSnippet -->

### Redirecting a script

Under `.ONESHELL:`, `eval` redirects the rest of the recipe at once:

<!-- snippet: make/code/Makefile#redirect -->
```make
.PHONY: docs-eval
docs-eval:
	eval "$$(checkmuxer begin --fifo --eval)"
	uv sync --group docs
	sphinx-build -W -b html docs build/html
```
<!-- endSnippet -->

### Findings

A tool that writes SARIF or GitLab Code Quality to stdout is piped into
[`checkmuxer findings`](../cli.md#findings), which adds its findings to the
target's open check, as [Findings](../integration.md#findings) says. It exits 1
on a finding, so the recipe fails there. After `--eval`, which unsets
`CHECKMUXER_NAME`, `$@` names the check:

<!-- snippet: make/code/Makefile#findings -->
```make
.PHONY: workflows workflows-fifo workflows-eval
workflows:
	checkmuxer begin
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'rc=$$?
	trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
	checkmuxer end "$$rc" || [ "$$rc" -ge 129 ]
	case $$rc in 129|130|143) trap - HUP INT TERM; kill -$$((rc - 128)) $$$$ ;; esac' EXIT
	uv sync --group lint $(TEE)
	zizmor --format sarif .github/workflows | checkmuxer findings --format sarif

workflows-fifo:
	checkmuxer begin --fifo
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'rc=$$?
	trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
	checkmuxer end "$$rc" || [ "$$rc" -ge 129 ]
	case $$rc in 129|130|143) trap - HUP INT TERM; kill -$$((rc - 128)) $$$$ ;; esac' EXIT
	uv sync --group lint $(IO)
	zizmor --format sarif .github/workflows | checkmuxer findings --format sarif

workflows-eval:
	eval "$$(checkmuxer begin --fifo --eval)"
	uv sync --group lint
	zizmor --format sarif .github/workflows | checkmuxer findings --format sarif $@
```
<!-- endSnippet -->

## Example

[`examples/make/`](../../examples/make/) has a `Makefile` that uses each of
these, and runs against a fake GitHub API with:

```sh
task example:make:gha:exec -- make -s validate
task example:make:gha:exec -- make -s docs
```

The code above is copied from
[`make/code/Makefile`](make/code/Makefile), which runs the same way, with
`task doc-example:make:gha:exec`, and with `task doc-examples` along with the
other pages' code.
