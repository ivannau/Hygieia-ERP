#!/usr/bin/env bash
# Model-checks the TLA+ specifications. The tool is pinned by version and
# SHA-256 so a compromised download cannot silently change the verifier.
set -euo pipefail

TLA_VERSION="1.7.4"
TLA_SHA256="936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"
TLA_URL="https://github.com/tlaplus/tlaplus/releases/download/v${TLA_VERSION}/tla2tools.jar"

cd "$(dirname "$0")/.."
CACHE="${TLA_CACHE:-bin}"
JAR="${CACHE}/tla2tools.jar"

if ! command -v java >/dev/null 2>&1; then
    echo "specs: a Java runtime (17 or newer) is required for TLA+" >&2
    exit 1
fi

mkdir -p "$CACHE"
if [ ! -f "$JAR" ]; then
    echo "specs: fetching tla2tools ${TLA_VERSION}"
    tmp="${JAR}.tmp.$$"
    curl -fsSL --max-time 180 -o "$tmp" "$TLA_URL"
    actual="$(shasum -a 256 "$tmp" | awk '{print $1}')"
    if [ "$actual" != "$TLA_SHA256" ]; then
        rm -f "$tmp"
        echo "specs: checksum mismatch: got ${actual}, want ${TLA_SHA256}" >&2
        exit 1
    fi
    mv "$tmp" "$JAR"
fi

run_pass() {
    local cfg="$1" spec="$2"
    echo "specs: verifying ${spec} with ${cfg}"
    java -XX:+UseParallelGC -cp "$JAR" tlc2.TLC -cleanup -workers 1 -config "$cfg" "$spec"
}

run_expected_violation() {
    local cfg="$1" spec="$2" invariant="$3"
    echo "specs: expecting ${invariant} to be violated by ${cfg}"
    set +e
    output="$(java -XX:+UseParallelGC -cp "$JAR" tlc2.TLC -cleanup -workers 1 -config "$cfg" "$spec" 2>&1)"
    status=$?
    set -e
    if [ "$status" -eq 0 ]; then
        echo "specs: ${cfg} passed but must violate ${invariant}; the model is vacuous" >&2
        exit 1
    fi
    if ! printf '%s\n' "$output" | grep -q "Invariant ${invariant} is violated"; then
        printf '%s\n' "$output" | tail -20 >&2
        echo "specs: ${cfg} failed for a reason other than ${invariant}" >&2
        exit 1
    fi
    echo "specs: ${invariant} violated as expected"
}

run_pass specs/LedgerAtomic.cfg specs/Ledger.tla
run_pass specs/Invoice.cfg specs/Invoice.tla
run_pass specs/StockAtomic.cfg specs/Stock.tla
run_pass specs/Outbox.cfg specs/Outbox.tla
run_expected_violation specs/LedgerStale.cfg specs/Ledger.tla NoPostAfterClose
run_expected_violation specs/InvoiceStale.cfg specs/Invoice.tla PaidWithinTotal
run_expected_violation specs/StockStale.cfg specs/Stock.tla NoNegative
run_expected_violation specs/OutboxDup.cfg specs/Outbox.tla AppliedOnce

echo "specs: all models checked"
