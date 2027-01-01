#!/usr/bin/env bash
# The code docs/tools/bash.md and docs/integration.md show, between their
# snippet markers. See tasks/doc-examples.yml to run it.
# Kept up here, out of the snippets: rc is set in docs_fifo's EXIT trap
# itself (SC2154), the loop calls the functions by name (SC2329), and
# ( ... ) || status=1 would ignore -e in the subshell (SC2181).
# shellcheck disable=SC2154,SC2329,SC2181
# The traps and set -e below need bash 4.4 or newer.
if ((BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4))); then
    echo "bash 4.4 or newer is needed, this is ${BASH_VERSION}" >&2
    exit 1
fi

# begin-snippet: wrap
set -Eeuo pipefail

lint() { checkmuxer run --name lint -- ruff check .; }
test_() { checkmuxer run --name test -- pytest tests; }
shellcheck_() {
    checkmuxer run --name shellcheck -- bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
}

run_checks() {
    local check status=0
    for check in "$@"; do
        set +e
        (
            set -e
            "${check}"
        )
        [[ $? -eq 0 ]] || status=1
        set -e
    done
    return "${status}"
}
# end-snippet

# begin-snippet: bracket-tee
docs_tee() {
    checkmuxer begin docs-tee
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        checkmuxer end docs-tee "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    {
        uv sync --group docs
        sphinx-build -W -b html docs build/html
    } 2>&1 | checkmuxer tee docs-tee
}
# end-snippet

# begin-snippet: redirect-exec
docs_fifo() {
    checkmuxer begin --fifo docs-fifo
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        exec >&3 2>&4; checkmuxer end docs-fifo "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    exec 3>&1 4>&2 \
        >>"$(checkmuxer fifo docs-fifo stdout)" \
        2>>"$(checkmuxer fifo docs-fifo stderr)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
}
# end-snippet

# begin-snippet: redirect-eval
docs_eval() {
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
}
# end-snippet

# begin-snippet: findings
workflows() {
    checkmuxer begin workflows
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        checkmuxer end workflows "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    uv sync --group lint 2>&1 | checkmuxer tee workflows
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows
}

workflows_fifo() {
    checkmuxer begin --fifo workflows-fifo
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        exec >&3 2>&4; checkmuxer end workflows-fifo "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    exec 3>&1 4>&2 \
        >>"$(checkmuxer fifo workflows-fifo stdout)" \
        2>>"$(checkmuxer fifo workflows-fifo stderr)"
    uv sync --group lint
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-fifo
}

workflows_eval() {
    eval "$(checkmuxer begin --fifo --eval workflows-eval)"
    uv sync --group lint
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval
}
# end-snippet

# begin-snippet: report
workflows_report() {
    zizmor --format sarif .github/workflows >report.sarif
    checkmuxer findings --format sarif --file report.sarif workflows-report
}
# end-snippet

run_checks lint test_ shellcheck_ docs_tee docs_fifo docs_eval \
    workflows workflows_fifo workflows_eval workflows_report
