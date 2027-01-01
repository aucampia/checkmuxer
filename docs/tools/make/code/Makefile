# The code docs/tools/make.md shows, between its snippet markers. See
# tasks/doc-examples.yml to run it.

.PHONY: all docs-tee docs-fifo docs-eval
all:
	$(MAKE) -k validate docs-tee docs-fifo docs-eval workflows workflows-fifo workflows-eval

# begin-snippet: wrap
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
# end-snippet

# begin-snippet: bracket-tee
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
# end-snippet

# begin-snippet: bracket-fifo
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
# end-snippet

# begin-snippet: redirect
.PHONY: docs-eval
docs-eval:
	eval "$$(checkmuxer begin --fifo --eval)"
	uv sync --group docs
	sphinx-build -W -b html docs build/html
# end-snippet

# begin-snippet: findings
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
# end-snippet
