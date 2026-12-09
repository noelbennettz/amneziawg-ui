#!/usr/bin/env bash
# check-licences.sh - the licence gate for every Go dependency the panel and
# its frontend are compiled from.
#
# The allowlist is strict: Apache-2.0, BSD-2-Clause, BSD-3-Clause, ISC, MIT.
# Anything else fails, so a dependency that arrives with a copyleft licence stops
# the build instead of shipping quietly.
#
# Usage: scripts/check-licences.sh
#   GO_LICENSES  path to the binary (default: go-licenses on PATH, then
#                "$(go env GOPATH)/bin/go-licenses")
set -euo pipefail

repo_root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
cd "$repo_root"

# The project's own packages are ignored: the panel is AGPL-3.0, which is not on
# the list because the list is about what the panel links, not what it is.
own_modules=(amneziawg-web-ui)

allowed_licences='Apache-2.0,BSD-2-Clause,BSD-3-Clause,ISC,MIT'

bin=${GO_LICENSES:-}
if [ -z "$bin" ]; then
    if command -v go-licenses >/dev/null 2>&1; then
        bin=$(command -v go-licenses)
    else
        bin="$(go env GOPATH)/bin/go-licenses"
    fi
fi
if [ ! -x "$bin" ]; then
    echo "check-licences: go-licenses not found at $bin" >&2
    echo "  install it with: go install github.com/google/go-licenses/v2@${GO_LICENSES_VERSION:-v2.0.1}" >&2
    exit 1
fi

fail=0
note() { printf '%s\n' "$*" >&2; }

# strict_check <module dir> <own package prefix>: the allowlist.
strict_check() {
    local dir=$1 prefix=$2
    local args=(check ./... --allowed_licenses="$allowed_licences" --ignore "$prefix")
    if ! ( cd "$dir" && "$bin" "${args[@]}" ); then
        note "check-licences: $dir links a dependency outside $allowed_licences"
        fail=1
    fi
}

strict_check . "${own_modules[0]}"

# The inventory, so a reviewer can see what changed without reading go.sum.
echo "== server dependencies =="
"$bin" report ./... 2>/dev/null | grep -v -E "^(${own_modules[0]}),"

exit "$fail"
