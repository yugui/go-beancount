package balance_test

import (
	"context"
	"iter"
	"testing"
	"time"

	"github.com/cockroachdb/apd/v3"
	"github.com/google/go-cmp/cmp"
	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/core/ast/asttest"
	"github.com/yugui/go-beancount/pkg/ledger/postproc"
	"github.com/yugui/go-beancount/pkg/ledger/validation"
	"github.com/yugui/go-beancount/pkg/ledger/validation/balance"
)

// amtInt constructs an ast.Amount from a small int and currency code.
// The resulting decimal has Exponent == 0, so the inferred tolerance
// with the default multiplier of 0.5 is 0.5.
func amtInt(n int64, currency string) ast.Amount {
	var d apd.Decimal
	d.SetInt64(n)
	return ast.Amount{Number: d, Currency: currency}
}

// amtStr constructs an ast.Amount whose number is parsed from s. This
// preserves the decimal exponent, which matters for inferred tolerance.
func amtStr(t *testing.T, s, cur string) ast.Amount {
	t.Helper()
	d, _, err := apd.NewFromString(s)
	if err != nil {
		t.Fatalf("parse decimal %q: %v", s, err)
	}
	return ast.Amount{Number: *d, Currency: cur}
}

// seqOf adapts a slice of directives into an iter.Seq2[int, ast.Directive]
// compatible with postproc.Input.Directives without allocating a full ast.Ledger.
func seqOf(directives []ast.Directive) iter.Seq2[int, ast.Directive] {
	return func(yield func(int, ast.Directive) bool) {
		for i, d := range directives {
			if !yield(i, d) {
				return
			}
		}
	}
}

func TestPlugin_EmptyLedger(t *testing.T) {
	res, err := balance.Apply(context.Background(), postproc.Input{})
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if res.Directives != nil {
		t.Errorf("Result.Directives = %v, want nil (plugin does not mutate the ledger)", res.Directives)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("Result.Diagnostics = %v, want empty", res.Diagnostics)
	}
}

// TestPlugin_BalanceMatches feeds one balancing transaction and a
// balance assertion that exactly matches the running total. No errors
// should be emitted.
func TestPlugin_BalanceMatches(t *testing.T) {
	pos := amtInt(100, "USD")
	neg := amtInt(-100, "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos},
			{Account: "Expenses:Food", Amount: &neg},
		},
	}
	bal := &ast.Balance{
		Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(100, "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("Result.Diagnostics = %v, want empty", res.Diagnostics)
	}
}

// TestPlugin_BalanceMismatch feeds a balance assertion that differs
// from the running total by more than the inferred tolerance. Exactly
// one CodeBalanceMismatch must be emitted, carrying the established
// message wording.
func TestPlugin_BalanceMismatch(t *testing.T) {
	pos := amtStr(t, "100.00", "USD")
	neg := amtStr(t, "-100.00", "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos},
			{Account: "Expenses:Food", Amount: &neg},
		},
	}
	balSpan := ast.Span{Start: ast.Position{Filename: "t.beancount", Line: 42, Column: 1}}
	bal := &ast.Balance{
		Span:    balSpan,
		Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtStr(t, "101.00", "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	want := []ast.Diagnostic{{
		Code:     string(validation.CodeBalanceMismatch),
		Span:     balSpan,
		Message:  "balance assertion failed: account Assets:Cash: expected 101.00 USD, got 100.00 USD (off by 1.00 USD)",
		Severity: ast.Error,
	}}
	if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
		t.Errorf("Result.Diagnostics mismatch (-want +got):\n%s", diff)
	}
}

// TestPlugin_BalanceWithinTolerance feeds a balance assertion that
// differs from the running total by less than the inferred tolerance.
// No errors should be emitted. The running balance is 100.004 and the
// assertion is 100.00; under the doubled-factor balance-assertion
// tolerance tol = 0.5 * 2 * 10^-2 = 0.01, so diff=0.004 is within
// tolerance.
func TestPlugin_BalanceWithinTolerance(t *testing.T) {
	pos := amtStr(t, "100.004", "USD")
	neg := amtStr(t, "-100.004", "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos},
			{Account: "Expenses:Food", Amount: &neg},
		},
	}
	bal := &ast.Balance{
		Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtStr(t, "100.00", "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("Result.Diagnostics = %v, want empty", res.Diagnostics)
	}
}

// TestPlugin_MultipleAccounts interleaves transactions that touch two
// accounts, each with a subsequent balance assertion. Both assertions
// must be checked and pass independently.
func TestPlugin_MultipleAccounts(t *testing.T) {
	pos1 := amtInt(100, "USD")
	neg1 := amtInt(-100, "USD")
	txn1 := &ast.Transaction{
		Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos1},
			{Account: "Income:Salary", Amount: &neg1},
		},
	}
	pos2 := amtInt(50, "USD")
	neg2 := amtInt(-50, "USD")
	txn2 := &ast.Transaction{
		Date: time.Date(2024, 2, 15, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos2},
			{Account: "Income:Salary", Amount: &neg2},
		},
	}
	balCash := &ast.Balance{
		Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(150, "USD"),
	}
	balSalary := &ast.Balance{
		Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account: "Income:Salary",
		Amount:  amtInt(-150, "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn1, txn2, balCash, balSalary})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("Result.Diagnostics = %v, want empty", res.Diagnostics)
	}
}

// TestPlugin_BalanceOnUnopenedAccount_NoError confirms the plugin does
// NOT emit account-open errors (those are owned by the validations
// plugin). A zero-assertion on an account with no prior transactions
// passes; a non-zero assertion on the same account emits only a
// CodeBalanceMismatch.
func TestPlugin_BalanceOnUnopenedAccount_NoError(t *testing.T) {
	t.Run("zero assertion passes", func(t *testing.T) {
		bal := &ast.Balance{
			Date:    time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Cash",
			Amount:  amtInt(0, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty", res.Diagnostics)
		}
	})

	t.Run("non-zero assertion yields only balance-mismatch", func(t *testing.T) {
		bal := &ast.Balance{
			Date:    time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Cash",
			Amount:  amtInt(100, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		want := []ast.Diagnostic{{
			Code:     string(validation.CodeBalanceMismatch),
			Span:     bal.Span,
			Message:  "balance assertion failed: account Assets:Cash: expected 100 USD, got 0 USD (off by 100 USD)",
			Severity: ast.Error,
		}}
		if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
			t.Errorf("Result.Diagnostics: account-open diagnostics must NOT be emitted (-want +got):\n%s", diff)
		}
	})
}

// TestPlugin_ExplicitTolerance feeds a Balance directive with an
// explicit Tolerance field. The plugin must honor it rather than fall
// back to the inferred tolerance derived from the amount's exponent.
func TestPlugin_ExplicitTolerance(t *testing.T) {
	pos := amtStr(t, "100.0009", "USD")
	neg := amtStr(t, "-100.0009", "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos},
			{Account: "Expenses:Food", Amount: &neg},
		},
	}
	tol, _, err := apd.NewFromString("0.001")
	if err != nil {
		t.Fatalf("parse tolerance: %v", err)
	}
	bal := &ast.Balance{
		Date:      time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account:   "Assets:Cash",
		Amount:    amtStr(t, "100.00", "USD"),
		Tolerance: tol,
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("Result.Diagnostics = %v, want empty (diff 0.0009 within explicit tol 0.001)", res.Diagnostics)
	}
}

// TestPlugin_CanceledContext asserts the plugin respects a canceled
// context and returns a non-nil error without running.
func TestPlugin_CanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := balance.Apply(ctx, postproc.Input{})
	if err == nil {
		t.Fatalf("balance.Apply on canceled ctx returned nil error, want non-nil")
	}
}

// TestPlugin_AutoPostingNotBookedReports pins the defensive path:
// when raw AST slips through, the validator emits
// CodeAutoPostingUnresolved rather than silently inferring. The
// nil-Amount posting is skipped from the running balance, so a
// subsequent balance assertion against that account sees zero rather
// than an inferred amount, and a non-zero assertion therefore reports
// CodeBalanceMismatch in addition to the per-posting unresolved
// diagnostic.
func TestPlugin_AutoPostingNotBookedReports(t *testing.T) {
	expl := amtInt(100, "USD")
	txnSpan := ast.Span{Start: ast.Position{Filename: "t.beancount", Line: 5, Column: 1}}
	txn := &ast.Transaction{
		Span: txnSpan,
		Date: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Expenses:Food", Amount: &expl},
			{Account: "Assets:Cash"}, // auto-posting; raw AST slipped past booking
		},
	}
	bal := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(-100, "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	// The unresolved diagnostic falls back to the transaction Span when
	// the posting Span is zero. Inventory was NOT updated for the
	// nil-Amount posting, so the balance assertion against the
	// auto-posting's account must see zero rather than the negated
	// residual.
	want := []ast.Diagnostic{
		{
			Code:     string(validation.CodeAutoPostingUnresolved),
			Span:     txnSpan,
			Message:  `posting on account "Assets:Cash" has no amount; booking pass should have resolved it`,
			Severity: ast.Error,
		},
		{
			Code:     string(validation.CodeBalanceMismatch),
			Span:     bal.Span,
			Message:  "balance assertion failed: account Assets:Cash: expected -100 USD, got 0 USD (off by -100 USD)",
			Severity: ast.Error,
		},
	}
	if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
		t.Errorf("Result.Diagnostics mismatch (-want +got):\n%s", diff)
	}
}

// TestPlugin_AutoPostingMultiCurrencyReports pins the defensive path:
// when raw AST slips through, the validator emits
// CodeAutoPostingUnresolved rather than silently inferring. With
// multiple currencies among explicit postings the previous
// implementation declined to infer; under the booked-AST contract the
// same input now produces an explicit diagnostic and the nil-Amount
// account stays at zero.
func TestPlugin_AutoPostingMultiCurrencyReports(t *testing.T) {
	usd := amtInt(100, "USD")
	eur := amtInt(50, "EUR")
	txn := &ast.Transaction{
		Date: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Expenses:Food", Amount: &usd},
			{Account: "Expenses:Travel", Amount: &eur},
			{Account: "Assets:Cash"}, // auto-posting
		},
	}
	// Assets:Cash must still read as zero in USD: no inference should
	// have been applied. A non-zero balance assertion therefore emits
	// exactly one CodeBalanceMismatch alongside the unresolved
	// diagnostic.
	balUSD := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(-100, "USD"),
	}
	// A zero assertion on the same account must pass, since the
	// auto-posting's account has no running balance in EUR either.
	balZero := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(0, "EUR"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, balUSD, balZero})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	// The running balance for (Assets:Cash, USD) must be 0 — the
	// auto-posting was NOT inferred. Span on the unresolved diagnostic
	// falls back to the transaction span (txn.Span is zero here, so
	// it stays zero).
	want := []ast.Diagnostic{
		{
			Code:     string(validation.CodeAutoPostingUnresolved),
			Span:     txn.Span,
			Message:  `posting on account "Assets:Cash" has no amount; booking pass should have resolved it`,
			Severity: ast.Error,
		},
		{
			Code:     string(validation.CodeBalanceMismatch),
			Span:     balUSD.Span,
			Message:  "balance assertion failed: account Assets:Cash: expected -100 USD, got 0 USD (off by -100 USD)",
			Severity: ast.Error,
		},
	}
	if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
		t.Errorf("Result.Diagnostics mismatch (-want +got):\n%s", diff)
	}
}

// TestPlugin_MultipleAutoPostingsReport pins the defensive path:
// when raw AST slips through, the validator emits
// CodeAutoPostingUnresolved rather than silently inferring. With more
// than one nil-Amount posting the validator reports each one
// independently and leaves both accounts' running balances at zero.
func TestPlugin_MultipleAutoPostingsReport(t *testing.T) {
	expl := amtInt(100, "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Expenses:Food", Amount: &expl},
			{Account: "Assets:Cash"},    // auto #1
			{Account: "Assets:Savings"}, // auto #2
		},
	}
	// Neither auto-posting's account was updated, so a zero balance
	// assertion passes.
	balCashZero := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(0, "USD"),
	}
	balSavingsZero := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Savings",
		Amount:  amtInt(0, "USD"),
	}
	// And a non-zero assertion on a later date mismatches, confirming
	// the running balance stayed at zero. The date is shifted off
	// 2024-01-03 so this assertion sits in a different
	// (account, date, currency) slot than balCashZero and does not
	// trigger duplicate-balance detection.
	balCashNonZero := &ast.Balance{
		Date:    time.Date(2024, 1, 4, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(-100, "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, balCashZero, balSavingsZero, balCashNonZero})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	want := []ast.Diagnostic{
		{
			Code:     string(validation.CodeAutoPostingUnresolved),
			Span:     txn.Span,
			Message:  `posting on account "Assets:Cash" has no amount; booking pass should have resolved it`,
			Severity: ast.Error,
		},
		{
			Code:     string(validation.CodeAutoPostingUnresolved),
			Span:     txn.Span,
			Message:  `posting on account "Assets:Savings" has no amount; booking pass should have resolved it`,
			Severity: ast.Error,
		},
		{
			Code:     string(validation.CodeBalanceMismatch),
			Span:     balCashNonZero.Span,
			Message:  "balance assertion failed: account Assets:Cash: expected -100 USD, got 0 USD (off by -100 USD)",
			Severity: ast.Error,
		},
	}
	if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
		t.Errorf("Result.Diagnostics mismatch (-want +got):\n%s", diff)
	}
}

// TestPlugin_BookedTransactionUpdatesInventory exercises the
// booked-AST happy path: a single-currency transaction whose postings
// all carry an explicit Amount must update the running balance so a
// downstream assertion against the offset account passes without
// emitting any diagnostics. This is the case the deleted inference
// path used to handle implicitly; under the booking invariant the
// fixture is constructed in already-booked shape.
func TestPlugin_BookedTransactionUpdatesInventory(t *testing.T) {
	expl := amtInt(100, "USD")
	booked := amtInt(-100, "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Expenses:Food", Amount: &expl},
			{Account: "Assets:Cash", Amount: &booked},
		},
	}
	bal := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(-100, "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("Result.Diagnostics = %v, want empty (booked transaction must populate Assets:Cash)", res.Diagnostics)
	}
}

// TestPlugin_BookedMultiCurrencyTransaction exercises the booked-AST
// happy path: a multi-currency transaction with explicit Amounts on
// every leg must update each per-(account, currency) bucket
// independently, so subsequent balance assertions on the offset
// account succeed in both currencies.
func TestPlugin_BookedMultiCurrencyTransaction(t *testing.T) {
	usd := amtInt(100, "USD")
	eur := amtInt(50, "EUR")
	usdOff := amtInt(-100, "USD")
	eurOff := amtInt(-50, "EUR")
	txn := &ast.Transaction{
		Date: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Expenses:Food", Amount: &usd},
			{Account: "Expenses:Travel", Amount: &eur},
			{Account: "Assets:Cash", Amount: &usdOff},
			{Account: "Assets:Cash", Amount: &eurOff},
		},
	}
	balUSD := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(-100, "USD"),
	}
	balEUR := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(-50, "EUR"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, balUSD, balEUR})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("Result.Diagnostics = %v, want empty (per-currency buckets must each be populated)", res.Diagnostics)
	}
}

// TestPlugin_BookedMultiplePostings exercises the booked-AST happy
// path: a transaction whose offset is split across multiple postings
// (e.g., separate cash and savings legs) updates each account's
// running balance independently when every Amount is explicit.
func TestPlugin_BookedMultiplePostings(t *testing.T) {
	expl := amtInt(100, "USD")
	cashLeg := amtInt(-60, "USD")
	savingsLeg := amtInt(-40, "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Expenses:Food", Amount: &expl},
			{Account: "Assets:Cash", Amount: &cashLeg},
			{Account: "Assets:Savings", Amount: &savingsLeg},
		},
	}
	balCash := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(-60, "USD"),
	}
	balSavings := &ast.Balance{
		Date:    time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Savings",
		Amount:  amtInt(-40, "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, balCash, balSavings})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("Result.Diagnostics = %v, want empty (each posting's account bucket must be updated)", res.Diagnostics)
	}
}

// TestPlugin_ToleranceMultiplierZero pins the contract that setting
// inferred_tolerance_multiplier to "0" disables inferred tolerance
// entirely: any non-zero residual must surface as a mismatch, even
// one that would be within tolerance under the default 0.5
// multiplier. The plugin computes inferred tolerance from the
// ASSERTION's amount exponent (tolerance.ForBalanceAssertion called
// on bal.Amount in checkBalance), not the posting's, and applies
// the doubled factor for balance assertions. Here bal.Amount.Number
// is "100.00" so exp(bal.Amount.Number) = -2, so:
//   - default multiplier 0.5 -> tol = 0.5 * 2 * 10^-2 = 0.01
//   - multiplier 0           -> tol = 0   * 2 * 10^-2 = 0
//
// The running balance is 100.004 USD; diff = |100.00 - 100.004| =
// 0.004, which is within 0.01 (default) but strictly greater than
// 0 (multiplier=0), so exactly one CodeBalanceMismatch must fire.
func TestPlugin_ToleranceMultiplierZero(t *testing.T) {
	pos := amtStr(t, "100.004", "USD")
	neg := amtStr(t, "-100.004", "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos},
			{Account: "Expenses:Food", Amount: &neg},
		},
	}
	balSpan := ast.Span{Start: ast.Position{Filename: "t.beancount", Line: 10, Column: 1}}
	bal := &ast.Balance{
		Span:    balSpan,
		Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtStr(t, "100.00", "USD"),
	}
	in := postproc.Input{
		Options:    asttest.MustOptions(t, map[string]string{"inferred_tolerance_multiplier": "0"}),
		Directives: seqOf([]ast.Directive{txn, bal}),
	}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	want := []ast.Diagnostic{{
		Code:     string(validation.CodeBalanceMismatch),
		Span:     balSpan,
		Message:  "balance assertion failed: account Assets:Cash: expected 100.00 USD, got 100.004 USD (off by -0.004 USD)",
		Severity: ast.Error,
	}}
	if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
		t.Errorf("Result.Diagnostics mismatch (-want +got):\n%s", diff)
	}
}

// TestPlugin_ToleranceMultiplierRelaxed pins the contract that
// setting inferred_tolerance_multiplier > default relaxes the
// inferred tolerance. The plugin computes inferred tolerance from
// the ASSERTION's amount exponent (tolerance.ForBalanceAssertion
// called on bal.Amount in checkBalance), not the posting's, and
// applies the doubled factor for balance assertions. Here
// bal.Amount.Number is "100.00" so exp(bal.Amount.Number) = -2, so:
//   - default multiplier 0.5 -> tol = 0.5 * 2 * 10^-2 = 0.01
//   - multiplier 2.0         -> tol = 2.0 * 2 * 10^-2 = 0.04
//
// The running balance is 100.015 USD; diff = |100.00 - 100.015| =
// 0.015, which is strictly greater than 0.01 (fails under the
// default) but strictly less than 0.04 (passes under multiplier=2.0).
// The "default_multiplier_rejects" sub-case is a negative control
// that proves the same inputs would fail without the option, so the
// relaxed sub-case actually exercises the option rather than being a
// trivial pass.
func TestPlugin_ToleranceMultiplierRelaxed(t *testing.T) {
	// Shared numeric inputs: the running balance is 100.015 USD and
	// the assertion is 100.00 USD, so diff = 0.015 at exp -2.
	t.Run("default_multiplier_rejects", func(t *testing.T) {
		pos := amtStr(t, "100.015", "USD")
		neg := amtStr(t, "-100.015", "USD")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Cash", Amount: &pos},
				{Account: "Expenses:Food", Amount: &neg},
			},
		}
		bal := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Cash",
			Amount:  amtStr(t, "100.00", "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 1 {
			t.Fatalf("len(Result.Diagnostics) = %d, want 1 (diff 0.015 exceeds default tol 0.01); diagnostics = %v", len(res.Diagnostics), res.Diagnostics)
		}
		if got, want := res.Diagnostics[0].Code, string(validation.CodeBalanceMismatch); got != want {
			t.Errorf("Code = %q, want %q", got, want)
		}
	})

	t.Run("relaxed_multiplier_accepts", func(t *testing.T) {
		pos := amtStr(t, "100.015", "USD")
		neg := amtStr(t, "-100.015", "USD")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Cash", Amount: &pos},
				{Account: "Expenses:Food", Amount: &neg},
			},
		}
		bal := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Cash",
			Amount:  amtStr(t, "100.00", "USD"),
		}
		in := postproc.Input{
			Options:    asttest.MustOptions(t, map[string]string{"inferred_tolerance_multiplier": "2.0"}),
			Directives: seqOf([]ast.Directive{txn, bal}),
		}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (diff 0.015 within relaxed tol 0.04)", res.Diagnostics)
		}
	})
}

// TestPlugin_BalanceAssertionDoubledFactor exercises upstream
// beancount's get_balance_tolerance: balance assertions use a doubled
// inferred-tolerance factor (2 * inferred_tolerance_multiplier *
// 10^expo) because users hand-write the asserted amount and rounding
// noise can exceed transaction-internal precision. With the default
// multiplier 0.5 and an assertion of "-17.775" (exp -3), the doubled
// tolerance is 0.001. A running balance differing by 0.0008 (within
// 0.001) must pass, while a running balance differing by 0.0020
// (above 0.001) must reject.
func TestPlugin_BalanceAssertionDoubledFactor(t *testing.T) {
	t.Run("accepts_under_doubled_factor", func(t *testing.T) {
		pos := amtStr(t, "-17.7758", "LONGCCY")
		neg := amtStr(t, "17.7758", "LONGCCY")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Position", Amount: &pos},
				{Account: "Equity:Opening", Amount: &neg},
			},
		}
		bal := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Position",
			Amount:  amtStr(t, "-17.775", "LONGCCY"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (diff 0.0008 within doubled tol 0.001)", res.Diagnostics)
		}
	})

	t.Run("rejects_when_diff_exceeds_doubled_factor", func(t *testing.T) {
		pos := amtStr(t, "-17.7770", "LONGCCY")
		neg := amtStr(t, "17.7770", "LONGCCY")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Position", Amount: &pos},
				{Account: "Equity:Opening", Amount: &neg},
			},
		}
		balSpan := ast.Span{Start: ast.Position{Filename: "t.beancount", Line: 99, Column: 1}}
		bal := &ast.Balance{
			Span:    balSpan,
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Position",
			Amount:  amtStr(t, "-17.775", "LONGCCY"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		want := []ast.Diagnostic{{
			Code:     string(validation.CodeBalanceMismatch),
			Span:     balSpan,
			Message:  "balance assertion failed: account Assets:Position: expected -17.775 LONGCCY, got -17.7770 LONGCCY (off by 0.0020 LONGCCY)",
			Severity: ast.Error,
		}}
		if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
			t.Errorf("Result.Diagnostics: diff 0.0020 must exceed doubled tol 0.001 (-want +got):\n%s", diff)
		}
	})
}

// TestPlugin_ExplicitToleranceZero confirms that an explicit
// Tolerance of zero on the Balance directive requires an exact
// match, regardless of what the inferred tolerance would have been.
// Two sub-ledgers exercise the two sides of the boundary.
func TestPlugin_ExplicitToleranceZero(t *testing.T) {
	t.Run("exact match passes with explicit zero tolerance", func(t *testing.T) {
		pos := amtStr(t, "100.00", "USD")
		neg := amtStr(t, "-100.00", "USD")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Cash", Amount: &pos},
				{Account: "Expenses:Food", Amount: &neg},
			},
		}
		tol := new(apd.Decimal) // zero
		bal := &ast.Balance{
			Date:      time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account:   "Assets:Cash",
			Amount:    amtStr(t, "100.00", "USD"),
			Tolerance: tol,
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (exact match must pass with tol=0)", res.Diagnostics)
		}
	})

	t.Run("tiny residual fails with explicit zero tolerance", func(t *testing.T) {
		pos := amtStr(t, "100.001", "USD")
		neg := amtStr(t, "-100.001", "USD")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Cash", Amount: &pos},
				{Account: "Expenses:Food", Amount: &neg},
			},
		}
		tol := new(apd.Decimal) // zero
		balSpan := ast.Span{Start: ast.Position{Filename: "t.beancount", Line: 77, Column: 1}}
		bal := &ast.Balance{
			Span:      balSpan,
			Date:      time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account:   "Assets:Cash",
			Amount:    amtStr(t, "100.000", "USD"),
			Tolerance: tol,
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		want := []ast.Diagnostic{{
			Code:     string(validation.CodeBalanceMismatch),
			Span:     balSpan,
			Message:  "balance assertion failed: account Assets:Cash: expected 100.000 USD, got 100.001 USD (off by -0.001 USD)",
			Severity: ast.Error,
		}}
		if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
			t.Errorf("Result.Diagnostics: tol=0 must reject any non-zero diff (-want +got):\n%s", diff)
		}
	})
}

// TestPlugin_MultiCurrencyIsolation confirms the per-(account,
// currency) bucketing of the running balance: depositing 100 USD
// and 50 EUR into the same account makes a 100 USD assertion pass
// without being "diluted" by the EUR balance, and a 999 EUR
// assertion on the same account fails independently. Crucially,
// the USD assertion is NOT swept against any aggregate that
// includes EUR, and the EUR mismatch does NOT mask the USD check.
//
// Each sub-test constructs its own *ast.Transaction values so no
// pointer state is shared across sub-tests.
func TestPlugin_MultiCurrencyIsolation(t *testing.T) {
	t.Run("USD assertion unaffected by EUR balance", func(t *testing.T) {
		usd := amtInt(100, "USD")
		usdNeg := amtInt(-100, "USD")
		txnUSD := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Cash", Amount: &usd},
				{Account: "Income:Salary", Amount: &usdNeg},
			},
		}
		eur := amtInt(50, "EUR")
		eurNeg := amtInt(-50, "EUR")
		txnEUR := &ast.Transaction{
			Date: time.Date(2024, 2, 2, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Cash", Amount: &eur},
				{Account: "Income:Salary", Amount: &eurNeg},
			},
		}
		bal := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Cash",
			Amount:  amtInt(100, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txnUSD, txnEUR, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (USD bucket must be isolated from EUR)", res.Diagnostics)
		}
	})

	t.Run("EUR mismatch does not mask passing USD", func(t *testing.T) {
		usd := amtInt(100, "USD")
		usdNeg := amtInt(-100, "USD")
		txnUSD := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Cash", Amount: &usd},
				{Account: "Income:Salary", Amount: &usdNeg},
			},
		}
		eur := amtInt(50, "EUR")
		eurNeg := amtInt(-50, "EUR")
		txnEUR := &ast.Transaction{
			Date: time.Date(2024, 2, 2, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Cash", Amount: &eur},
				{Account: "Income:Salary", Amount: &eurNeg},
			},
		}
		balUSD := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Cash",
			Amount:  amtInt(100, "USD"),
		}
		balSpanEUR := ast.Span{Start: ast.Position{Filename: "t.beancount", Line: 55, Column: 1}}
		balEUR := &ast.Balance{
			Span:    balSpanEUR,
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:Cash",
			Amount:  amtInt(999, "EUR"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txnUSD, txnEUR, balUSD, balEUR})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		want := []ast.Diagnostic{{
			Code:     string(validation.CodeBalanceMismatch),
			Span:     balSpanEUR,
			Message:  "balance assertion failed: account Assets:Cash: expected 999 EUR, got 50 EUR (off by 949 EUR)",
			Severity: ast.Error,
		}}
		if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
			t.Errorf("Result.Diagnostics: only EUR assertion should fail; EUR mismatch must not mask USD pass (-want +got):\n%s", diff)
		}
	})
}

// TestPlugin_SubtreeAggregation pins the upstream-compatible behavior
// that a balance assertion on a parent account aggregates over the
// entire subtree, not just postings to the parent itself. This mirrors
// upstream beancount's realization.compute_balance(real_account,
// leaf_only=False) semantics.
func TestPlugin_SubtreeAggregation(t *testing.T) {
	t.Run("parent assertion sums over leaf children", func(t *testing.T) {
		amtB := amtInt(10, "USD")
		amtC := amtInt(20, "USD")
		neg := amtInt(-30, "USD")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A:B", Amount: &amtB},
				{Account: "Assets:A:C", Amount: &amtC},
				{Account: "Income:Salary", Amount: &neg},
			},
		}
		bal := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(30, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (parent must aggregate subtree)", res.Diagnostics)
		}
	})

	t.Run("user-reported case: cost-basis posting to grandchild", func(t *testing.T) {
		jpyNeg := amtInt(-9595, "JPY")
		nac := amtStr(t, "10.1", "NAC")
		jpyPos := amtInt(9595, "JPY")
		nacNeg := amtStr(t, "-10.1", "NAC")
		txn := &ast.Transaction{
			Date: time.Date(2025, 6, 17, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A:B", Amount: &jpyNeg},
				{Account: "Assets:A:C", Amount: &nac},
				{Account: "Equity:Trading:NAC-JPY", Amount: &jpyPos},
				{Account: "Equity:Trading:NAC-JPY", Amount: &nacNeg},
			},
		}
		bal := &ast.Balance{
			Date:    time.Date(2025, 6, 30, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtStr(t, "10.1", "NAC"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (Assets:A subtree holds 10.1 NAC)", res.Diagnostics)
		}
	})

	t.Run("prefix-trap: sibling with shared string prefix excluded", func(t *testing.T) {
		// Posting 99 USD to Assets:Apple must NOT contribute to the
		// Assets:A subtree. The structural proof is that a 0 USD
		// assertion on Assets:A passes (subtree empty), independent
		// of any diagnostic message wording.
		apple := amtInt(99, "USD")
		neg := amtInt(-99, "USD")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:Apple", Amount: &apple},
				{Account: "Income:Salary", Amount: &neg},
			},
		}
		balZero := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(0, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, balZero})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (Assets:Apple must not be aggregated under Assets:A)", res.Diagnostics)
		}
	})

	t.Run("parent assertion sums own postings together with children", func(t *testing.T) {
		// Postings to both Assets:A itself AND a child Assets:A:B.
		// The aggregation must include the asserted account's own
		// bucket (Covers identity branch) together with the child.
		own := amtInt(7, "USD")
		child := amtInt(3, "USD")
		neg := amtInt(-10, "USD")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A", Amount: &own},
				{Account: "Assets:A:B", Amount: &child},
				{Account: "Income:Salary", Amount: &neg},
			},
		}
		bal := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(10, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (parent + child must both be aggregated)", res.Diagnostics)
		}
	})

	t.Run("multi-currency subtree: only matching currency aggregated", func(t *testing.T) {
		// Two children of Assets:A hold different currencies. A
		// USD assertion on Assets:A must sum only the USD child;
		// the EUR child must not be swept into the USD bucket.
		usd := amtInt(100, "USD")
		usdNeg := amtInt(-100, "USD")
		eur := amtInt(50, "EUR")
		eurNeg := amtInt(-50, "EUR")
		txnUSD := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A:B", Amount: &usd},
				{Account: "Income:Salary", Amount: &usdNeg},
			},
		}
		txnEUR := &ast.Transaction{
			Date: time.Date(2024, 2, 2, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A:C", Amount: &eur},
				{Account: "Income:Salary", Amount: &eurNeg},
			},
		}
		balUSD := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "USD"),
		}
		balEUR := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(50, "EUR"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txnUSD, txnEUR, balUSD, balEUR})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (per-currency subtree sums must be isolated)", res.Diagnostics)
		}
	})

	t.Run("leaf assertion still passes when parent has no own postings", func(t *testing.T) {
		pos := amtInt(50, "USD")
		neg := amtInt(-50, "USD")
		txn := &ast.Transaction{
			Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A:B", Amount: &pos},
				{Account: "Income:Salary", Amount: &neg},
			},
		}
		bal := &ast.Balance{
			Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A:B",
			Amount:  amtInt(50, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (leaf assertion sees only its own bucket)", res.Diagnostics)
		}
	})
}

// TestPlugin_DuplicateBalanceAssertion pins the upstream-compatible
// behavior that two balance directives sharing (account, date,
// currency) but asserting different numbers produce a Warning-severity
// duplicate-balance diagnostic, while same-amount repetitions stay
// silent. The first-seen amount is retained as the reference so a third
// matching assertion does not re-emit the warning.
func TestPlugin_DuplicateBalanceAssertion(t *testing.T) {
	t.Run("different amounts emit one warning", func(t *testing.T) {
		// Running balance is 100 USD; the integer-tolerance branch
		// now requires an exact match, so the 101 USD assertion also
		// reports a balance-mismatch in addition to duplicate-balance.
		pos := amtInt(100, "USD")
		neg := amtInt(-100, "USD")
		txn := &ast.Transaction{
			Date: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A", Amount: &pos},
				{Account: "Equity:Opening", Amount: &neg},
			},
		}
		bal1 := &ast.Balance{
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "USD"),
		}
		bal2Span := ast.Span{Start: ast.Position{Filename: "t.beancount", Line: 11, Column: 1}}
		bal2 := &ast.Balance{
			Span:    bal2Span,
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(101, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal1, bal2})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		want := []ast.Diagnostic{
			{
				Code:     string(validation.CodeBalanceMismatch),
				Span:     bal2Span,
				Message:  "balance assertion failed: account Assets:A: expected 101 USD, got 100 USD (off by 1 USD)",
				Severity: ast.Error,
			},
			{
				Code:     string(validation.CodeDuplicateBalance),
				Span:     bal2Span,
				Message:  "duplicate balance assertion for account Assets:A on 2020-01-02: previous expected 100 USD, this asserts 101 USD",
				Severity: ast.Warning,
			},
		}
		if diff := cmp.Diff(want, res.Diagnostics); diff != "" {
			t.Errorf("Result.Diagnostics mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("same amount on same date is silent", func(t *testing.T) {
		pos := amtInt(100, "USD")
		neg := amtInt(-100, "USD")
		txn := &ast.Transaction{
			Date: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A", Amount: &pos},
				{Account: "Equity:Opening", Amount: &neg},
			},
		}
		bal1 := &ast.Balance{
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "USD"),
		}
		bal2 := &ast.Balance{
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal1, bal2})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (same amount on same date must be silent)", res.Diagnostics)
		}
	})

	t.Run("different dates do not collide", func(t *testing.T) {
		pos := amtInt(100, "USD")
		neg := amtInt(-100, "USD")
		txn := &ast.Transaction{
			Date: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A", Amount: &pos},
				{Account: "Equity:Opening", Amount: &neg},
			},
		}
		bal1 := &ast.Balance{
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "USD"),
		}
		// A different date with a different expected amount is a
		// distinct slot; it is allowed to fail against the running
		// balance (and does, since the bucket stayed at 100), but
		// must NOT trigger duplicate-balance.
		bal2 := &ast.Balance{
			Date:    time.Date(2020, 1, 3, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(101, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal1, bal2})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		for _, d := range res.Diagnostics {
			if d.Code == string(validation.CodeDuplicateBalance) {
				t.Errorf("got duplicate-balance diagnostic across distinct dates: %v", d)
			}
		}
	})

	t.Run("different currencies do not collide", func(t *testing.T) {
		usd := amtInt(100, "USD")
		usdNeg := amtInt(-100, "USD")
		jpy := amtInt(100, "JPY")
		jpyNeg := amtInt(-100, "JPY")
		txn := &ast.Transaction{
			Date: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A", Amount: &usd},
				{Account: "Equity:Opening", Amount: &usdNeg},
				{Account: "Assets:A", Amount: &jpy},
				{Account: "Equity:Opening", Amount: &jpyNeg},
			},
		}
		balUSD := &ast.Balance{
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "USD"),
		}
		balJPY := &ast.Balance{
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "JPY"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, balUSD, balJPY})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		if len(res.Diagnostics) != 0 {
			t.Errorf("Result.Diagnostics = %v, want empty (different currencies are distinct slots)", res.Diagnostics)
		}
	})

	t.Run("first-seen amount stays as reference", func(t *testing.T) {
		// Sequence (100, 101, 100) on the same key: only the second
		// (101) must trigger duplicate-balance; the third (100)
		// matches the original and stays silent.
		pos := amtInt(100, "USD")
		neg := amtInt(-100, "USD")
		txn := &ast.Transaction{
			Date: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
			Flag: '*',
			Postings: []ast.Posting{
				{Account: "Assets:A", Amount: &pos},
				{Account: "Equity:Opening", Amount: &neg},
			},
		}
		bal1 := &ast.Balance{
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "USD"),
		}
		bal2Span := ast.Span{Start: ast.Position{Filename: "t.beancount", Line: 11, Column: 1}}
		bal2 := &ast.Balance{
			Span:    bal2Span,
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(101, "USD"),
		}
		bal3 := &ast.Balance{
			Date:    time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
			Account: "Assets:A",
			Amount:  amtInt(100, "USD"),
		}
		in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal1, bal2, bal3})}
		res, err := balance.Apply(context.Background(), in)
		if err != nil {
			t.Fatalf("balance.Apply: unexpected error %v", err)
		}
		var dupCount int
		for _, d := range res.Diagnostics {
			if d.Code == string(validation.CodeDuplicateBalance) {
				dupCount++
				if d.Span != bal2Span {
					t.Errorf("duplicate-balance Span = %+v, want %+v (must point at the conflicting assertion)", d.Span, bal2Span)
				}
			}
		}
		if dupCount != 1 {
			t.Errorf("got %d duplicate-balance diagnostics, want 1 (third assertion matches first and must be silent)", dupCount)
		}
	})
}

// firstBalance returns the single *ast.Balance in directives, failing
// the test when none or more than one is present.
func firstBalance(t *testing.T, directives []ast.Directive) *ast.Balance {
	t.Helper()
	var found *ast.Balance
	for _, d := range directives {
		if b, ok := d.(*ast.Balance); ok {
			if found != nil {
				t.Fatalf("more than one *ast.Balance in result")
			}
			found = b
		}
	}
	if found == nil {
		t.Fatalf("no *ast.Balance in result")
	}
	return found
}

// TestPlugin_FailedAssertionRecordsResidual verifies that a failing
// assertion is replaced by a clone whose DiffAmount records the residual
// actual−expected (here 100.00−101.00 = −1.00 USD), that Apply returns the
// full directive stream with the clone substituted, and that the original
// directive is left unmutated.
func TestPlugin_FailedAssertionRecordsResidual(t *testing.T) {
	pos := amtStr(t, "100.00", "USD")
	neg := amtStr(t, "-100.00", "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos},
			{Account: "Expenses:Food", Amount: &neg},
		},
	}
	bal := &ast.Balance{
		Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtStr(t, "101.00", "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if res.Directives == nil {
		t.Fatalf("Result.Directives = nil, want the substituted stream")
	}
	if bal.DiffAmount != nil {
		t.Errorf("original Balance.DiffAmount = %v, want nil (directive must not be mutated)", bal.DiffAmount)
	}
	got := firstBalance(t, res.Directives)
	if got == bal {
		t.Fatalf("result Balance is the original pointer, want a clone")
	}
	if got.DiffAmount == nil {
		t.Fatalf("clone DiffAmount = nil, want recorded residual")
	}
	if got.DiffAmount.Currency != "USD" {
		t.Errorf("DiffAmount.Currency = %q, want USD", got.DiffAmount.Currency)
	}
	if s := got.DiffAmount.Number.Text('f'); s != "-1.00" {
		t.Errorf("DiffAmount.Number = %s, want -1.00 (actual − expected)", s)
	}
}

// TestPlugin_PassingAssertionRecordsNoResidual verifies that an assertion
// holding within tolerance leaves DiffAmount nil and that Apply preserves
// the input verbatim by returning a nil Directives field.
func TestPlugin_PassingAssertionRecordsNoResidual(t *testing.T) {
	pos := amtInt(100, "USD")
	neg := amtInt(-100, "USD")
	txn := &ast.Transaction{
		Date: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		Flag: '*',
		Postings: []ast.Posting{
			{Account: "Assets:Cash", Amount: &pos},
			{Account: "Expenses:Food", Amount: &neg},
		},
	}
	bal := &ast.Balance{
		Date:    time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC),
		Account: "Assets:Cash",
		Amount:  amtInt(100, "USD"),
	}
	in := postproc.Input{Directives: seqOf([]ast.Directive{txn, bal})}
	res, err := balance.Apply(context.Background(), in)
	if err != nil {
		t.Fatalf("balance.Apply: unexpected error %v", err)
	}
	if res.Directives != nil {
		t.Errorf("Result.Directives = %v, want nil (no failing assertion)", res.Directives)
	}
	if bal.DiffAmount != nil {
		t.Errorf("Balance.DiffAmount = %v, want nil (within tolerance)", bal.DiffAmount)
	}
}
