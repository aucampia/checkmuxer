# Every way of using checkmuxer with GNU make. See ../README.md to run it.
# Each target's check run is named after the target.
export CHECKMUXER_NAME = $@
CM = checkmuxer run --

# bash in strict mode: pipefail keeps a command's own exit code when it
# pipes into checkmuxer tee, and -e stops a recipe at its first failing line.
SHELL := bash
.SHELLFLAGS := -Eeuo pipefail -c

.PHONY: validate lint typecheck test shellcheck docs docs-fifo docs-eval

# -k keeps going after a failure, so every check reports.
validate:
	$(MAKE) -k lint typecheck test shellcheck docs docs-fifo docs-eval workflows workflows-fifo workflows-eval

lint:
	$(CM) ruff check .

typecheck:
	$(CM) mypy src

test:
	checkmuxer run --name test-unit -- pytest tests/unit
	checkmuxer run --name test-integration -- pytest tests/integration

shellcheck:
	$(CM) bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'

TEE = 2>&1 | checkmuxer tee
IO = >>"$$(checkmuxer fifo stdout)" 2>>"$$(checkmuxer fifo stderr)"

# .ONESHELL runs each recipe as one script, which the EXIT trap needs. It
# applies to every recipe here, which suits the ones above too.
.ONESHELL:
docs:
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
	sphinx-build -b doctest docs build/doctest $(TEE)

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
	sphinx-build -b doctest docs build/doctest $(IO)

docs-eval:
	eval "$$(checkmuxer begin --fifo --eval)"
	uv sync --group docs
	sphinx-build -W -b html docs build/html
	sphinx-build -b doctest docs build/doctest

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
