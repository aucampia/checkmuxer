#!/usr/bin/env bash
# The install step of action.yml. Composite steps on macOS runners get
# /bin/bash 3.2, so this script has to run with it.
set -Eeuo pipefail

repo=aucampia/checkmuxer

fail() {
    printf '::error::%s\n' "$1" >&2
    exit 1
}

version_pattern='^v?([0-9]+\.[0-9]+\.[0-9]+)$'
[[ ${INPUT_VERSION} =~ ${version_pattern} ]] ||
    fail "version has to be an exact release, such as 0.2.0 or v0.2.0, not $(printf '%q' "${INPUT_VERSION}")"
version="${BASH_REMATCH[1]}"
tag="v${version}"

case "${RUNNER_OS}/${RUNNER_ARCH}" in
Linux/X64) platform=linux_amd64 ;;
Linux/ARM64) platform=linux_arm64 ;;
macOS/X64) platform=darwin_amd64 ;;
macOS/ARM64) platform=darwin_arm64 ;;
*) fail "checkmuxer supports Linux and macOS runners, on X64 and ARM64, not ${RUNNER_OS} on ${RUNNER_ARCH}" ;;
esac

[[ -n ${GH_TOKEN} ]] ||
    fail "pass a github.com token in the token input, which has no default outside github.com"

command -v gh >/dev/null ||
    fail "the GitHub CLI, gh, is needed to download and verify checkmuxer, and isn't on PATH"

dir="$(mktemp -d "${RUNNER_TEMP}/checkmuxer.XXXXXX")"
archive="checkmuxer_${version}_${platform}.tar.gz"

attempt=1
until gh release download "${tag}" --repo "${repo}" --pattern "${archive}" --dir "${dir}" --clobber; do
    [[ ${attempt} -lt 4 ]] || fail "downloading ${archive} of ${tag} failed ${attempt} times"
    sleep "$((attempt * 5))"
    attempt="$((attempt + 1))"
done

# The source ref refuses an archive that the release workflow built from a
# branch other than main.
gh attestation verify "${dir}/${archive}" \
    --repo "${repo}" \
    --signer-workflow "${repo}/.github/workflows/release.yml" \
    --source-ref refs/heads/main ||
    fail "the attestation of ${archive} couldn't be verified"

mkdir "${dir}/bin"
tar -xzf "${dir}/${archive}" -C "${dir}/bin" checkmuxer
binary="${dir}/bin/checkmuxer"

# The attestation doesn't say which release an archive belongs to.
got="$("${binary}" --version)"
[[ ${got} == "${tag}" ]] || fail "the binary's version is ${got}, not ${tag}"

printf '%s\n' "${dir}/bin" >>"${GITHUB_PATH}"
printf 'version=%s\npath=%s\n' "${tag}" "${binary}" >>"${GITHUB_OUTPUT}"
