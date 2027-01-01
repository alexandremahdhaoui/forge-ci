#!/bin/sh

# Copyright 2026 Alexandre Mahdhaoui
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

set -eu

FLOOR="${1:-90}"
OUT="${2:-tmp/coverage.out}"
PACKAGE_FLOOR="${3:-77}"

mkdir -p "$(dirname "$OUT")"

PKGS=$(go list ./internal/... ./pkg/... | grep -v '/internal/mocks/' | paste -sd, -)

go test -tags "integration e2e" -timeout 15m -coverpkg="$PKGS" -coverprofile="$OUT.raw" ./... > "$OUT.log" 2>&1 || {
    cat "$OUT.log" >&2
    exit 1
}

grep -v '/internal/mocks/' "$OUT.raw" > "$OUT"

TOTAL=$(go tool cover -func="$OUT" | awk '/^total:/ {gsub(/%/,"",$3); print $3}')

echo "coverage ${TOTAL}% against a floor of ${FLOOR}%"

awk -v total="$TOTAL" -v floor="$FLOOR" 'BEGIN { exit (total + 0 >= floor + 0) ? 0 : 1 }' || {
    echo "coverage ${TOTAL}% is below the floor of ${FLOOR}%" >&2
    go tool cover -func="$OUT" | awk '$3 != "100.0%"' >&2
    exit 1
}

PER_PACKAGE=$(awk 'NR > 1 {
    statements[$1] = $2
    if ($3 + 0 > 0) hit[$1] = 1
}
END {
    for (block in statements) {
        n = split(block, part, "/")
        pkg = part[1]
        for (i = 2; i < n; i++) pkg = pkg "/" part[i]
        total[pkg] += statements[block]
        if (block in hit) covered[pkg] += statements[block]
    }
    for (pkg in total) {
        exact = 100 * covered[pkg] / total[pkg]
        printf "%s %.1f %.17g\n", pkg, exact, exact
    }
}' "$OUT" | sort)

printf '%s\n' "$PER_PACKAGE" | awk '{ print $1, $2 }'

BELOW=$(printf '%s\n' "$PER_PACKAGE" | awk -v floor="$PACKAGE_FLOOR" '
    $3 + 0 < floor + 0 { print $1, $2 }')

if [ -n "$BELOW" ]; then
    echo "these packages are below the per package floor of ${PACKAGE_FLOOR}%:" >&2
    printf '%s\n' "$BELOW" >&2
    exit 1
fi

echo "every package clears ${PACKAGE_FLOOR}%, and that floor ratchets up and never down"
