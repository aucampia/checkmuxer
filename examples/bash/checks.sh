#!/usr/bin/env bash
# Every way of using checkmuxer from a bash script. See ../README.md.
# ./checks.sh runs every check, carrying on after a failure so every check
# reports; ./checks.sh NAME... runs only those, as in
# ./checks.sh docs-fifo.
# The loop at the end calls the functions by name.
# shellcheck disable=SC2329
set -Eeuo pipefail

# Tried on bash 5.3 only. 4.4 is the oldest assumed to behave the same with
# the traps and set -e below.
if ((BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4))); then
    echo "bash 4.4 or newer is needed, this is ${BASH_VERSION}" >&2
    exit 1
fi

lint() { checkmuxer run --name lint -- ruff check .; }
typecheck() { checkmuxer run --name typecheck -- mypy src; }

test_() {
    checkmuxer run --name test-unit -- pytest tests/unit
    checkmuxer run --name test-integration -- pytest tests/integration
}

shellcheck_() {
    checkmuxer run --name shellcheck -- bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
}

docs() {
    checkmuxer begin docs
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'checkmuxer end docs "$?"' EXIT
    {
        uv sync --group docs
        sphinx-build -W -b html docs build/html
        sphinx-build -b doctest docs build/doctest
    } 2>&1 | checkmuxer tee docs
}

docs_fifo() {
    checkmuxer begin --fifo docs-fifo
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    # shellcheck disable=SC2154 # rc is set in the trap itself.
    trap 'rc=$?; exec >&3 2>&4; checkmuxer end docs-fifo "$rc"' EXIT
    exec 3>&1 4>&2 \
        >>"$(checkmuxer fifo docs-fifo stdout)" \
        2>>"$(checkmuxer fifo docs-fifo stderr)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
    sphinx-build -b doctest docs build/doctest
}

docs_eval() {
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
    sphinx-build -b doctest docs build/doctest
}

# Each check runs in a subshell, which scopes its traps and redirects and
# runs its EXIT trap when it ends. set -e is switched back on inside it:
# bash ignores -e in a function called as f || status=1.
[[ $# -gt 0 ]] || set -- lint typecheck test shellcheck \
    docs docs-fifo docs-eval
status=0
for check in "$@"; do
    case "${check}" in
    lint | typecheck) function="${check}" ;;
    test | shellcheck) function="${check}_" ;;
    *) function="${check//-/_}" ;;
    esac
    set +e
    (
        set -e
        "${function}"
    )
    # shellcheck disable=SC2181 # ( ... ) || status=1 would ignore -e in it.
    [[ $? -eq 0 ]] || status=1
    set -e
done
exit "${status}"
