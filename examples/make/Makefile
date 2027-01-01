# Every way of using checkmuxer with GNU make. See ../README.md to run it.
# Each target's check run is named after the target.
export CHECKMUXER_NAME = $@
CM = checkmuxer run --

# bash in strict mode: pipefail keeps a command's own exit code when it
# pipes into checkmuxer tee, and -e stops a recipe at its first failing line.
SHELL := bash
.SHELLFLAGS := -Eeuo pipefail -c

.PHONY: validate lint typecheck test shellcheck docs docs-eval

# -k keeps going after a failure, so every check reports.
validate:
	$(MAKE) -k lint typecheck test shellcheck docs docs-eval workflows workflows-eval

lint:
	$(CM) ruff check .

typecheck:
	$(CM) mypy src

test:
	checkmuxer run --name test-unit -- pytest tests/unit
	checkmuxer run --name test-integration -- pytest tests/integration

shellcheck:
	$(CM) bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'

TEE = 2>&1 | checkmuxer tee $@

# .ONESHELL runs each recipe as one script, which eval needs. It applies to
# every recipe here, which suits the ones above too.
.ONESHELL:
docs:
	eval "$$(checkmuxer begin --eval)"
	uv sync --group docs $(TEE)
	sphinx-build -W -b html docs build/html $(TEE)
	sphinx-build -b doctest docs build/doctest $(TEE)

docs-eval:
	eval "$$(checkmuxer begin --fifo --eval)"
	uv sync --group docs
	sphinx-build -W -b html docs build/html
	sphinx-build -b doctest docs build/doctest

.PHONY: workflows workflows-eval
workflows:
	eval "$$(checkmuxer begin --eval)"
	uv sync --group lint $(TEE)
	zizmor --format sarif .github/workflows | checkmuxer findings --format sarif $@

workflows-eval:
	eval "$$(checkmuxer begin --fifo --eval)"
	uv sync --group lint
	zizmor --format sarif .github/workflows | checkmuxer findings --format sarif $@
