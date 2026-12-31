#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
pin=$(cat "$here/buck2.rev")
if [[ $# -gt 1 ]]; then
    echo "usage: bash dice/compare/compare.sh [path-to-buck2]" >&2
    exit 2
fi
if [[ $# -eq 1 ]]; then
    buck=$(cd "$1" && pwd)
    actual=$(git -C "$buck" rev-parse HEAD)
    dirty=$(git -C "$buck" status --porcelain)
    if [[ $actual != "$pin" || -n $dirty ]]; then
        echo "Expected a clean Buck2 checkout at $pin, got $actual" >&2
        exit 1
    fi
    echo "Comparing with Buck2 $pin"
fi

cd "$here/../.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export LC_ALL=C
# Both modes use the same inventories. A Go test can cover several Rust
# cases, but each Rust case must have exactly one row in its own table.
check_inventory() {
    local table=$1 column=$2 runtime=${3:-0}
    grep -Fq "/buck2/tree/$pin/" "$table" || {
        echo "Review $table for Buck2 $pin" >&2
        exit 1
    }
    awk -F'|' -v runtime="$runtime" -v col="$column" -v names="$tmp/go-cases" '
        /^\| Rust (test|case) \|/ { next }
        /^\|---/ { rows = 1; next }
        /^$/ { rows = 0 }
        rows || /^[[:space:]]*\|/ {
            gap = runtime && $3 == " Rust-only "
            if (NF != col+2 || $1 != "" || $NF != "" ||
                $2 !~ /^ `[[:alnum:]_]+(::[[:alnum:]_]+)+` $/ || seen[$2]++ ||
                (col == 4 && !gap && $3 != " Match ") ||
                (gap ? $col != " — " : $col !~ /^ `Test[[:alnum:]_]+` $/) || $(col+1) !~ /^ [^[:space:]]/) {
                print "Invalid or duplicate mapping in " FILENAME ": " $0 > "/dev/stderr"
                exit 1
            }
            print substr($2, 3, length($2)-4)
            if (!gap) print substr($col, 3, length($col)-4) >> names
        }
    ' "$table" | sort
}
check_inventory "$here/unit-tests.md" 4 > "$tmp/inventory"
check_inventory "$here/core-tests.md" 3 > "$tmp/core-cases"
check_inventory "$here/runtime-tests.md" 4 1 > "$tmp/runtime-cases"
test -s "$tmp/runtime-cases" && test -s "$tmp/inventory" && test -s "$tmp/core-cases" || {
    echo "Empty DICE inventory" >&2
    exit 1
}
if ! go test -v -count=1 ./dice > "$tmp/go-results"; then
    cat "$tmp/go-results" >&2
    exit 1
fi
awk '
    NR == FNR { required[$1] = 1; next }
    /^[[:space:]]*--- SKIP: Test/ {
        split($3, path, "/")
        if (path[1] in required) {
            print "Skipped Go counterpart: " $3 > "/dev/stderr"
            missing = 1
        }
    }
    /^--- PASS: Test/ && ($3 in required) { required[$3] = 0 }
    END {
        for (name in required) if (required[name]) {
            print "Go counterpart did not run and pass: " name > "/dev/stderr"
            missing = 1
        }
        exit missing
    }
' "$tmp/go-cases" "$tmp/go-results"
drivers=(history counts)
overlap="$here/testdata/overlap/main_test.go"
if [[ $# -eq 0 ]]; then
    for driver in "${drivers[@]}"; do
        go run "$here/testdata/$driver/main.go"
    done
    go test -count=1 -v "$overlap"
    exit
fi

(
    cd "$buck"
    # Resolve the actual artifacts built for dice_tests, even when several
    # profiles or different revisions share the Cargo target directory.
    cargo test --locked -p dice_tests --message-format=json-render-diagnostics |
        tee "$tmp/report" | sed '/^{/d'
    grep '^{' "$tmp/report" > "$tmp/artifacts"
    # Rust appends "- should panic" to expected panics. Require the
    # success suffix and compare the complete lists, including duplicates.
    passed() {
        awk '
            $1 == "test" && $2 != "result:" {
                if ($(NF-1) != "..." || $NF != "ok") {
                    print "Rust case did not pass: " $0 > "/dev/stderr"
                    exit 1
                }
                print $2
            }
        ' "$1" | sort
    }
    passed "$tmp/report" > "$tmp/upstream"
    diff -u "$tmp/inventory" "$tmp/upstream"
    cargo test --locked -p dice_core --lib | tee "$tmp/core-report"
    passed "$tmp/core-report" > "$tmp/core-upstream"
    diff -u "$tmp/core-cases" "$tmp/core-upstream"
    cargo test --locked -p dice --lib | tee "$tmp/runtime-report"
    passed "$tmp/runtime-report" > "$tmp/runtime-upstream"
    diff -u "$tmp/runtime-cases" "$tmp/runtime-upstream"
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
