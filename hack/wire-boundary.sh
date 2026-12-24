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

# A generated wire type is not an internal type, and the mapping between them
# is written by hand. A field the mapping forgets does not fail to compile: it
# stays zero, the engine runs, and the value is simply absent.
#
# That shipped. RunInput.Version crossed the wire into both compute engines
# and neither handler copied it, so every binary in the v0.45.1 release was
# stamped by git describe instead of by the version the pipeline decided.
# The release said v0.45.1 and the binaries inside it said v0.44.5-6-gcb456c5.
#
# So: a field the generated type carries and the internal type also carries
# must appear in the handler that maps between them.

fail=0

for dir in cmd/ci-*; do
    handlers="$dir/handlers.go"
    spec="$dir/zz_generated.spec.go"

    [ -f "$handlers" ] && [ -f "$spec" ] || continue

    # Only engines that map a RunInput at all.
    grep -q 'citypes.RunInput{' "$handlers" || continue

    for field in Revision Version Stage Substage Root; do
        grep -q "	$field string" "$spec" || continue

        if ! grep -qE "$field: *in\.$field" "$handlers"; then
            echo "$handlers drops $field: the wire carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a zero value at runtime." >&2
            fail=1
        fi
    done

    # Sync is a bool, so the string loop above cannot see it. Same defect
    # class: dropped at the boundary it is a zero value, and a substage that
    # declared sync: true builds against a workspace nothing converged.
    for field in Sync; do
        grep -qE "	$field +bool" "$spec" || continue

        if ! grep -qE "$field: *in\.$field" "$handlers"; then
            echo "$handlers drops $field: the wire carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a zero value at runtime." >&2
            fail=1
        fi
    done

    # RepoCheckout is nested inside RunInput, so the loop above cannot see it:
    # its fields are on another type and not all of them are strings. The
    # checkout list is what carries the needs graph, and a dropped Needs makes
    # every repo build in list order - which looks exactly like a workspace
    # that declared no dependencies.
    grep -q 'citypes.RepoCheckout{' "$handlers" || continue

    for field in Name Path Sha Needs; do
        grep -qE "	$field \[?\]?string" "$spec" || continue

        # SHA is the internal spelling of the generated Sha. Only the
        # capitalisation differs; it is still one field to one field.
        internal="$field"
        if [ "$field" = "Sha" ]; then
            internal="SHA"
        fi

        if ! grep -qE "$internal: *r\.$field" "$handlers"; then
            echo "$handlers drops RepoCheckout.$field: the wire carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a zero value at runtime." >&2
            fail=1
        fi
    done
done

# The manager engines answer outward, so the mapping runs the other way and
# the loops above cannot see it. Changed is one bool and it decides whether a
# run stops: dropped, the pipeline converges its own resources, measures the
# tree it just rewrote, and mints a dirty revision the release then refuses.
# That shipped, and it read as a broken release rather than a dropped field.
for dir in cmd/ci-*; do
    handlers="$dir/handlers.go"
    spec="$dir/zz_generated.spec.go"

    [ -f "$handlers" ] && [ -f "$spec" ] || continue

    grep -q 'ReconcileOutput{' "$handlers" || continue

    for field in Changed Published; do
        grep -q "	$field bool" "$spec" || continue

        if ! grep -qE "$field: *out\.$field" "$handlers"; then
            echo "$handlers drops ReconcileOutput.$field: the internal type carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a zero value at runtime." >&2
            fail=1
        fi
    done

    # The inward half. DryRun dropped is a plan that writes, which is the
    # worst failure this whole surface has; Force dropped is a secret nobody
    # can rotate. Both are bools, so both are silent.
    for field in DryRun Force; do
        grep -q "	$field bool" "$spec" || continue

        if ! grep -qE "$field: *in\.$field" "$handlers"; then
            echo "$handlers drops ReconcileInput.$field: the wire carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a zero value at runtime." >&2
            fail=1
        fi
    done

    # CommitPrefix dropped is a settle that commits under the default prefix
    # while the release decision looks for the one the pipeline declared:
    # every converge push then scores by the vocabulary, or fails it.
    for field in CommitPrefix; do
        grep -q "	$field string" "$spec" || continue

        if ! grep -qE "$field: *in\.$field" "$handlers"; then
            echo "$handlers drops ReconcileInput.$field: the wire carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a zero value at runtime." >&2
            fail=1
        fi
    done
done

# The stage names ride the declare call for the one engine that renders
# jobs from them. Dropped, a phased workflow renders one stages job and
# every jobs: substage declaration is silently a lie.
for dir in cmd/ci-compute-*; do
    handlers="$dir/handlers.go"
    spec="$dir/zz_generated.spec.go"

    [ -f "$handlers" ] && [ -f "$spec" ] || continue

    grep -q 'ctrl.Declare(in.Spec, in.Root' "$handlers" || continue
    grep -q "	Stages \[\]DeclaredStage" "$spec" || continue

    if ! grep -qE "in\.Stages" "$handlers"; then
        echo "$handlers drops DeclareInput.Stages: the wire carries it and the mapping does not copy it." >&2
        echo "  A missing field here is not a compile error, it is one stages job at runtime." >&2
        fail=1
    fi

    # A substage's needs ride the same declare call. Dropped, every
    # substage job renders without the edges the pipeline declared and two
    # writes that must not race run at the same time - which is the exact
    # defect needs: exists to remove.
    grep -q "citypes.DeclaredSubstage{" "$handlers" || continue

    # Uses dropped is a stage job that brings back everything, which reads
    # exactly like a substage that declared nothing.
    for field in Needs Uses; do
        grep -qE "	$field \[\]string" "$spec" || continue

        if ! grep -qE "$field: *sub\.$field" "$handlers"; then
            echo "$handlers drops DeclaredSubstage.$field: the wire carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a substage that runs before what it needs." >&2
            fail=1
        fi
    done

    # The pipeline's repos ride the same call, for a cache keyed on them.
    # Dropped, a key over no repos is a key over nothing, and every job
    # of every run shares one cache entry.
    grep -q "	Repos \[\]DeclaredRepo" "$spec" || continue

    # The run input carries repos of its own (the checkouts), so the match
    # is the declare call itself carrying them, on one line.
    if ! grep -qE "ctrl\.Declare\(.*in\.Repos" "$handlers"; then
        echo "$handlers drops DeclareInput.Repos: the wire carries it and the mapping does not copy it." >&2
        echo "  A missing field here is not a compile error, it is one cache key for every run." >&2
        fail=1
    fi
done

# A target is an executable and its arguments, both carried by the wire.
# Binary dropped is a target that cannot run; Args dropped is a target that
# runs its binary with nothing, which for most binaries prints usage and
# exits 0 - a green run that did no work.
for dir in cmd/ci-compute-*; do
    handlers="$dir/handlers.go"
    spec="$dir/zz_generated.spec.go"

    [ -f "$handlers" ] && [ -f "$spec" ] || continue

    grep -q 'citypes.Target{' "$handlers" || continue

    for field in Binary Args; do
        grep -qE "	$field +(\[\])?string" "$spec" || continue

        if ! grep -qE "$field: *t\.$field" "$handlers"; then
            echo "$handlers drops Target.$field: the wire carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a target that runs nothing." >&2
            fail=1
        fi
    done
done

# The artifact engines answer outward too. Index is the staged distribution
# index the core records beside the release; dropped, the next run cannot
# say whether the bytes it built are the bytes already shipped, and every
# rerun releases again.
for dir in cmd/ci-artifact-*; do
    handlers="$dir/handlers.go"
    spec="$dir/zz_generated.spec.go"

    [ -f "$handlers" ] && [ -f "$spec" ] || continue

    grep -q 'ArtifactOutput{' "$handlers" || continue

    for field in Index; do
        grep -q "	$field string" "$spec" || continue

        if ! grep -qE "$field: *out\.$field" "$handlers"; then
            echo "$handlers drops ArtifactOutput.$field: the internal type carries it and the mapping does not copy it." >&2
            echo "  A missing field here is not a compile error, it is a zero value at runtime." >&2
            fail=1
        fi
    done
done

if [ "$fail" -eq 0 ]; then
    echo "every engine copies the fields its wire type carries into the internal one"
fi

exit "$fail"
