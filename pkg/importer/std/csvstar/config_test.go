package csvstar

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newImporterFromProgram(t *testing.T, program string) error {
	t.Helper()
	_, err := importerFromProgram(t, "cfgtest", program)
	return err
}

func wantErrContains(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("newImporter: got nil error, want one containing %q", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("newImporter error = %q, want it to contain %q", err.Error(), substr)
	}
}

func TestNilDecoder(t *testing.T) {
	_, err := newImporter("x", nil)
	wantErrContains(t, err, "nil decoder")
}

func TestBothProgramFieldsSet(t *testing.T) {
	_, err := newImporter("x", func(dest any) error {
		cfg := dest.(*config)
		cfg.Program = "date = parse_date(column(\"D\"), \"2006-01-02\")"
		cfg.ProgramFile = "x.star"
		return nil
	})
	wantErrContains(t, err, "mutually exclusive")
}

func TestNeitherProgramFieldSet(t *testing.T) {
	_, err := newImporter("x", func(dest any) error { return nil })
	wantErrContains(t, err, "one of program or program_file is required")
}

func TestUnknownOptionsKwarg(t *testing.T) {
	err := newImporterFromProgram(t, `
options(bogus = 1)
date = parse_date(column("D"), "2006-01-02")
amt = parse_amount(column("A"))
emit_transaction(date = date, amount = amt, currency = "USD", account = "Assets:X")
`)
	wantErrContains(t, err, "bogus")
}

func TestOptionsAfterStep(t *testing.T) {
	err := newImporterFromProgram(t, `
column("D")
options(delimiter = ";")
`)
	wantErrContains(t, err, "must precede all pipeline steps")
}

func TestOptionsCalledTwice(t *testing.T) {
	err := newImporterFromProgram(t, `
options(delimiter = ";")
options(delimiter = ",")
`)
	wantErrContains(t, err, "called twice")
}

func TestNoTerminal(t *testing.T) {
	err := newImporterFromProgram(t, `column("D")`)
	wantErrContains(t, err, "must call emit or emit_transaction exactly once")
}

func TestTwoTerminals(t *testing.T) {
	err := newImporterFromProgram(t, `
date = parse_date(column("D"), "2006-01-02")
amt = parse_amount(column("A"))
emit_transaction(date = date, amount = amt, currency = "USD", account = "Assets:X")
emit_transaction(date = date, amount = amt, currency = "USD", account = "Assets:Y")
`)
	wantErrContains(t, err, "terminal already set")
}

func TestUnknownKwargOnStepBuiltin(t *testing.T) {
	err := newImporterFromProgram(t, `
parse_amount(column("A"), splt_currency = True)
`)
	wantErrContains(t, err, "splt_currency")
}

// TestKindMismatch checks that a wrong-kind key argument (a string key
// where an amount key is required) is reported by kind, not by a generic
// type error.
func TestKindMismatch(t *testing.T) {
	err := newImporterFromProgram(t, `
add_amounts(column("a"), column("b"))
`)
	wantErrContains(t, err, "expects amount key")
}

// TestStringKeyNonStrNonKeyArg checks that a non-string, non-key argument
// in a string-key position is reported by kind.
func TestStringKeyNonStrNonKeyArg(t *testing.T) {
	err := newImporterFromProgram(t, `
required(123)
`)
	wantErrContains(t, err, "expects string key")
}

func TestApplyBogusKind(t *testing.T) {
	err := newImporterFromProgram(t, `
def f(x):
    return x
apply(f, column("a"), kind = "bogus")
`)
	wantErrContains(t, err, `kind must be "string" or "amount"`)
}

// TestTemplateUndefined checks that a retired builtin (csvstar spec
// §17.2 — template is representative of the 14 removed names) now fails
// to resolve like any other typo, rather than surfacing a stale
// per-builtin error.
func TestTemplateUndefined(t *testing.T) {
	err := newImporterFromProgram(t, `x = template("{{x}}", {})`)
	wantErrContains(t, err, "undefined: template")
}

func TestDelimiterTooLong(t *testing.T) {
	err := newImporterFromProgram(t, `options(delimiter = "ab")`)
	wantErrContains(t, err, "exactly one rune")
}

func TestUnknownEncoding(t *testing.T) {
	err := newImporterFromProgram(t, `options(encoding = "NoSuchEncoding")`)
	wantErrContains(t, err, "not a recognised IANA charset name")
}

func TestLoadEscapesBaseDir(t *testing.T) {
	cfgSrc, err := os.ReadFile(filepath.Join("testdata", "load_escape", "config.toml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	_, err = newImporter("load_escape", programDecoder(string(cfgSrc)))
	wantErrContains(t, err, "outside program directory")
}

func TestLoadCycle(t *testing.T) {
	cfgSrc, err := os.ReadFile(filepath.Join("testdata", "load_cycle", "config.toml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	_, err = newImporter("load_cycle", programDecoder(string(cfgSrc)))
	wantErrContains(t, err, "cycle")
}

// TestLoadCycleMismatchedSpelling checks that a cycle expressed through two
// different (but equivalent, after resolution) spellings of the same
// module path is caught at the first repeated visit, not after an extra,
// redundant re-execution of the module — i.e. that the loader's cache and
// in-progress marker are keyed by the resolved path, not the raw module
// string. main.star loads "a.star"; a.star loads "./b.star"; b.star loads
// "./a.star" (a different spelling of the same file main.star already has
// in progress), closing the cycle there. Keying by the raw string instead
// misses that match, re-executes a.star once more, and only reports the
// cycle a level later, on b.star's own "./b.star" re-load.
func TestLoadCycleMismatchedSpelling(t *testing.T) {
	cfgSrc, err := os.ReadFile(filepath.Join("testdata", "load_cycle_spelling", "config.toml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	_, err = newImporter("load_cycle_spelling", programDecoder(string(cfgSrc)))
	wantErrContains(t, err, `load "./a.star": cycle`)
}

func TestProgramFileMissing(t *testing.T) {
	_, err := newImporter("x", func(dest any) error {
		cfg := dest.(*config)
		cfg.ProgramFile = "testdata/does_not_exist.star"
		return nil
	})
	wantErrContains(t, err, "read program")
}

// TestValueModeEagerLoadError checks that a phase-polymorphic builtin
// called with a plain (non-Key) bad constant at the top level computes
// eagerly and fails as an ordinary load error (csvstar spec §15.2).
func TestValueModeEagerLoadError(t *testing.T) {
	err := newImporterFromProgram(t, `
x = parse_date("not-a-date", "2006-01-02")
date = parse_date(column("D"), "2006-01-02")
amt = parse_amount(column("A"))
emit_transaction(date = date, amount = amt, currency = "USD", account = "Assets:X")
`)
	wantErrContains(t, err, "cannot parse date")
}

// TestParseDateCodeRejectedInValueMode checks that code= is rejected when
// parse_date is called in value mode (a plain string, not a key).
func TestParseDateCodeRejectedInValueMode(t *testing.T) {
	err := newImporterFromProgram(t, `
x = parse_date("2024-01-01", "2006-01-02", code = "csvstar-custom")
date = parse_date(column("D"), "2006-01-02")
amt = parse_amount(column("A"))
emit_transaction(date = date, amount = amt, currency = "USD", account = "Assets:X")
`)
	wantErrContains(t, err, "code is only valid with key arguments")
}

// TestParseAmountCodeRejectedInValueMode is TestParseDateCodeRejectedInValueMode
// for parse_amount.
func TestParseAmountCodeRejectedInValueMode(t *testing.T) {
	err := newImporterFromProgram(t, `
x = parse_amount("12.34", code = "csvstar-custom")
date = parse_date(column("D"), "2006-01-02")
amt = parse_amount(column("A"))
emit_transaction(date = date, amount = amt, currency = "USD", account = "Assets:X")
`)
	wantErrContains(t, err, "code is only valid with key arguments")
}

// TestRowhashUndefined checks that rowhash() no longer exists as a
// builtin (csvstar spec §15.4: removed in favor of ctx.rowhash): a program
// referencing it fails to resolve, a load error.
func TestRowhashUndefined(t *testing.T) {
	err := newImporterFromProgram(t, `x = rowhash()`)
	wantErrContains(t, err, "undefined: rowhash")
}

// TestDecimalBadString checks that decimal("bad") is a load error naming
// the invalid text (csvstar spec §16.1).
func TestDecimalBadString(t *testing.T) {
	err := newImporterFromProgram(t, `x = decimal("bad")`)
	wantErrContains(t, err, "invalid number")
}

// TestDecimalNaNRejected checks that decimal(float("nan")) is a load error
// (csvstar spec §16.1: NaN/±Inf floats are rejected everywhere).
func TestDecimalNaNRejected(t *testing.T) {
	err := newImporterFromProgram(t, `x = decimal(float("nan"))`)
	wantErrContains(t, err, "must be finite")
}

// TestDecimalDivisionByZero checks that decimal division by zero is a
// load error at the top level (csvstar spec §16.1).
func TestDecimalDivisionByZero(t *testing.T) {
	err := newImporterFromProgram(t, `x = decimal(1) / decimal(0)`)
	wantErrContains(t, err, "division")
}

// TestAmountDecimalMissingCurrency checks that value-mode amount(a,
// currency=) requires a non-empty currency when a is a decimal (csvstar
// spec §16.2).
func TestAmountDecimalMissingCurrency(t *testing.T) {
	err := newImporterFromProgram(t, `x = amount(decimal(5))`)
	wantErrContains(t, err, "currency is required for a decimal input")
}
