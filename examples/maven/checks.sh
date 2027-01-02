#!/bin/sh
# Each step of a standard Maven build as a check run of its own. See
# ../README.md. ./checks.sh runs them all, carrying on after a failure so
# every step reports; ./checks.sh NAME... runs only those, as in
# ./checks.sh test.
# The loop at the end calls the functions by name.
# shellcheck disable=SC2329
set -eu

build() { checkmuxer run --name build -- mvn -B -q compile; }
test_() { checkmuxer run --name test -- mvn -B -q test; }

checkstyle() {
    checkmuxer run --name checkstyle --findings-format sarif --code-scanning \
        --findings-file target/checkstyle-result.sarif -- mvn -B -q checkstyle:check
}

pmd() {
    checkmuxer run --name pmd --findings-format sarif --code-scanning \
        --findings-file target/pmd.sarif.json -- mvn -B -q pmd:check
}

# The tests ran in test, so package skips them.
package() { checkmuxer run --name package -- mvn -B -q package -DskipTests; }

[ "$#" -gt 0 ] || set -- build test checkstyle pmd package
status=0
for check in "$@"; do
    case "${check}" in
    test) function=test_ ;;
    *) function="${check}" ;;
    esac
    "${function}" || {
        echo "${check} failed" >&2
        status=1
    }
done
exit "${status}"
