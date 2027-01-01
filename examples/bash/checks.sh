#!/usr/bin/env bash
# Every way of using checkmuxer from a bash script. See ../README.md.
# ./checks.sh runs every check, carrying on after a failure so every check
# reports; ./checks.sh NAME... runs only those, as in
# ./checks.sh docs-eval.
# The loop at the end calls the functions by name.
# shellcheck disable=SC2329
set -Eeuo pipefail

# --eval and set -e below need bash 4.4 or newer.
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
    eval "$(checkmuxer begin --eval docs)"
    {
        uv sync --group docs
        sphinx-build -W -b html docs build/html
        sphinx-build -b doctest docs build/doctest
    } 2>&1 | checkmuxer tee docs
}

docs_eval() {
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
    sphinx-build -b doctest docs build/doctest
}

workflows() {
    eval "$(checkmuxer begin --eval workflows)"
    uv sync --group lint 2>&1 | checkmuxer tee workflows
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows
}

workflows_eval() {
    eval "$(checkmuxer begin --fifo --eval workflows-eval)"
    uv sync --group lint
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval
}

# Each check runs in a subshell, which scopes its traps and redirects and
# runs its EXIT trap when it ends. set -e is switched back on inside it:
# bash ignores -e in a function called as f || status=1.
[[ $# -gt 0 ]] || set -- lint typecheck test shellcheck \
    docs docs-eval workflows workflows-eval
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
    if [[ $? -ne 0 ]]; then
        echo "${check} failed" >&2
        status=1
    fi
    set -e
done
exit "${status}"
