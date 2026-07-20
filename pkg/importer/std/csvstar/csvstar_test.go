package csvstar

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/google/go-cmp/cmp"

	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/core/printer"
	"github.com/yugui/go-beancount/pkg/importer"
)

// programDecoder decodes a whole config.toml document (kind/name stripped,
// as the real driver would) into the destination config.
func programDecoder(src string) func(dest any) error {
	return func(dest any) error {
		_, err := toml.NewDecoder(bytes.NewBufferString(src)).Decode(dest)
		return err
	}
}

// importerFromProgram builds an importer directly from an inline program
// string, bypassing TOML so behavioural tests can pin the program inline.
func importerFromProgram(t *testing.T, name, program string) (importer.Importer, error) {
	t.Helper()
	return newImporter(name, func(dest any) error {
		cfg, ok := dest.(*config)
		if !ok {
			t.Fatalf("decode dest is %T, want *config", dest)
		}
		cfg.Program = program
		return nil
	})
}

func fixtureInput(t *testing.T, shape string) importer.Input {
	t.Helper()
	path := filepath.Join("testdata", shape, "statement.csv")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return importer.Input{
		Path: path,
		Opener: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		},
	}
}

func inlineInput(body string) importer.Input {
	return importer.Input{
		Path: "statement.csv",
		Opener: func() (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(body)), nil
		},
	}
}

func printDirectives(t *testing.T, dirs []ast.Directive) string {
	t.Helper()
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, dirs); err != nil {
		t.Fatalf("printer.Fprint: %v", err)
	}
	return buf.String()
}

// TestGolden compiles each testdata program and checks that the extracted
// ledger matches the golden output, with zero diagnostics.
func TestGolden(t *testing.T) {
	shapes := []string{
		"simple",
		"headerless",
		"split",
		"exclude",
		"currencysuffix",
		"debitcredit",
		"apply",
		"impl_shapes",
		"multidirective",
		"optional",
		"encoding",
		"rowhash_global",
		"program_file",
		"callback_parse",
		"fxrate",
	}
	for _, shape := range shapes {
		t.Run(shape, func(t *testing.T) {
			cfgSrc, err := os.ReadFile(filepath.Join("testdata", shape, "config.toml"))
			if err != nil {
				t.Fatalf("read config: %v", err)
			}
			imp, err := newImporter(shape, programDecoder(string(cfgSrc)))
			if err != nil {
				t.Fatalf("newImporter: %v", err)
			}
			in := fixtureInput(t, shape)
			if !imp.Identify(context.Background(), in) {
				t.Fatal("Identify returned false")
			}
			out, err := imp.Extract(context.Background(), in)
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if len(out.Diagnostics) != 0 {
				t.Fatalf("unexpected diagnostics: %+v", out.Diagnostics)
			}
			got := printDirectives(t, out.Directives)

			want, err := os.ReadFile(filepath.Join("testdata", shape, "expected.beancount"))
			if err != nil {
				t.Fatalf("read expected: %v", err)
			}
			if diff := cmp.Diff(string(want), got); diff != "" {
				t.Errorf("ledger mismatch (-want +got):\n%s", diff)
			}

			// Idempotency: repeated Extract calls on the same Importer
			// produce identical output.
			out2, err := imp.Extract(context.Background(), in)
			if err != nil {
				t.Fatalf("second Extract: %v", err)
			}
			if diff := cmp.Diff(got, printDirectives(t, out2.Directives)); diff != "" {
				t.Errorf("second Extract differs from the first (-first +second):\n%s", diff)
			}
		})
	}
}

// TestTranslations exercises map_value(strict=True): a row whose category
// misses the translation table is dropped with csvstar-unmapped, while
// matching rows still emit.
func TestTranslations(t *testing.T) {
	const shape = "translations"
	cfgSrc, err := os.ReadFile(filepath.Join("testdata", shape, "config.toml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	imp, err := newImporter(shape, programDecoder(string(cfgSrc)))
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	in := fixtureInput(t, shape)
	out, err := imp.Extract(context.Background(), in)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want exactly one csvstar-unmapped diagnostic", out.Diagnostics)
	}
	if out.Diagnostics[0].Code != "csvstar-unmapped" {
		t.Errorf("diagnostic code = %q, want csvstar-unmapped", out.Diagnostics[0].Code)
	}
	got := printDirectives(t, out.Directives)
	want, err := os.ReadFile(filepath.Join("testdata", shape, "expected.beancount"))
	if err != nil {
		t.Fatalf("read expected: %v", err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("ledger mismatch (-want +got):\n%s", diff)
	}
}

// TestCounterAccountHint drives hint("account") through importer.Input.Hints,
// overriding the or_else fallback.
func TestCounterAccountHint(t *testing.T) {
	const shape = "counteraccount"
	cfgSrc, err := os.ReadFile(filepath.Join("testdata", shape, "config.toml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	imp, err := newImporter(shape, programDecoder(string(cfgSrc)))
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	in := fixtureInput(t, shape)
	in.Hints = map[string]string{"account": "Assets:Wallet"}
	out, err := imp.Extract(context.Background(), in)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", out.Diagnostics)
	}
	got := printDirectives(t, out.Directives)
	want, err := os.ReadFile(filepath.Join("testdata", shape, "expected.beancount"))
	if err != nil {
		t.Fatalf("read expected: %v", err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("ledger mismatch (-want +got):\n%s", diff)
	}
}

// TestOptionalWithoutFallbackDrops is the non-optional variant of the
// "optional" golden shape: without optional(), a malformed ref amount drops
// the row instead of falling back.
func TestOptionalWithoutFallbackDrops(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
amt = amount(parse_amount(column("Amount")), currency = "USD")
detail = column("Detail")

def parse_ref(detail):
    m = split(detail, "ref (?P<num>.+)")
    if not m:
        return None
    return amount(parse_amount(m["num"]), currency = "USD")

ref_amt = apply(parse_ref, detail, kind = "amount")

def build(ctx, date, amt, ref_amt):
    return txn(
        date = date,
        narration = "with ref",
        postings = [
            posting("Assets:Checking", amount = amt),
            posting("Assets:Ref", amount = ref_amt),
        ],
    )

emit(implementation = build, date = date, amt = amt, ref_amt = ref_amt)
`
	imp, err := importerFromProgram(t, "optional-drop", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Detail,Amount\n" +
		"2024-11-01,ref 12.34,-12.34\n" +
		"2024-11-02,ref bogus,-56.78\n" +
		"2024-11-03,ref 99.00,-99.00\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Directives) != 2 {
		t.Fatalf("directives = %d, want 2 (the malformed row must drop)", len(out.Directives))
	}
	if len(out.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want exactly one", out.Diagnostics)
	}
	if !strings.Contains(out.Diagnostics[0].Message, "[dep ref_amt at") {
		t.Errorf("diagnostic message = %q, want it to contain \"[dep ref_amt at\"", out.Diagnostics[0].Message)
	}
}

// TestDepSoftFailAnnotatesPosition checks that an emit() dependency
// soft-fail drops the row and annotates the diagnostic with the dep name
// and its .star creation position.
func TestDepSoftFailAnnotatesPosition(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
amt = amount(parse_amount(column("Amount")), currency = "USD")

def build(ctx, date, amt):
    return txn(date = date, narration = "x", postings = [posting("Assets:Checking", amount = amt)])

emit(implementation = build, date = date, amt = amt)
`
	imp, err := importerFromProgram(t, "dep-soft-fail", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Amount\n2024-01-01,bogus\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Directives) != 0 {
		t.Fatalf("directives = %d, want 0", len(out.Directives))
	}
	if len(out.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want exactly one", out.Diagnostics)
	}
	msg := out.Diagnostics[0].Message
	if !depSoftFailSuffix.MatchString(msg) {
		t.Errorf("diagnostic message = %q, want it to end with \" [dep amt at <file>:<line>]\" (no column)", msg)
	}
}

// depSoftFailSuffix matches the " [dep <name> at <file>:<line>]" suffix
// (csvstar spec §7.7): the position is Filename():Line only, with no
// trailing ":<col>".
var depSoftFailSuffix = regexp.MustCompile(`\[dep amt at [^:]+:[0-9]+\]$`)

// wantCallbackDiag asserts that out has exactly one Diagnostic, that it
// carries code csvstar-callback and a message containing every string in
// substrs, and that Extract still produced wantDirectives directives (the
// row-scoped diagnostic drops only the offending row; csvstar spec §15.1).
func wantCallbackDiag(t *testing.T, out importer.Output, wantDirectives int, substrs ...string) {
	t.Helper()
	if len(out.Directives) != wantDirectives {
		t.Errorf("directives = %d, want %d (other rows must still emit)", len(out.Directives), wantDirectives)
	}
	if len(out.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want exactly one", out.Diagnostics)
	}
	d := out.Diagnostics[0]
	if d.Code != diagCallback {
		t.Errorf("diagnostic code = %q, want %q", d.Code, diagCallback)
	}
	for _, s := range substrs {
		if !strings.Contains(d.Message, s) {
			t.Errorf("diagnostic message = %q, want it to contain %q", d.Message, s)
		}
	}
}

// TestCallbackFail checks that fail(...) inside a callback drops only the
// offending row with a csvstar-callback diagnostic (csvstar spec §15.1);
// Extract itself succeeds and other rows still emit.
func TestCallbackFail(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
trigger = column("Trigger")

def build(ctx, date, trigger):
    if trigger == "yes":
        fail("boom")
    return txn(date = date, narration = "n", postings = [posting("Assets:Checking")])

emit(implementation = build, date = date, trigger = trigger)
`
	imp, err := importerFromProgram(t, "callback-fail", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Trigger\n2024-01-01,no\n2024-01-02,yes\n2024-01-03,no\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	wantCallbackDiag(t, out, 2, "boom")
}

// TestApplyWrongReturnType checks that an apply() callback returning the
// wrong type soft-fails the apply key, dropping only that row with a
// csvstar-callback diagnostic naming apply and the function.
func TestApplyWrongReturnType(t *testing.T) {
	const prog = `
def bad(trigger):
    if trigger == "yes":
        return 123
    return "ok"

date = parse_date(column("Date"), "2006-01-02")
trigger = column("Trigger")
k = apply(bad, trigger)

def build(ctx, date, k):
    return txn(date = date, narration = k, postings = [posting("Assets:Checking")])

emit(implementation = build, date = date, k = k)
`
	imp, err := importerFromProgram(t, "apply-bad-return", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Trigger\n2024-01-01,no\n2024-01-02,yes\n2024-01-03,no\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	wantCallbackDiag(t, out, 2, "apply", "bad")
}

// TestEmitImplementationWrongReturnType checks that an
// emit(implementation=) callback returning the wrong type drops only that
// row with a csvstar-callback diagnostic.
func TestEmitImplementationWrongReturnType(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
trigger = column("Trigger")

def build(ctx, date, trigger):
    if trigger == "yes":
        return 42
    return txn(date = date, narration = "n", postings = [posting("Assets:Checking")])

emit(implementation = build, date = date, trigger = trigger)
`
	imp, err := importerFromProgram(t, "emit-bad-return", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Trigger\n2024-01-01,no\n2024-01-02,yes\n2024-01-03,no\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	wantCallbackDiag(t, out, 2, "emit", "build")
}

// TestAmountCurrencyMismatch checks that adding two amountValues with
// conflicting currencies inside a callback drops only that row with a
// csvstar-callback diagnostic.
func TestAmountCurrencyMismatch(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
a = amount(parse_amount(column("A")), currency = "USD")
b = amount(parse_amount(column("B")), currency = "EUR")
trigger = column("Trigger")

def build(ctx, date, a, b, trigger):
    if trigger == "yes":
        x = a + b
        return txn(date = date, narration = "n", postings = [posting("Assets:Checking", amount = x)])
    return txn(date = date, narration = "ok", postings = [posting("Assets:Checking", amount = a)])

emit(implementation = build, date = date, a = a, b = b, trigger = trigger)
`
	imp, err := importerFromProgram(t, "currency-mismatch", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,A,B,Trigger\n2024-01-01,10.00,5.00,no\n2024-01-02,10.00,5.00,yes\n2024-01-03,10.00,5.00,no\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	wantCallbackDiag(t, out, 2, "currency mismatch")
}

// TestLoadingPhaseBuiltinInCallback_Column checks that calling a
// loading-phase builtin (column()) from inside a per-row callback drops
// only that row with a csvstar-callback diagnostic naming the builtin
// (csvstar spec §15.1). rowhash() no longer exists as of §15.4, so this
// case now exercises the guard through column() instead.
func TestLoadingPhaseBuiltinInCallback_Column(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
trigger = column("Trigger")

def build(ctx, date, trigger):
    if trigger == "yes":
        column("Date")
        return None
    return txn(date = date, narration = "n", postings = [posting("Assets:Checking")])

emit(implementation = build, date = date, trigger = trigger)
`
	imp, err := importerFromProgram(t, "phase-guard-column", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Trigger\n2024-01-01,no\n2024-01-02,yes\n2024-01-03,no\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	wantCallbackDiag(t, out, 2, "loading-phase builtin called from a per-row callback", "column")
}

// TestValueLevelMetaDescribesKeyType checks that passing a starKey (closed
// over from the top level, bypassing emit's dep resolution) as a txn meta
// value is reported by its full Starlark type, not its kind — the kind
// ("string") looks like a real string and actively misleads. The error
// drops only the offending row (csvstar spec §15.1).
func TestValueLevelMetaDescribesKeyType(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
trigger = column("Trigger")
k = column("Other")

def build(ctx, date, trigger):
    if trigger == "yes":
        return txn(
            date = date,
            narration = "n",
            postings = [posting("Assets:Checking")],
            meta = {"note": k},
        )
    return txn(date = date, narration = "ok", postings = [posting("Assets:Checking")])

emit(implementation = build, date = date, trigger = trigger)
`
	imp, err := importerFromProgram(t, "meta-key-type", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Trigger,Other\n2024-01-01,no,x\n2024-01-02,yes,x\n2024-01-03,no,x\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	wantCallbackDiag(t, out, 2, "csvstar.key")
}

// TestCtxWarn checks that ctx.warn(msg, code=...) records a Warning
// diagnostic (csvstar spec §15.4) without dropping the row.
func TestCtxWarn(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")

def build(ctx, date):
    ctx.warn("heads up", code = "csvstar-heads-up")
    return txn(date = date, narration = "n", postings = [posting("Assets:Checking")])

emit(implementation = build, date = date)
`
	imp, err := importerFromProgram(t, "ctx-warn", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date\n2024-01-01\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Directives) != 1 {
		t.Fatalf("directives = %d, want 1 (a warning must not drop the row)", len(out.Directives))
	}
	if len(out.Diagnostics) != 1 {
		t.Fatalf("diagnostics = %+v, want exactly one", out.Diagnostics)
	}
	d := out.Diagnostics[0]
	if d.Severity != ast.Warning {
		t.Errorf("severity = %v, want Warning", d.Severity)
	}
	if d.Code != "csvstar-heads-up" {
		t.Errorf("code = %q, want csvstar-heads-up", d.Code)
	}
	if !strings.Contains(d.Message, "heads up") {
		t.Errorf("message = %q, want it to contain \"heads up\"", d.Message)
	}
}

// TestApplyErrorSwallowedByOptional checks that optional() swallows an
// apply() callback's soft-fail (a csvstar-callback diagnostic), keeping
// the row on its fallback shape with no diagnostic.
func TestApplyErrorSwallowedByOptional(t *testing.T) {
	const prog = `
def bad(x):
    fail("boom")

date = parse_date(column("Date"), "2006-01-02")
k = optional(apply(bad, column("X")))

def build(ctx, date, k):
    if k == "":
        return txn(date = date, narration = "fallback", postings = [posting("Assets:Checking")])
    return txn(date = date, narration = k, postings = [posting("Assets:Checking")])

emit(implementation = build, date = date, k = k)
`
	imp, err := importerFromProgram(t, "apply-optional", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,X\n2024-01-01,hello\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", out.Diagnostics)
	}
	got := printDirectives(t, out.Directives)
	if !strings.Contains(got, "fallback") {
		t.Errorf("output = %q, want it to contain the fallback narration", got)
	}
}

// TestAmountValueMethods exercises .abs/.round/.floor/.ceil/.scale/.div
// (csvstar spec §15.3) via a program, asserting the printed amounts.
func TestAmountValueMethods(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
amt = amount(parse_amount(column("Amount")), currency = "USD")

def build(ctx, date, amt):
    return txn(
        date = date,
        narration = "methods",
        postings = [
            posting("Assets:Abs", amount = amt.abs()),
            posting("Assets:Round", amount = amt.round(2)),
            posting("Assets:Floor", amount = amt.floor(2)),
            posting("Assets:Ceil", amount = amt.ceil(2)),
            posting("Assets:Scale", amount = amt.scale(2)),
            posting("Assets:Div", amount = amt.div(4, 2)),
        ],
    )

emit(implementation = build, date = date, amt = amt)
`
	imp, err := importerFromProgram(t, "amount-methods", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Amount\n2024-01-01,-100.125\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", out.Diagnostics)
	}
	got := printDirectives(t, out.Directives)
	const want = `2024-01-01 * "methods"
  Assets:Abs                             100.125 USD
  Assets:Round                           -100.12 USD
  Assets:Floor                           -100.13 USD
  Assets:Ceil                            -100.12 USD
  Assets:Scale                          -200.250 USD
  Assets:Div                              -25.03 USD
`
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ledger mismatch (-want +got):\n%s", diff)
	}
}

// TestSplitNoMatchFalsy checks that value-mode split()'s no-match result
// is an empty, Starlark-falsy dict.
func TestSplitNoMatchFalsy(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
amt = parse_amount(column("Amount"))
detail = column("Detail")

def build(ctx, date, amt, detail):
    m = split(detail, "REF:(?P<ref>[0-9]+)")
    if not m:
        narr = "no ref"
    else:
        narr = "ref " + m["ref"]
    return txn(
        date = date,
        narration = narr,
        postings = [posting("Assets:Checking", amount = amount(amt, currency = "USD"))],
    )

emit(implementation = build, date = date, amt = amt, detail = detail)
`
	imp, err := importerFromProgram(t, "split-no-match", prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	const body = "Date,Detail,Amount\n2024-01-01,nothing here,-5.00\n2024-01-02,REF:42,-6.00\n"
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", out.Diagnostics)
	}
	got := printDirectives(t, out.Directives)
	if !strings.Contains(got, `"no ref"`) || !strings.Contains(got, `"ref 42"`) {
		t.Errorf("output = %q, want both the no-match and matched narrations", got)
	}
}

// extractOne compiles prog with body and returns its single-row printed
// ledger, requiring zero diagnostics — a shared helper for the §16 decimal
// tests below.
func extractOne(t *testing.T, name, prog, body string) string {
	t.Helper()
	imp, err := importerFromProgram(t, name, prog)
	if err != nil {
		t.Fatalf("newImporter: %v", err)
	}
	out, err := imp.Extract(context.Background(), inlineInput(body))
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(out.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", out.Diagnostics)
	}
	return printDirectives(t, out.Directives)
}

// TestDecimalArithmetic checks csvstar.decimal's +, -, *, / against another
// decimal and against int/float operands in both orders (csvstar spec
// §16.1), plus unary -.
func TestDecimalArithmetic(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")

def build(ctx, date):
    a = decimal(2)
    b = decimal(3)
    return txn(
        date = date,
        narration = "arith",
        postings = [
            posting("Assets:Add", amount = amount(a + b, currency = "USD")),
            posting("Assets:AddIntR", amount = amount(a + 3, currency = "USD")),
            posting("Assets:AddIntL", amount = amount(3 + a, currency = "USD")),
            posting("Assets:AddFloatR", amount = amount(a + 3.5, currency = "USD")),
            posting("Assets:AddFloatL", amount = amount(3.5 + a, currency = "USD")),
            posting("Assets:Sub", amount = amount(decimal(10) - decimal(3), currency = "USD")),
            posting("Assets:Mul", amount = amount(a * b, currency = "USD")),
            posting("Assets:Div", amount = amount(decimal(10) / decimal(4), currency = "USD")),
            posting("Assets:Neg", amount = amount(-a, currency = "USD")),
        ],
    )

emit(implementation = build, date = date)
`
	got := extractOne(t, "decimal-arith", prog, "Date\n2024-01-01\n")
	const want = `2024-01-01 * "arith"
  Assets:Add                                   5 USD
  Assets:AddIntR                               5 USD
  Assets:AddIntL                               5 USD
  Assets:AddFloatR                           5.5 USD
  Assets:AddFloatL                           5.5 USD
  Assets:Sub                                   7 USD
  Assets:Mul                                   6 USD
  Assets:Div                                 2.5 USD
  Assets:Neg                                  -2 USD
`
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ledger mismatch (-want +got):\n%s", diff)
	}
}

// TestDecimalComparisonAndTruth checks decimal ordering (decimal vs
// decimal) and the `if d:` non-zero truth idiom (csvstar spec §16.1).
func TestDecimalComparisonAndTruth(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")

def build(ctx, date):
    gt = decimal(5) > decimal(3)
    truthy = "yes" if decimal(5) else "no"
    falsy = "yes" if decimal(0) else "no"
    narr = "gt=" + str(gt) + " truthy=" + truthy + " falsy=" + falsy
    return txn(date = date, narration = narr, postings = [posting("Assets:Checking")])

emit(implementation = build, date = date)
`
	got := extractOne(t, "decimal-cmp", prog, "Date\n2024-01-01\n")
	if !strings.Contains(got, `"gt=True truthy=yes falsy=no"`) {
		t.Errorf("output = %q, want narration \"gt=True truthy=yes falsy=no\"", got)
	}
}

// TestDecimalStrFloorCeilRoundDefaults checks str(decimal) and that
// .floor/.ceil/.round default digits to 0, with .round's half-even
// rounding (csvstar spec §16.1/§16.2).
func TestDecimalStrFloorCeilRoundDefaults(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")

def build(ctx, date):
    s = str(decimal("12.345"))
    floor_d = str(decimal("2.5").floor())
    ceil_d = str(decimal("2.5").ceil())
    round_even = str(decimal("2.5").round())
    round_up = str(decimal("3.5").round())
    narr = "s=" + s + " floor=" + floor_d + " ceil=" + ceil_d + " round25=" + round_even + " round35=" + round_up
    return txn(date = date, narration = narr, postings = [posting("Assets:Checking")])

emit(implementation = build, date = date)
`
	got := extractOne(t, "decimal-str-quantize", prog, "Date\n2024-01-01\n")
	const wantNarr = `"s=12.345 floor=2 ceil=3 round25=2 round35=4"`
	if !strings.Contains(got, wantNarr) {
		t.Errorf("output = %q, want narration %s", got, wantNarr)
	}
}

// TestDecimalFloatExactness checks the float-boundary conversion rule
// (csvstar spec §16 preamble): a float literal converts to exactly what
// was written, via its shortest round-trip decimal text.
func TestDecimalFloatExactness(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")

def build(ctx, date):
    a = str(decimal(0.1))
    b = str(decimal(150.0))
    narr = "a=" + a + " b=" + b
    return txn(date = date, narration = narr, postings = [posting("Assets:Checking")])

emit(implementation = build, date = date)
`
	got := extractOne(t, "decimal-float-exact", prog, "Date\n2024-01-01\n")
	if !strings.Contains(got, `"a=0.1 b=150"`) {
		t.Errorf("output = %q, want narration \"a=0.1 b=150\"", got)
	}
}

// TestAmountNumberIsDecimal checks that amountValue.number is now a
// csvstar.decimal supporting arithmetic directly, not a string (csvstar
// spec §16.2, BREAKING).
func TestAmountNumberIsDecimal(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
amt = amount(parse_amount(column("Amount")), currency = "USD")

def build(ctx, date, amt):
    plus_one = amt.number + decimal(1)
    return txn(
        date = date,
        narration = "n",
        postings = [posting("Assets:Checking", amount = amount(plus_one, currency = "USD"))],
    )

emit(implementation = build, date = date, amt = amt)
`
	got := extractOne(t, "amount-number-decimal", prog, "Date,Amount\n2024-01-01,10.50\n")
	if !strings.Contains(got, "11.50 USD") {
		t.Errorf("output = %q, want an 11.50 USD posting (amt.number + decimal(1))", got)
	}
}

// TestAmountScaleDivFloatAndDecimalArgs checks that .scale/.div accept
// float and decimal factors/divisors, and that .round/.floor/.ceil default
// digits to 0 (csvstar spec §16.2).
func TestAmountScaleDivFloatAndDecimalArgs(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
amt = amount(parse_amount(column("Amount")), currency = "USD")

def build(ctx, date, amt):
    return txn(
        date = date,
        narration = "n",
        postings = [
            posting("Assets:ScaleFloat", amount = amt.scale(1.5)),
            posting("Assets:ScaleDecimal", amount = amt.scale(decimal(2))),
            posting("Assets:DivFloat", amount = amt.div(2.5, 2)),
            posting("Assets:DivDecimal", amount = amt.div(decimal(4), 2)),
            posting("Assets:RoundDefault", amount = amt.round()),
            posting("Assets:FloorDefault", amount = amt.floor()),
            posting("Assets:CeilDefault", amount = amt.ceil()),
        ],
    )

emit(implementation = build, date = date, amt = amt)
`
	got := extractOne(t, "amount-scale-div", prog, "Date,Amount\n2024-01-01,10.256\n")
	const want = `2024-01-01 * "n"
  Assets:ScaleFloat                      15.3840 USD
  Assets:ScaleDecimal                     20.512 USD
  Assets:DivFloat                           4.10 USD
  Assets:DivDecimal                         2.56 USD
  Assets:RoundDefault                         10 USD
  Assets:FloorDefault                         10 USD
  Assets:CeilDefault                          11 USD
`
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ledger mismatch (-want +got):\n%s", diff)
	}
}

// TestAmountDecimalConstruction checks value-mode amount(a, currency=)
// accepting a decimal a (csvstar spec §16.2); the missing-currency error
// path is covered by TestAmountDecimalMissingCurrency (config_test.go).
func TestAmountDecimalConstruction(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")

def build(ctx, date):
    a = amount(decimal("42.5"), currency = "JPY")
    return txn(date = date, narration = "n", postings = [posting("Assets:Checking", amount = a)])

emit(implementation = build, date = date)
`
	got := extractOne(t, "amount-decimal-construction", prog, "Date\n2024-01-01\n")
	if !strings.Contains(got, "42.5 JPY") {
		t.Errorf("output = %q, want a 42.5 JPY posting", got)
	}
}

// TestCostPerUnitDecimal checks that cost(per_unit=) accepts a decimal
// directly (csvstar spec §16.3).
func TestCostPerUnitDecimal(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")

def build(ctx, date):
    c = cost(per_unit = decimal("10.00"), currency = "USD")
    return txn(
        date = date,
        narration = "n",
        postings = [posting("Assets:Trading:FOO", amount = amount(decimal(3), currency = "FOO"), cost = c)],
    )

emit(implementation = build, date = date)
`
	got := extractOne(t, "cost-per-unit-decimal", prog, "Date\n2024-01-01\n")
	if !strings.Contains(got, "{10.00 USD}") {
		t.Errorf("output = %q, want a {10.00 USD} cost", got)
	}
}

// TestAbsBuiltin checks predeclared abs(x) on a decimal, a csvstar.amount
// (delegating to .abs()), and an int (delegating to the Starlark universe
// builtin it shadows) (csvstar spec §16.4).
func TestAbsBuiltin(t *testing.T) {
	const prog = `
date = parse_date(column("Date"), "2006-01-02")
amt = amount(parse_amount(column("Amount")), currency = "USD")

def build(ctx, date, amt):
    d = str(abs(decimal(-5)))
    i = str(abs(-7))
    return txn(
        date = date,
        narration = "d=" + d + " i=" + i,
        postings = [posting("Assets:AbsAmt", amount = abs(amt))],
    )

emit(implementation = build, date = date, amt = amt)
`
	got := extractOne(t, "abs-builtin", prog, "Date,Amount\n2024-01-01,-9.50\n")
	if !strings.Contains(got, `"d=5 i=7"`) || !strings.Contains(got, "9.50 USD") {
		t.Errorf("output = %q, want narration \"d=5 i=7\" and a 9.50 USD posting", got)
	}
}
