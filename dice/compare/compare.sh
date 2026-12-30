#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
if [[ $# -gt 1 ]]; then
    echo "usage: bash dice/compare/compare.sh [path-to-buck2]" >&2
    exit 2
fi
if [[ $# -eq 1 ]]; then
    buck=$(cd "$1" && pwd)
    pin=$(cat "$here/buck2.rev")
    actual=$(git -C "$buck" rev-parse HEAD)
    dirty=$(git -C "$buck" status --porcelain)
    if [[ $actual != "$pin" || -n $dirty ]]; then
        echo "Expected a clean Buck2 checkout at $pin, got $actual" >&2
        exit 1
    fi
    echo "Comparing with Buck2 $pin"
fi

cd "$here/../.."
drivers=(history counts)
overlap="$here/testdata/overlap/main_test.go"
if [[ $# -eq 0 ]]; then
    go test -count=1 ./dice -run '^TestBuck2'
    for driver in "${drivers[@]}"; do
        go run "$here/testdata/$driver/main.go"
    done
    go test -count=1 -v "$overlap"
    exit
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export LC_ALL=C
# Require the inventory to account for every upstream case. Run all
# referenced Go tests, including partial counterparts outside TestBuck2.
inventory="$here/unit-tests.md"
core="$here/core-tests.md"
for table in "$inventory" "$core"; do
    grep -Fq "/buck2/tree/$pin/" "$table" || {
        echo "Review $table for Buck2 $pin" >&2
        exit 1
    }
done
awk -F'`' '/^\| `/ {print $2}' "$inventory" | sort > "$tmp/inventory"
awk -F'`' '/^\| `/ {print "tests::" $2}' "$core" > "$tmp/core-cases"
grep -hoE '`Test[A-Za-z0-9_]+`' "$inventory" "$core" | tr -d '`' | sort -u > "$tmp/go-cases"
if ! go test -json -count=1 ./dice > "$tmp/go-results"; then
    jq -r '.Output // empty' "$tmp/go-results" >&2
    exit 1
fi
jq -r 'select(.Action=="pass" and .Test) | .Test' "$tmp/go-results" > "$tmp/go-list"
while read -r name; do
    grep -Fxq "$name" "$tmp/go-list" || {
        echo "Go counterpart did not run and pass: $name" >&2
        exit 1
    }
done < "$tmp/go-cases"
(
    cd "$buck"
    # Resolve the actual artifacts built for dice_tests, even when several
    # profiles or different revisions share the Cargo target directory.
    cargo test --locked -p dice_tests --message-format=json-render-diagnostics |
        tee "$tmp/report" | sed '/^{/d'
    grep '^{' "$tmp/report" > "$tmp/artifacts"
    awk '$1 == "test" && $3 == "..." && $4 == "ok" {print $2}' "$tmp/report" |
        sort > "$tmp/upstream"
    diff -u "$tmp/inventory" "$tmp/upstream"
    # The core inventory covers selected cases. Require each to run and
    # pass, while allowing the upstream library to have additional tests.
    cargo test --locked -p dice_core --lib | tee "$tmp/core-report"
    while read -r name; do
        grep -Fxq "test $name ... ok" "$tmp/core-report" || {
            echo "Missing or skipped Buck2 core test $name" >&2
            exit 1
        }
    done < "$tmp/core-cases"
    args=()
    for name in allocative async_trait derive_more dice dice_futures pagable tokio; do
        file=$(jq -ers --arg name "$name" '
            [.[] | select(.reason=="compiler-artifact" and .target.name==$name)
             | .filenames[] | select(test("[.](rlib|dylib|so)$"))] | unique |
            if length==1 then .[0] else error("ambiguous or missing "+$name) end
        ' "$tmp/artifacts")
        if [[ $name == dice ]]; then
            deps=$(dirname "$file")
        fi
        args+=(--extern "$name=$file")
    done
    for driver in "${drivers[@]}" overlap; do
        rustc --edition 2024 --cfg tokio_unstable -L "dependency=$deps" \
            "${args[@]}" "$here/testdata/$driver.rs" -o "$tmp/$driver"
    done
)
for driver in "${drivers[@]}"; do
    go run "$here/testdata/$driver/main.go" "$tmp/$driver"
done
go test -count=1 -v "$overlap" -args -rust "$tmp/overlap"
