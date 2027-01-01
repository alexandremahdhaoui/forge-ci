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

fail=0

FILES=$(find cmd internal pkg -name '*.go' ! -name '*_test.go' ! -path 'internal/mocks/*' ! -name 'zz_generated*')
FILES="$FILES $(find test/live -name '*.go' 2>/dev/null || true)"

BANNED="golden-rust golden-go golden-python golden-typescript poe-wayfinder opends gamesync cargo rustc pnpm npm uv pytest clippy oapi-codegen mockery"

for word in $BANNED; do
    hits=$(grep -rniF "$word" $FILES cmd/*/spec.yaml cmd/*/docs/*.md 2>/dev/null || true)

    if [ -n "$hits" ]; then
        echo "forge-ci must not know about \"$word\". It orchestrates forge, it does not know what forge builds." >&2
        echo "$hits" >&2
        fail=1
    fi
done

latest_hits=$(grep -rn "@latest" $FILES || true)
if [ -n "$latest_hits" ]; then
    echo "forge-ci must never float to @latest; a go run carries a pinned version." >&2
    echo "$latest_hits" >&2
    fail=1
fi

platform_classes='
runner-label     ubuntu-latest                  cmd/ci-compute-github/ cmd/ci-manager-github/ internal/controller/workflowcontroller/workflowcontroller.go internal/controller/triggercontroller/notify.go
action-pin       actions/[a-z-]*@v[0-9]         cmd/ci-compute-github/ internal/controller/workflowcontroller/workflowcontroller.go
github-api-host  api\.github\.com               cmd/ci-compute-github/ cmd/ci-manager-github/ cmd/ci-artifact-release/ cmd/ci-artifact-container/ cmd/ci-trigger-watch/ internal/adapter/githubadapter/ internal/controller/triggercontroller/notify.go internal/controller/workflowcontroller/workflowcontroller.go
upload-host      uploads\.github\.com           cmd/ci-artifact-release/ internal/adapter/githubadapter/
token-name       GITHUB_TOKEN                   cmd/ci-compute-github/ cmd/ci-manager-github/ cmd/ci-artifact-release/ cmd/ci-artifact-container/ cmd/ci-trigger-watch/ internal/adapter/githubadapter/ internal/adapter/containeradapter/ internal/controller/managercontroller/githubrealizer.go internal/controller/workflowcontroller/ internal/controller/triggercontroller/notify.go internal/driver/clidriver/clidriver.go
state-path       \.forge-ci/                    pkg/citypes/citypes.go
semver-regexp    \^v\(0\|\[1-9\]\\d\*\)\\\.\(0\|   pkg/citypes/citypes.go
dirty-suffix     "-dirty"                       pkg/citypes/citypes.go
'

printf '%s\n' "$platform_classes" | while read -r class pattern allowed; do
    [ -n "$class" ] || continue

    hits=$(grep -rnE -- "$pattern" $FILES || true)
    [ -n "$hits" ] || continue

    printf '%s\n' "$hits" | while IFS= read -r hit; do
        file=${hit%%:*}
        ok=0

        for prefix in $allowed; do
            case "$file" in
                "$prefix"*) ok=1 ;;
            esac
        done

        if [ "$ok" -eq 0 ]; then
            echo "$hit" >&2
            echo "  ^ a $class literal outside the engines that adapt it; declare it on a spec or read the shared constant" >&2
            echo "class-violation" >> "${TMPDIR:-/tmp}/no-hardcoding.$$"
        fi
    done
done

if [ -s "${TMPDIR:-/tmp}/no-hardcoding.$$" ]; then
    fail=1
fi

rm -f "${TMPDIR:-/tmp}/no-hardcoding.$$"

if [ "$fail" -eq 0 ]; then
    echo "forge-ci names no project, no language toolchain, no floating version, and no platform word outside the engines that adapt it"
fi

exit "$fail"
