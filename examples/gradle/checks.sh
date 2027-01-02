#!/bin/sh
# Each step of a standard Gradle build as a check run of its own. See
# ../README.md. ./checks.sh runs them all, carrying on after a failure so
# every step reports; ./checks.sh NAME... runs only those, as in
# ./checks.sh test.
# The loop at the end calls the functions by name.
# shellcheck disable=SC2329
set -eu

build() { checkmuxer run --name build -- ./gradlew -q classes testClasses; }
test_() { checkmuxer run --name test -- ./gradlew -q test; }

checkstyle() {
    checkmuxer run --name checkstyle --findings-format sarif --code-scanning \
        --findings-file build/reports/checkstyle/main.sarif -- ./gradlew -q checkstyleMain
}

pmd() {
    checkmuxer run --name pmd --findings-format sarif --code-scanning \
        --findings-file build/reports/pmd/main.sarif.json -- ./gradlew -q pmdMain
}

# assemble builds the jar without running the tests, which ran in test.
package() { checkmuxer run --name package -- ./gradlew -q assemble; }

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
