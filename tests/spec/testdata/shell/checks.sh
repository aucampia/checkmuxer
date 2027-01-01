#!/bin/sh
# Each integration method as a check of its own: ./checks.sh runs them all,
# carrying on after a failure, ./checks.sh NAME... only those. Each check
# runs in a subshell, which scopes its traps and redirects.
# The loop at the end calls the functions by name.
# shellcheck disable=SC2329
set -eu

style() { checkmuxer run --name style -- lint; }

tee_() {
    set -o pipefail
    checkmuxer begin tee
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    # shellcheck disable=SC2154 # rc is set in the trap itself.
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        checkmuxer end tee "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "${BASHPID:-$(exec sh -c '\''echo $PPID'\'')}" ;; esac' EXIT
    {
        prepare
        build
    } 2>&1 | checkmuxer tee tee
}

fifo() {
    checkmuxer begin --fifo fifo
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    # shellcheck disable=SC2154 # rc is set in the trap itself.
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        exec >&3 2>&4; checkmuxer end fifo "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "${BASHPID:-$(exec sh -c '\''echo $PPID'\'')}" ;; esac' EXIT
    exec 3>&1 4>&2 \
        >>"$(checkmuxer fifo fifo stdout)" \
        2>>"$(checkmuxer fifo fifo stderr)"
    prepare
    build
}

eval_() {
    eval "$(checkmuxer begin --fifo --eval eval)"
    prepare
    build
}

[ "$#" -gt 0 ] || set -- style tee fifo eval
status=0
for check in "$@"; do
    case "${check}" in
    style | fifo) function="${check}" ;;
    *) function="${check}_" ;;
    esac
    set +e
    (
        set -e
        "${function}"
    )
    # shellcheck disable=SC2181 # ( ... ) || status=1 would ignore -e in it.
    [ "$?" -eq 0 ] || status=1
    set -e
done
exit "${status}"
