package tolerance_test

import (
	"testing"

	"github.com/cockroachdb/apd/v3"
	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/core/ast/asttest"
	"github.com/yugui/go-beancount/pkg/ledger/validation/tolerance"
)

func mustDefaults() *ast.OptionValues { return ast.NewOptionValues() }

func mustOpts(t *testing.T, raw map[string]string) *ast.OptionValues {
	t.Helper()
	return asttest.MustOptions(t, raw)
}

func decimalFromString(t *testing.T, s string) apd.Decimal {
	t.Helper()
	d, _, err := apd.NewFromString(s)
	if err != nil {
		t.Fatalf("parse decimal %q: %v", s, err)
	}
	return *d
}

func amtStr(t *testing.T, s, cur string) ast.Amount {
	t.Helper()
	return ast.Amount{Number: decimalFromString(t, s), Currency: cur}
}

// TestInfer_EmptyPostings verifies that Infer returns an empty tolerance
// map when given no postings and no residual currencies.
func TestInfer_EmptyPostings(t *testing.T) {
	tol, err := tolerance.Infer(nil, mustDefaults(), nil)
	if err != nil {
		t.Fatalf("Infer(nil, defaults, nil): unexpected error: %v", err)
	}
	if len(tol) != 0 {
		t.Errorf("Infer: got %d entries, want 0", len(tol))
	}
}

// TestInfer_SingleCurrencyNoCost verifies units-based tolerance using the
// default multiplier 0.5 for postings without a cost spec. The result must
// be multiplier * 10^e where e is the *least* negative exponent in that
// currency — balance checks favor the looser/larger tolerance, so the
// coarsest posting dominates.
func TestInfer_SingleCurrencyNoCost(t *testing.T) {
	coarse := amtStr(t, "100.00", "USD") // exp -2 -> tolerance 0.005 (dominates)
	fine := amtStr(t, "-100.000", "USD") // exp -3 -> tolerance 0.0005
	postings := []ast.Posting{
		{Account: "Assets:Cash", Amount: &coarse},
		{Account: "Expenses:Food", Amount: &fine},
	}
	tol, err := tolerance.Infer(postings, mustDefaults(), []string{"USD"})
	if err != nil {
		t.Fatalf("Infer: unexpected error: %v", err)
	}
	got := tol["USD"]
	if got == nil {
		t.Fatalf("Infer: USD tolerance missing")
	}
	if got.Text('f') != "0.005" {
		t.Errorf("tolerance = %q, want %q", got.Text('f'), "0.005")
	}
}

// TestInfer_UnknownResidualCurrencyIsZero asserts that residual currencies
// with no contributing posting (e.g. arising from price conversion) get a
// zero tolerance.
func TestInfer_UnknownResidualCurrencyIsZero(t *testing.T) {
	pos := amtStr(t, "100.00", "USD")
	postings := []ast.Posting{{Account: "Assets:Cash", Amount: &pos}}
	tol, err := tolerance.Infer(postings, mustDefaults(), []string{"EUR"})
	if err != nil {
		t.Fatalf("Infer: unexpected error: %v", err)
	}
	got := tol["EUR"]
	if got == nil {
		t.Fatalf("Infer: EUR tolerance missing")
	}
	if !got.IsZero() {
		t.Errorf("tolerance = %q, want 0", got.Text('f'))
	}
}

// TestInfer_CostBased exercises infer_tolerance_from_cost with a posting
// that carries a CostSpec, verifying the cost contribution |units| *
// (multiplier * 10^costExp) is combined via max with the units-based
// tolerance.
func TestInfer_CostBased(t *testing.T) {
	// 1 GOOG {1.00 USD} (costExp = -2) balanced by -1 USD (exp 0).
	// Units-based USD tolerance from cash leg = 0.5 * 10^0 = 0.5.
	// Cost-based = |1| * 0.5 * 10^-2 = 0.005.
	// Max = 0.5.
	units := amtStr(t, "1", "GOOG")
	perUnit := decimalFromString(t, "1.00")
	cash := amtStr(t, "-1", "USD")
	postings := []ast.Posting{
		{
			Account: "Assets:Brokerage",
			Amount:  &units,
			Cost:    &ast.CostSpec{PerUnit: &perUnit, Currency: "USD"},
		},
		{Account: "Assets:Cash", Amount: &cash},
	}
	opts := mustOpts(t, map[string]string{"infer_tolerance_from_cost": "TRUE"})
	tol, err := tolerance.Infer(postings, opts, []string{"USD"})
	if err != nil {
		t.Fatalf("Infer: unexpected error: %v", err)
	}
	got := tol["USD"]
	if got == nil {
		t.Fatalf("Infer: USD tolerance missing")
	}
	if got.Text('f') != "0.5" {
		t.Errorf("tolerance = %q, want %q", got.Text('f'), "0.5")
	}
}

// TestInfer_CostDominatesWhenCashIsPrecise flips the previous case so the
// cost-based contribution dominates: a high-precision cash leg gives a
// small units-based tolerance, and the cost contribution is larger.
func TestInfer_CostDominatesWhenCashIsPrecise(t *testing.T) {
	// 1 GOOG {1.00 USD} (costExp -2), cash -1.000000 USD (exp -6).
	// Units-based = 0.5 * 10^-6 = 0.0000005.
	// Cost-based  = |1| * 0.5 * 10^-2 = 0.005.
	// Max = 0.005.
	units := amtStr(t, "1", "GOOG")
	perUnit := decimalFromString(t, "1.00")
	cash := amtStr(t, "-1.000000", "USD")
	postings := []ast.Posting{
		{
			Account: "Assets:Brokerage",
			Amount:  &units,
			Cost:    &ast.CostSpec{PerUnit: &perUnit, Currency: "USD"},
		},
		{Account: "Assets:Cash", Amount: &cash},
	}
	opts := mustOpts(t, map[string]string{"infer_tolerance_from_cost": "TRUE"})
	tol, err := tolerance.Infer(postings, opts, []string{"USD"})
	if err != nil {
		t.Fatalf("Infer: unexpected error: %v", err)
	}
	got := tol["USD"]
	if got == nil {
		t.Fatalf("Infer: USD tolerance missing")
	}
	if got.Text('f') != "0.005" {
		t.Errorf("tolerance = %q, want %q", got.Text('f'), "0.005")
	}
}

// TestInfer_CostDisabledIgnoresCost verifies that when
// infer_tolerance_from_cost is not set, the cost component is ignored and
// only the units-based tolerance drives the result.
func TestInfer_CostDisabledIgnoresCost(t *testing.T) {
	units := amtStr(t, "1", "GOOG")
	perUnit := decimalFromString(t, "1.00")
	cash := amtStr(t, "-1.000000", "USD") // exp -6
	postings := []ast.Posting{
		{
			Account: "Assets:Brokerage",
			Amount:  &units,
			Cost:    &ast.CostSpec{PerUnit: &perUnit, Currency: "USD"},
		},
		{Account: "Assets:Cash", Amount: &cash},
	}
	// Default: infer_tolerance_from_cost = false.
	tol, err := tolerance.Infer(postings, mustDefaults(), []string{"USD"})
	if err != nil {
		t.Fatalf("Infer: unexpected error: %v", err)
	}
	got := tol["USD"]
	if got == nil {
		t.Fatalf("Infer: USD tolerance missing")
	}
	if got.Text('f') != "0.0000005" {
		t.Errorf("tolerance = %q, want %q", got.Text('f'), "0.0000005")
	}
}

// TestInfer_PerCurrencyDefault covers the inferred_tolerance_default precedence
// chain: posting-level inference > per-currency default > zero.
func TestInfer_PerCurrencyDefault(t *testing.T) {
	t.Run("default applies when no posting for currency", func(t *testing.T) {
		// EUR has no posting; the default "EUR:0.005" should apply.
		pos := amtStr(t, "100.00", "USD")
		postings := []ast.Posting{{Account: "Assets:Cash", Amount: &pos}}
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "EUR:0.005"})
		tol, err := tolerance.Infer(postings, opts, []string{"EUR"})
		if err != nil {
			t.Fatalf("Infer: unexpected error: %v", err)
		}
		got := tol["EUR"]
		if got == nil {
			t.Fatalf("Infer: EUR tolerance missing")
		}
		if got.Text('f') != "0.005" {
			t.Errorf("EUR tolerance = %q, want %q", got.Text('f'), "0.005")
		}
	})

	t.Run("posting-level inference wins over per-currency default", func(t *testing.T) {
		// USD has a posting at exp -2 → inferred tol = 0.005.
		// The per-currency default is "USD:0.1" (larger), but posting-level wins.
		pos := amtStr(t, "100.00", "USD")
		postings := []ast.Posting{{Account: "Assets:Cash", Amount: &pos}}
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "USD:0.1"})
		tol, err := tolerance.Infer(postings, opts, []string{"USD"})
		if err != nil {
			t.Fatalf("Infer: unexpected error: %v", err)
		}
		got := tol["USD"]
		if got == nil {
			t.Fatalf("Infer: USD tolerance missing")
		}
		if got.Text('f') != "0.005" {
			t.Errorf("USD tolerance = %q, want %q (posting-level must win)", got.Text('f'), "0.005")
		}
	})

	t.Run("zero entry treated as absent", func(t *testing.T) {
		// The "EUR:0" entry is zero; fall through to zero tolerance.
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "EUR:0.0"})
		tol, err := tolerance.Infer(nil, opts, []string{"EUR"})
		if err != nil {
			t.Fatalf("Infer: unexpected error: %v", err)
		}
		got := tol["EUR"]
		if got == nil {
			t.Fatalf("Infer: EUR tolerance missing")
		}
		if !got.IsZero() {
			t.Errorf("EUR tolerance = %q, want 0 (zero entry must be treated as absent)", got.Text('f'))
		}
	})

	t.Run("negative entry treated as absent", func(t *testing.T) {
		// The "EUR:-0.005" entry is negative; fall through to zero tolerance.
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "EUR:-0.005"})
		tol, err := tolerance.Infer(nil, opts, []string{"EUR"})
		if err != nil {
			t.Fatalf("Infer: unexpected error: %v", err)
		}
		got := tol["EUR"]
		if got == nil {
			t.Fatalf("Infer: EUR tolerance missing")
		}
		if !got.IsZero() {
			t.Errorf("EUR tolerance = %q, want 0 (negative entry must be treated as absent)", got.Text('f'))
		}
	})

	t.Run("missing currency falls through to zero", func(t *testing.T) {
		// Default map has USD; EUR is not present → fall through to zero.
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "USD:0.005"})
		tol, err := tolerance.Infer(nil, opts, []string{"EUR"})
		if err != nil {
			t.Fatalf("Infer: unexpected error: %v", err)
		}
		got := tol["EUR"]
		if got == nil {
			t.Fatalf("Infer: EUR tolerance missing")
		}
		if !got.IsZero() {
			t.Errorf("EUR tolerance = %q, want 0 (missing map entry must fall through to zero)", got.Text('f'))
		}
	})

	t.Run("cost contribution wins over per-currency default", func(t *testing.T) {
		// Posting: 2 GOOG {1.00 USD} at exp -2 on the amount.
		// Units-based USD (from the cash leg): posting at exp -2 → 0.5 * 10^-2 = 0.005.
		// Cost-based USD: |2| * 0.5 * 10^-2 = 0.01.
		// max(0.005, 0.01) = 0.01.
		// Per-currency default "USD:1.0" is NOT consulted because posting-level
		// inference is present. Final tolerance must be 0.01, not 1.0.
		units := amtStr(t, "2", "GOOG")
		perUnit := decimalFromString(t, "1.00")
		usdAmt := amtStr(t, "-2.00", "USD")
		postings := []ast.Posting{
			{
				Account: "Assets:Brokerage",
				Amount:  &units,
				Cost:    &ast.CostSpec{PerUnit: &perUnit, Currency: "USD"},
			},
			{Account: "Assets:Cash", Amount: &usdAmt},
		}
		opts := mustOpts(t, map[string]string{
			"inferred_tolerance_default": "USD:1.0",
			"infer_tolerance_from_cost":  "TRUE",
		})
		tol, err := tolerance.Infer(postings, opts, []string{"USD"})
		if err != nil {
			t.Fatalf("Infer: unexpected error: %v", err)
		}
		got := tol["USD"]
		if got == nil {
			t.Fatalf("Infer: USD tolerance missing")
		}
		want := decimalFromString(t, "0.01")
		if got.Cmp(&want) != 0 {
			t.Errorf("USD tolerance = %s, want 0.01 (cost must win; 1.0 default must not appear)", got.Text('f'))
		}
	})
}

// TestForAmount_Exponents exercises ForAmount for a few representative
// precisions with the default multiplier 0.5.
func TestForAmount_Exponents(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"100.00", "0.005"},
		{"100", "0.5"},
		{"100.001", "0.0005"},
	}
	opts := mustDefaults()
	for _, tc := range cases {
		a := amtStr(t, tc.in, "USD")
		got := tolerance.ForAmount(opts, a)
		if got.Text('f') != tc.want {
			t.Errorf("ForAmount(%q) = %s, want %s", tc.in, got.Text('f'), tc.want)
		}
	}
}

// TestForBalanceAssertion exercises the doubled-factor tolerance used
// for fractional balance assertions, mirroring upstream beancount's
// get_balance_tolerance: tol = 2 * multiplier * 10^expo. The doubled
// factor is upstream's deliberate relaxation for hand-written balance
// assertions where rounding can exceed transaction-internal precision.
// Integer assertions (no fractional digits) take the dedicated
// inferred_tolerance_default lookup path; see
// TestForBalanceAssertion_IntegerUsesPerCurrencyDefault.
func TestForBalanceAssertion(t *testing.T) {
	cases := []struct {
		name string
		in   string
		mult string // empty -> defaults
		want string
	}{
		{name: "exp -1, default mult", in: "100.0", want: "0.1"},
		{name: "exp -2, default mult", in: "100.00", want: "0.01"},
		{name: "exp -3, default mult", in: "100.000", want: "0.001"},
		{name: "exp -2, mult 1.0", in: "100.00", mult: "1.0", want: "0.02"},
		{name: "exp -3, mult 2.0", in: "100.000", mult: "2.0", want: "0.004"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opts *ast.OptionValues
			if tc.mult == "" {
				opts = mustDefaults()
			} else {
				opts = mustOpts(t, map[string]string{"inferred_tolerance_multiplier": tc.mult})
			}
			a := amtStr(t, tc.in, "USD")
			got := tolerance.ForBalanceAssertion(opts, a)
			want := decimalFromString(t, tc.want)
			if got.Cmp(&want) != 0 {
				t.Errorf("ForBalanceAssertion(%q, mult=%q) = %s, want %s", tc.in, tc.mult, got.Text('f'), tc.want)
			}
		})
	}
}

// TestForBalanceAssertion_IntegerUsesPerCurrencyDefault pins the
// upstream-compatible behavior for assertions whose asserted amount has
// no fractional digits: there is no inferrable precision in the
// authored amount, so the tolerance is looked up in
// inferred_tolerance_default rather than computed from
// tolerance_multiplier. Absent (or zero/negative) entries fall through
// to zero, requiring an exact match.
func TestForBalanceAssertion_IntegerUsesPerCurrencyDefault(t *testing.T) {
	t.Run("absent default → exact match (tol=0)", func(t *testing.T) {
		opts := mustDefaults()
		got := tolerance.ForBalanceAssertion(opts, amtStr(t, "101", "USD"))
		if !got.IsZero() {
			t.Errorf("ForBalanceAssertion(101 USD) = %s, want 0", got.Text('f'))
		}
	})

	t.Run("per-currency default applies for integer amount", func(t *testing.T) {
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "USD:0.5"})
		got := tolerance.ForBalanceAssertion(opts, amtStr(t, "101", "USD"))
		want := decimalFromString(t, "0.5")
		if got.Cmp(&want) != 0 {
			t.Errorf("ForBalanceAssertion(101 USD) = %s, want 0.5", got.Text('f'))
		}
	})

	t.Run("per-currency default does not apply to fractional amount", func(t *testing.T) {
		// Posting-level inference must win over inferred_tolerance_default
		// once the amount has fractional digits — the integer special
		// case is only for amounts with zero fractional digits.
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "USD:1.0"})
		got := tolerance.ForBalanceAssertion(opts, amtStr(t, "100.00", "USD"))
		want := decimalFromString(t, "0.01")
		if got.Cmp(&want) != 0 {
			t.Errorf("ForBalanceAssertion(100.00 USD) = %s, want 0.01 (fractional must use doubled factor, not 1.0 default)", got.Text('f'))
		}
	})

	t.Run("zero entry falls through to zero", func(t *testing.T) {
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "USD:0"})
		got := tolerance.ForBalanceAssertion(opts, amtStr(t, "101", "USD"))
		if !got.IsZero() {
			t.Errorf("ForBalanceAssertion(101 USD) = %s, want 0 (zero entry treated as absent)", got.Text('f'))
		}
	})

	t.Run("missing currency in default map falls through to zero", func(t *testing.T) {
		opts := mustOpts(t, map[string]string{"inferred_tolerance_default": "EUR:0.5"})
		got := tolerance.ForBalanceAssertion(opts, amtStr(t, "101", "USD"))
		if !got.IsZero() {
			t.Errorf("ForBalanceAssertion(101 USD) = %s, want 0 (USD not in default map)", got.Text('f'))
		}
	})
}

// TestInfer_ToleranceMultiplierAlias verifies that the deprecated
// alias inferred_tolerance_multiplier and the canonical
// tolerance_multiplier produce identical inferred tolerances. The
// write redirect (see ast.OptionValues.set) means the canonical slot
// receives the value regardless of which name the source ledger used.
func TestInfer_ToleranceMultiplierAlias(t *testing.T) {
	pos := amtStr(t, "100.00", "USD") // exp -2
	postings := []ast.Posting{{Account: "Assets:Cash", Amount: &pos}}

	viaCanonical := mustOpts(t, map[string]string{"tolerance_multiplier": "1.0"})
	viaDeprecated := mustOpts(t, map[string]string{"inferred_tolerance_multiplier": "1.0"})

	tolCanonical, err := tolerance.Infer(postings, viaCanonical, []string{"USD"})
	if err != nil {
		t.Fatalf("Infer via tolerance_multiplier: %v", err)
	}
	tolDeprecated, err := tolerance.Infer(postings, viaDeprecated, []string{"USD"})
	if err != nil {
		t.Fatalf("Infer via inferred_tolerance_multiplier: %v", err)
	}
	if tolCanonical["USD"].Cmp(tolDeprecated["USD"]) != 0 {
		t.Errorf("tolerance via canonical = %s, via deprecated = %s; want equal (alias write redirect)",
			tolCanonical["USD"].Text('f'), tolDeprecated["USD"].Text('f'))
	}

	// Verify the user-set multiplier actually takes effect (sanity check
	// against accidentally falling back to the default).
	viaDefault := mustOpts(t, map[string]string{})
	tolDefault, err := tolerance.Infer(postings, viaDefault, []string{"USD"})
	if err != nil {
		t.Fatalf("Infer with defaults: %v", err)
	}
	if tolCanonical["USD"].Cmp(tolDefault["USD"]) == 0 {
		t.Errorf("tolerance with multiplier=1.0 should differ from default=0.5; both got %s",
			tolCanonical["USD"].Text('f'))
	}
}

// TestWithin pins the |diff| <= tol contract documented on Within,
// including the inclusive boundary on both signs of diff. The error
// path requires triggering apd.BaseContext.Abs failure on pathological
// input (e.g. an overflowing exponent) and is omitted here.
func TestWithin(t *testing.T) {
	cases := []struct {
		name string
		diff string
		tol  string
		want bool
	}{
		{name: "zero diff, zero tol", diff: "0", tol: "0", want: true},
		{name: "diff strictly within tol", diff: "0.001", tol: "0.005", want: true},
		{name: "diff equals tol (positive boundary)", diff: "0.005", tol: "0.005", want: true},
		{name: "diff equals -tol (negative boundary)", diff: "-0.005", tol: "0.005", want: true},
		{name: "diff exceeds tol (positive)", diff: "0.01", tol: "0.005", want: false},
		{name: "diff exceeds tol (negative)", diff: "-0.01", tol: "0.005", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diff := decimalFromString(t, tc.diff)
			tol := decimalFromString(t, tc.tol)
			got, err := tolerance.Within(&diff, &tol)
			if err != nil {
				t.Fatalf("Within(%q, %q): unexpected error: %v", tc.diff, tc.tol, err)
			}
			if got != tc.want {
				t.Errorf("Within(%q, %q) = %v, want %v", tc.diff, tc.tol, got, tc.want)
			}
		})
	}
}
