#!/usr/bin/env bash
# End-to-end test for the beancheck binary.
set -uo pipefail

if [[ $# -lt 1 ]]; then
  echo "usage: $0 <beancheck-binary>" >&2
  exit 2
fi

bin="$(pwd)/$1"
tmp="$(mktemp -d "${TEST_TMPDIR:-/tmp}/beancheck.XXXXXX")"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# Fixture 1: clean ledger — every posting balances, every account opened.
good="$tmp/good.beancount"
cat >"$good" <<'EOF'
option "title" "Good"
option "operating_currency" "USD"

2024-01-01 open Assets:Cash    USD
2024-01-01 open Income:Salary  USD

2024-01-10 * "Paycheck"
  Assets:Cash      1000.00 USD
  Income:Salary   -1000.00 USD
EOF

# Fixture 2: bad ledger — an unbalanced transaction.
bad="$tmp/bad.beancount"
cat >"$bad" <<'EOF'
option "title" "Bad"
option "operating_currency" "USD"

2024-01-01 open Assets:Cash    USD
2024-01-01 open Income:Salary  USD

2024-01-10 * "Oops"
  Assets:Cash      1000.00 USD
  Income:Salary    -999.00 USD
EOF

# Fixture 3: clean ledger that exercises a 25+ char fictional commodity
# symbol. Regression coverage for the removal of the 24-char cap in
# isCurrency: the parser → lower → balance pipeline must accept long
# uppercase commodities end-to-end.
longcom="$tmp/longcom.beancount"
cat >"$longcom" <<'EOF'
option "title" "Long Commodity"
option "operating_currency" "USD"

2024-01-01 commodity BIG_COMMODITY_FOR_TEST_30A
2024-01-01 open Assets:Brokerage  BIG_COMMODITY_FOR_TEST_30A
2024-01-01 open Equity:Opening    BIG_COMMODITY_FOR_TEST_30A

2024-01-02 price BIG_COMMODITY_FOR_TEST_30A 1.00 USD

2024-01-10 * "Initial position"
  Assets:Brokerage    10 BIG_COMMODITY_FOR_TEST_30A
  Equity:Opening     -10 BIG_COMMODITY_FOR_TEST_30A
EOF

# Fixture 4: clean ledger that exercises trailing #tag and ^link on
# transaction, note, and document directives. Regression for accepting the
# tags_links suffix on note and document, matching upstream beancount.
# The document path points to a real file in $tmp so the document-missing-file
# validation does not fire.
: >"$tmp/receipt.pdf"
tagsdir="$tmp/trailing_tags.beancount"
cat >"$tagsdir" <<EOF
option "title" "Trailing Tags"
option "operating_currency" "USD"

2024-01-01 open Assets:Brokerage  USD
2024-01-01 open Assets:Cash       USD

2024-01-10 * "Transfer" #trip-2024 ^invoice-42
  Assets:Brokerage   100.00 USD
  Assets:Cash       -100.00 USD

2024-01-11 note Assets:Brokerage "review" #trip-2024 ^invoice-42
2024-01-12 document Assets:Brokerage "$tmp/receipt.pdf" #trip-2024 ^invoice-42
EOF

# Fixture 5: clean ledger that exercises the std-plugin registration. The
# "beancount.plugins.check_closing" directive only resolves when the std
# umbrella package has been blank-imported by the binary; if the import
# is missing the loader exits non-zero with plugin-not-registered.
# The closing posting fully drains Assets:Cash, so the synthesized
# zero-balance assertion (one day later) succeeds and the ledger is clean.
closing="$tmp/closing.beancount"
cat >"$closing" <<'EOF'
plugin "beancount.plugins.check_closing"

option "title" "Closing"
option "operating_currency" "JPY"

2024-01-01 open Assets:Cash       JPY
2024-01-01 open Equity:Opening    JPY
2024-01-01 open Equity:Closing    JPY

2024-01-05 * "Initial funding"
  Assets:Cash        1000 JPY
  Equity:Opening    -1000 JPY

2024-01-10 * "Close out cash"
  Assets:Cash       -1000 JPY
    closing: TRUE
  Equity:Closing     1000 JPY
EOF

# Fixture 5b: clean ledger that emits balance, note, and document
# directives on an account AFTER its close date. Regression for the
# active-accounts dispatch fix: upstream beancount permits balance,
# note, and document on closed accounts (only postings and pad are
# rejected as inactive). The document path points to a real file in
# $tmp so the document-missing-file validation does not fire.
: >"$tmp/old_receipt.pdf"
postclose="$tmp/postclose_ledger.beancount"
cat >"$postclose" <<EOF
option "title" "Post Close"
option "operating_currency" "USD"

2024-01-01 open Assets:OldAccount    USD
2024-01-01 open Equity:Opening       USD

2024-01-05 * "Initial deposit"
  Assets:OldAccount    100.00 USD
  Equity:Opening      -100.00 USD

2024-01-10 * "Drain"
  Assets:OldAccount   -100.00 USD
  Equity:Opening       100.00 USD

2024-02-01 close Assets:OldAccount

2024-03-01 balance Assets:OldAccount  0.00 USD
2024-03-02 note Assets:OldAccount "post-close annotation"
2024-03-03 document Assets:OldAccount "$tmp/old_receipt.pdf"
EOF

# Fixture 6: ledger naming an unknown plugin. Regression for the
# plugin-not-registered diagnostic: the std blank-import resolves the
# names we ship, but a typo or third-party name we have not registered
# must still surface as a clear error rather than silently no-op.
unknownplugin="$tmp/unknown_plugin.beancount"
cat >"$unknownplugin" <<'EOF'
plugin "this.does.not.exist"

option "operating_currency" "USD"
2024-01-01 open Assets:Cash USD
EOF

# Fixture 6b: transfer with `{date, "label"}` cost spec on the
# augmenting side. Regression for upstream-compatible cost
# interpolation: a partial cost spec on an augmenting posting must
# be filled in from the transaction residual rather than rejected
# as augmentation-requires-cost. The reducing side carries the same
# date+label, so the augmenting side resolves to the matched lot's
# 100 JPY cost.
xferdatelabel="$tmp/transfer_datelabel.beancount"
cat >"$xferdatelabel" <<'EOF'
option "title" "Transfer Date+Label"
option "operating_currency" "JPY"

2024-01-01 open Assets:A           STOCK
2024-01-01 open Assets:B           STOCK
2024-01-01 open Equity:Opening     JPY

2025-01-01 * "buy"
  Assets:B                                  10 STOCK { 100 JPY, "label" }
  Equity:Opening                          -1000 JPY

2025-02-17 * "transfer"
  Assets:A                                   5 STOCK { 2025-01-01, "label" }
  Assets:B                                  -5 STOCK { 2025-01-01, "label" }
EOF

# Fixture 6c: transfer with bare `{}` cost spec on the augmenting
# side, demonstrating the "lot-tracked, cost TBD" idiom upstream
# beancount accepts. Two augmenting postings seed Assets:B with the
# same lot, and the transfer carries `{}` on the augmenting side
# only — the reducer must interpolate the cost from the reducing
# posting's resolved 100 JPY weight.
xferempty="$tmp/transfer_emptybraces.beancount"
cat >"$xferempty" <<'EOF'
option "title" "Transfer Empty Braces"
option "operating_currency" "JPY"

2024-01-01 open Assets:A           STOCK
2024-01-01 open Assets:B           STOCK
2024-01-01 open Equity:Opening     JPY

2025-01-01 * "first"
  Assets:B                                  10 STOCK { 100 JPY, "label" }
  Equity:Opening                          -1000 JPY

2025-01-02 * "second"
  Assets:B                                  10 STOCK { 100 JPY, "label" }
  Equity:Opening                          -1000 JPY

2025-02-17 * "transfer"
  Assets:A                                   5 STOCK {}
  Assets:B                                  -5 STOCK { 2025-01-01, "label" }
EOF

# Fixture 7: balance assertion exercising upstream beancount's
# doubled-factor inferred tolerance for hand-written balance
# assertions (get_balance_tolerance: 2 * inferred_tolerance_multiplier
# * 10^expo). The assertion "-17.775 LONGCCY" has expo -3, giving a
# default tolerance of 0.5 * 2 * 10^-3 = 0.001. The running balance
# is -17.7758 LONGCCY so the diff is 0.0008, within the doubled
# tolerance but NOT within the un-doubled 0.0005 tolerance. Without
# the doubled factor this ledger fails to validate even though
# upstream beancount accepts it; with the fix it validates cleanly.
# The total-cost form {{ 100 JPY }} is unrelated to the tolerance
# computation but mirrors the original user reproduction.
doubledtol="$tmp/doubled_tolerance.beancount"
cat >"$doubledtol" <<'EOF'
option "title" "Doubled Tolerance"
option "operating_currency" "JPY"

2024-01-01 open Assets:Position   LONGCCY
2024-01-01 open Equity:Opening    LONGCCY,JPY

2024-01-05 * "Open position"
  Assets:Position   -17.7758 LONGCCY {{ 100 JPY }}
  Equity:Opening      100 JPY

2024-02-01 balance Assets:Position   -17.775 LONGCCY
EOF

# 1. Clean ledger → exit 0, no stderr.
if ! "$bin" "$good" >"$tmp/good.out" 2>"$tmp/good.err"; then
  fail "clean ledger should exit 0; stderr:"$'\n'"$(cat "$tmp/good.err")"
fi
if [[ -s "$tmp/good.err" ]]; then
  fail "clean ledger wrote to stderr:"$'\n'"$(cat "$tmp/good.err")"
fi
if [[ -s "$tmp/good.out" ]]; then
  fail "clean ledger wrote to stdout:"$'\n'"$(cat "$tmp/good.out")"
fi

# 1b. Long-commodity ledger → exit 0, no stderr. Regression for the lifted
# 24-char isCurrency cap: a legitimately long uppercase ticker must round-trip
# cleanly through the parser, lowering, and balance check.
if ! "$bin" "$longcom" >"$tmp/longcom.out" 2>"$tmp/longcom.err"; then
  fail "long-commodity ledger should exit 0; stderr:"$'\n'"$(cat "$tmp/longcom.err")"
fi
if [[ -s "$tmp/longcom.err" ]]; then
  fail "long-commodity ledger wrote to stderr:"$'\n'"$(cat "$tmp/longcom.err")"
fi
if [[ -s "$tmp/longcom.out" ]]; then
  fail "long-commodity ledger wrote to stdout:"$'\n'"$(cat "$tmp/longcom.out")"
fi

# 1c. Trailing-tags ledger → exit 0, no stderr. Regression for note/document
# accepting trailing #tag and ^link tokens (upstream beancount grammar).
if ! "$bin" "$tagsdir" >"$tmp/tags.out" 2>"$tmp/tags.err"; then
  fail "trailing-tags ledger should exit 0; stderr:"$'\n'"$(cat "$tmp/tags.err")"
fi
if [[ -s "$tmp/tags.err" ]]; then
  fail "trailing-tags ledger wrote to stderr:"$'\n'"$(cat "$tmp/tags.err")"
fi
if [[ -s "$tmp/tags.out" ]]; then
  fail "trailing-tags ledger wrote to stdout:"$'\n'"$(cat "$tmp/tags.out")"
fi

# 1d. Closing-plugin ledger → exit 0, no stderr. Regression for the
# blank-import of pkg/ledger/postproc/std: without it, the upstream-named
# plugin directive fails with plugin-not-registered.
if ! "$bin" "$closing" >"$tmp/closing.out" 2>"$tmp/closing.err"; then
  fail "closing-plugin ledger should exit 0; stderr:"$'\n'"$(cat "$tmp/closing.err")"
fi
if [[ -s "$tmp/closing.err" ]]; then
  fail "closing-plugin ledger wrote to stderr:"$'\n'"$(cat "$tmp/closing.err")"
fi
if [[ -s "$tmp/closing.out" ]]; then
  fail "closing-plugin ledger wrote to stdout:"$'\n'"$(cat "$tmp/closing.out")"
fi

# 1d2. Post-close-info ledger → exit 0, no stderr. Regression for the
# active-accounts dispatch fix: balance, note, and document directives
# on a closed account must be accepted, while postings and pad on a
# closed account remain rejected (covered by unit tests).
if ! "$bin" "$postclose" >"$tmp/postclose.out" 2>"$tmp/postclose.err"; then
  fail "post-close ledger should exit 0; stderr:"$'\n'"$(cat "$tmp/postclose.err")"
fi
if [[ -s "$tmp/postclose.err" ]]; then
  fail "post-close ledger wrote to stderr:"$'\n'"$(cat "$tmp/postclose.err")"
fi
if [[ -s "$tmp/postclose.out" ]]; then
  fail "post-close ledger wrote to stdout:"$'\n'"$(cat "$tmp/postclose.out")"
fi

# 1e. Unknown-plugin ledger → exit 1, stderr contains "plugin-not-registered".
# This is the negative counterpart of 1d: 1d proves the registered name
# resolves; 1e proves an unregistered name still produces a diagnostic so
# typos and missing imports cannot pass silently.
set +e
"$bin" "$unknownplugin" >"$tmp/unknownplugin.out" 2>"$tmp/unknownplugin.err"
unknownplugin_rc=$?
set -e
if [[ "$unknownplugin_rc" -ne 1 ]]; then
  fail "unknown-plugin ledger exit code = $unknownplugin_rc, want 1; stderr:"$'\n'"$(cat "$tmp/unknownplugin.err")"
fi
if ! grep -q 'plugin-not-registered' "$tmp/unknownplugin.err"; then
  fail "unknown-plugin stderr missing 'plugin-not-registered':"$'\n'"$(cat "$tmp/unknownplugin.err")"
fi

# 1g. Transfer-date+label ledger → exit 0, no stderr. Regression for
# cost interpolation on `{date, "label"}` augmenting postings: the
# missing per-unit number must be filled from the transaction
# residual (the matched reducing lot's resolved cost) rather than
# rejected as augmentation-requires-cost.
if ! "$bin" "$xferdatelabel" >"$tmp/xferdl.out" 2>"$tmp/xferdl.err"; then
  fail "transfer-date-label ledger should exit 0; stderr:"$'\n'"$(cat "$tmp/xferdl.err")"
fi
if [[ -s "$tmp/xferdl.err" ]]; then
  fail "transfer-date-label ledger wrote to stderr:"$'\n'"$(cat "$tmp/xferdl.err")"
fi
if [[ -s "$tmp/xferdl.out" ]]; then
  fail "transfer-date-label ledger wrote to stdout:"$'\n'"$(cat "$tmp/xferdl.out")"
fi

# 1h. Transfer-empty-braces ledger → exit 0, no stderr. Companion to
# 1g but exercising the bare `{}` augmenting form (lot-tracked with
# cost-from-context).
if ! "$bin" "$xferempty" >"$tmp/xferempty.out" 2>"$tmp/xferempty.err"; then
  fail "transfer-emptybraces ledger should exit 0; stderr:"$'\n'"$(cat "$tmp/xferempty.err")"
fi
if [[ -s "$tmp/xferempty.err" ]]; then
  fail "transfer-emptybraces ledger wrote to stderr:"$'\n'"$(cat "$tmp/xferempty.err")"
fi
if [[ -s "$tmp/xferempty.out" ]]; then
  fail "transfer-emptybraces ledger wrote to stdout:"$'\n'"$(cat "$tmp/xferempty.out")"
fi

# 1f. Doubled-tolerance ledger → exit 0, no stderr. Regression for
# upstream beancount's get_balance_tolerance: balance assertions use
# 2 * inferred_tolerance_multiplier * 10^expo. Without the doubled
# factor the assertion -17.775 LONGCCY rejects a -17.7758 running
# balance (diff 0.0008 > 0.0005); with the fix the diff is within
# the 0.001 tolerance and the ledger validates cleanly.
if ! "$bin" "$doubledtol" >"$tmp/doubledtol.out" 2>"$tmp/doubledtol.err"; then
  fail "doubled-tolerance ledger should exit 0; stderr:"$'\n'"$(cat "$tmp/doubledtol.err")"
fi
if [[ -s "$tmp/doubledtol.err" ]]; then
  fail "doubled-tolerance ledger wrote to stderr:"$'\n'"$(cat "$tmp/doubledtol.err")"
fi
if [[ -s "$tmp/doubledtol.out" ]]; then
  fail "doubled-tolerance ledger wrote to stdout:"$'\n'"$(cat "$tmp/doubledtol.out")"
fi

# 2. Bad ledger → exit 1, stderr contains "error:" and the source path.
set +e
"$bin" "$bad" >"$tmp/bad.out" 2>"$tmp/bad.err"
bad_rc=$?
set -e
if [[ "$bad_rc" -ne 1 ]]; then
  fail "bad ledger exit code = $bad_rc, want 1; stderr:"$'\n'"$(cat "$tmp/bad.err")"
fi
if ! grep -q 'error:' "$tmp/bad.err"; then
  fail "bad ledger stderr missing 'error:':"$'\n'"$(cat "$tmp/bad.err")"
fi
if ! grep -qF "$bad" "$tmp/bad.err"; then
  fail "bad ledger stderr missing source path $bad:"$'\n'"$(cat "$tmp/bad.err")"
fi

# 3. Nonexistent file → exit 1 with an error: line. ast.Load records the read
# failure as a diagnostic and loader.Load still returns a nil error.
set +e
"$bin" "$tmp/does_not_exist.beancount" >"$tmp/nx.out" 2>"$tmp/nx.err"
nx_rc=$?
set -e
if [[ "$nx_rc" -ne 1 ]]; then
  fail "nonexistent file exit code = $nx_rc, want 1; stderr:"$'\n'"$(cat "$tmp/nx.err")"
fi
if ! grep -q 'error:' "$tmp/nx.err"; then
  fail "nonexistent file stderr missing 'error:':"$'\n'"$(cat "$tmp/nx.err")"
fi

# 4. Missing argument → exit 2.
set +e
"$bin" </dev/null >"$tmp/noarg.out" 2>"$tmp/noarg.err"
noarg_rc=$?
set -e
if [[ "$noarg_rc" -ne 2 ]]; then
  fail "missing argument exit code = $noarg_rc, want 2; stderr:"$'\n'"$(cat "$tmp/noarg.err")"
fi

# 5. -h prints usage that mentions beancheck and -strict, exits 0.
if ! "$bin" -h >"$tmp/help" 2>&1; then
  fail "-h should exit 0"
fi
if ! grep -q 'beancheck' "$tmp/help"; then
  fail "-h output missing 'beancheck':"$'\n'"$(cat "$tmp/help")"
fi
if ! grep -q -- '-strict' "$tmp/help"; then
  fail "-h output missing '-strict':"$'\n'"$(cat "$tmp/help")"
fi

# 6. Unknown flag → non-zero exit.
set +e
"$bin" -bogus </dev/null >/dev/null 2>"$tmp/bogus.err"
bogus_rc=$?
set -e
if [[ "$bogus_rc" -eq 0 ]]; then
  fail "-bogus should exit non-zero"
fi

echo "OK"
