// Package csvstar is the CSV/TSV importer configured by a Starlark program
// rather than TOML fields. It registers an
// [github.com/yugui/go-beancount/pkg/importer.Factory] under the kind
// "csv-star"; each factory call compiles one program into a
// fully-configured importer for a single CSV/TSV shape.
//
// # Type vocabulary
//
// Function signatures below use these documentation types:
//
//	Key[T]        a pipeline handle (T ∈ str, Date, Amount, AmountValue);
//	               opaque, never a row value itself — see "Loading phase
//	               only" below
//	str, int, bool a plain Starlark value
//	float          accepted only at a decimal boundary (see "The float
//	               boundary" below); never produced by csvstar itself
//	Decimal        csvstar's arbitrary-precision decimal value
//	Date           a go.starlark.net/lib/time Time value
//	Amount         a number+currency value (csvstar.amount); Key[Amount]
//	               is a pre-attachment "raw amount" key, Key[AmountValue]
//	               is the same shape after currency is fixed by amount(...)
//	NumberFormat   the opaque result of number_format(...)
//	Exclude        the opaque result of exclude(...)
//	Txn, Bal, Posting, Cost, Price
//	               opaque directive-construction values
//	Row            dict[str,str]
//	None           Starlark's None
//
// # Loading phase and the callback split
//
// The program executes exactly once, at importer construction — like
// evaluating a build file. A loading-phase builtin does not read row data;
// it returns a Key handle and registers a step on a shared
// [github.com/yugui/go-beancount/pkg/importer/std/csvbase.Pipeline].
// Dependencies between steps are expressed by holding Key values (ordinary
// variable assignment), never by name lookup, so the pipeline's shape is
// fixed once loading finishes — an applicative structure with no
// data-dependent branching. Per-row logic escapes to Starlark solely
// through two callback carriers, apply(...) and emit(implementation=...):
// a callback receives already-resolved plain values and returns plain
// values, never Keys. Conditionals, loops, and dict lookups live entirely
// inside callbacks.
//
// Razor for what stays a loading-phase builtin: it earns its place only by
// contributing diagnostic/soft-fail semantics or pipeline structure that a
// callback cannot express (a per-row soft-fail that drops or warns without
// aborting Extract, or a dependency edge that must exist before any row is
// read). A pure computation — one with no diagnostic behavior of its own —
// belongs in a callback (or apply, when a Key is still needed downstream),
// not as a dedicated Key-level builtin; §Composition substitutes below
// gives the callback-side spelling for every function this rule retired.
//
// A second kind of polymorphism sits alongside the phase split: four
// functions (§Phase-polymorphic) are referentially transparent, so each
// works both ways — applied to a Key it registers a step, applied to a
// plain value it computes immediately, legal both at the top level and
// inside a callback.
//
// # TOML configuration
//
//	kind = "csv-star"
//	name = "mybank"
//	program = '''
//	date = parse_date(column("Date"), "2006-01-02")
//	kind = column("Kind")
//	detail = column("Detail")
//
//	def build(ctx, date, kind, detail):
//	    if kind == "PLAIN":
//	        m = split(detail, "(?P<num>[0-9.]+) (?P<cur>[A-Z]+)")
//	        amt = amount(parse_amount(m["num"]), currency = m["cur"])
//	        return txn(
//	            date = date,
//	            narration = "plain",
//	            postings = [posting("Assets:Checking", amount = amt)],
//	            meta = {"csvstar-rowhash": ctx.rowhash},
//	        )
//	    elif kind == "TRADE":
//	        m = split(detail, "qty=(?P<qty>[0-9.]+);per=(?P<per>[0-9.]+);cur=(?P<cur>[A-Z]+)")
//	        qty_amt = amount(parse_amount(m["qty"]), currency = m["cur"])
//	        cost_val = cost(per_unit = parse_amount(m["per"]), currency = "USD")
//	        return txn(
//	            date = date,
//	            narration = "trade",
//	            postings = [
//	                posting("Assets:Trading:" + m["cur"], amount = qty_amt, cost = cost_val),
//	                posting("Assets:Trading:Cash"),
//	            ],
//	            meta = {"csvstar-rowhash": ctx.rowhash},
//	        )
//	    else:
//	        return txn(
//	            date = date,
//	            narration = "note: " + ctx.row["Detail"],
//	            postings = [posting("Assets:Checking")],
//	            meta = {"csvstar-rowhash": ctx.rowhash},
//	        )
//
//	emit(implementation = build, date = date, kind = kind, detail = detail)
//	'''
//
// date, kind, and detail are the only Keys the program builds; everything
// data-dependent — which shape a row takes, splitting detail into named
// groups, parsing the numbers found there, and pairing a cost's number
// with its currency — happens inside build(), using the phase-polymorphic
// builtins in their immediate, value-computing form.
//
// program_file = "mybank.star" is the alternative to an inline program: a
// path to a Starlark file, resolved as given (absolute, or relative to the
// process's current working directory — the factory contract does not
// expose the location of the TOML file itself, so a program_file path that
// depends on the config file's own directory is not supported). load()
// paths resolve relative to program_file's directory for a file-based
// program, or relative to the process working directory for an inline one;
// a load() path must stay within that directory (no absolute paths, no ".."
// escapes) and a load cycle is a compile error. Loaded modules run with the
// same predeclared environment and share the loading program's pipeline
// state, so they may also register steps — typically used to factor out
// shared column mappings or lookup tables into a helper file.
//
// # Loading phase only
//
// Calling any of these from inside a callback is an error — a didactic
// "loading-phase builtin called from a per-row callback" diagnostic (see
// §Callback errors), since building a Key after loading has finished would
// either race the frozen pipeline or, at best, do nothing a callback
// couldn't do more directly.
//
// Config values (register no steps):
//
//	number_format(thousands_sep: str = "", decimal_sep: str = "",
//	              placeholders: list[str] = []) -> NumberFormat
//	exclude(match: str, col: str = "") -> Exclude
//	options(encoding: str = "", match: str | None = None, delimiter: str = "",
//	        skip_lines: int = 0, header_match: list[str] | None = None,
//	        columns: list[tuple[str, int]] | None = None,
//	        number: NumberFormat | None = None,
//	        exclude: list[Exclude] | None = None, rowhash: str = "") -> None
//
// number_format(...) itself has no effect: it only configures how a number
// is read. It does something only where it is fed in — options(number=...)
// (the pipeline-wide default) or an individual parse_amount(format=...)
// call.
//
// Leaves:
//
//	column(name: str) -> Key[str]
//	hint(name: str) -> Key[str]
//
// hint(name) reads importer.Input.Hints[name] (caller-supplied, e.g. a
// per-account default), independent of row data.
//
// Diagnostic-layer transforms (each's code kwarg names the diagnostic
// recorded on soft-fail; k accepts a Key[str] or a bare str, auto-lifted
// via an internal Const key — the retired const(v) builtin's only role):
//
//	required(k: Key[str] | str, code: str = "csvstar-required") -> Key[str]
//	coalesce(*ks: Key[str] | str) -> Key[str]
//	or_else(primary: Key[str] | str, fallback: Key[str] | str) -> Key[str]
//	map_value(k: Key[str] | str, table: dict[str, str], strict: bool = False,
//	          code: str = "csvstar-unmapped") -> Key[str]
//	diag_as_warning(k: Key[T], code: str) -> Key[T]
//
// required drops the row if k is blank. coalesce takes the first non-blank
// of its keys, or blank if all are. or_else takes primary unless it is
// blank. map_value looks k up in table: verbatim mode (default) passes an
// unmapped value through unchanged, strict mode soft-fails it with code.
// diag_as_warning downgrades k's soft-fail (of any kind) to a Warning
// diagnostic instead of dropping the row, the value then reading as the
// kind's zero (None, or "" for a string).
//
// Amount arithmetic (Key-only; a-b via add_amounts(a, negate(b)) — see
// §Composition substitutes for the rest):
//
//	negate(a: Key[Amount]) -> Key[Amount]
//	add_amounts(a: Key[Amount], b: Key[Amount],
//	            code: str = "csvstar-amount-mismatch") -> Key[Amount]
//	currency_hint(a: Key[Amount]) -> Key[str]
//
// add_amounts soft-fails with code on a currency mismatch between a and b
// (an absent currency on either side defers to the other's).
// currency_hint reads the currency csvkit inferred while parsing a,
// independent of whether that currency was ever attached via amount(...).
//
// Escape hatches and terminals:
//
//	apply(f: Callable, *deps: Key[T] | str, kind: str = "string")
//	     -> Key[str] | Key[Amount]
//	optional(k: Key[T]) -> Key[T]
//	emit(implementation: Callable, **deps: Key[T] | str) -> None
//	emit_transaction(date: Key[Date], amount: Key[Amount],
//	                 currency: Key[str] | str | None = None,
//	                 account: Key[str] | str | None = None,
//	                 counter: Key[str] | str | None = None,
//	                 payee: Key[str] | str | None = None,
//	                 narration: Key[str] | str | None = None,
//	                 flag: str = "*", tags: list | None = None,
//	                 links: list | None = None,
//	                 meta: dict | None = None) -> None
//
// apply is the general scalar escape hatch: f is invoked per row with
// each dep resolved to its plain callback value (§Value functions), and
// its return value (a str/None for kind="string", an Amount/None for
// kind="amount") becomes the new key's per-row value. optional(k)
// swallows k's soft-fail, substituting the kind's zero value (None, except
// "" for a string key) instead of dropping the row — the only way to
// recover from a soft-fail without leaving the loading phase.
//
// emit is the general terminal: see §ctx for its implementation(ctx,
// **deps) calling convention and §Callback errors for its failure modes.
// emit_transaction is the convenience terminal for the common
// single-primary, optional-counter transaction shape, built from
// txn/posting/DoubleEntry primitives without a callback; :account absent
// drops the row (a blank account is invalid at runtime).
//
// # Phase-polymorphic
//
// Each of these is referentially transparent, so it has two forms: given a
// Key it registers a step (identical to a "loading phase only" builtin);
// given a plain value it computes immediately and returns a plain value,
// legal at the top level or inside a callback. code is rejected in value
// form ("code is only valid with key arguments"): there is no per-row
// soft-fail to attach it to once a value is already resolved — a
// value-mode failure is an ordinary Starlark error, handled like any other
// callback error (§Callback errors) or, at the top level, a load error.
//
//	parse_date(s: Key[str] | str, layout: str, code: str = "") -> Key[Date]
//	parse_date(s: str, layout: str) -> Date | None
//
//	date_offset(d: Key[Date], days: int) -> Key[Date]
//	date_offset(d: Date | None, days: int) -> Date | None
//
//	parse_amount(s: Key[str] | str, format: NumberFormat | None = None,
//	             split_currency: bool = False, code: str = "") -> Key[Amount]
//	parse_amount(s: str, format: NumberFormat | None = None,
//	             split_currency: bool = False) -> Amount | None
//
//	amount(a: Key[Amount], currency: Key[str] | str | None = None) -> Key[AmountValue]
//	amount(a: Amount | Decimal | None, currency: str | None = None) -> Amount | None
//
// parse_amount(format=None) reads the compile state's current number
// format; a value-mode call that textually precedes options(number=...)
// sees the not-yet-configured default, by design. Value-mode amount(a,
// currency=) additionally accepts a Decimal a — since a bare decimal
// carries no currency of its own, currency is then REQUIRED and non-empty
// ("csvstar: amount: currency is required for a decimal input"); an Amount
// a keeps its existing optional-currency behavior (omitted/"" leaves it
// unchanged).
//
// # Value functions and types — any phase
//
// These are ordinary Starlark functions and types: legal at the top level
// and inside any callback, none of them phase-guarded.
//
//	split(s: str, pattern: str) -> dict[str, str]
//	matches(s: str, pattern: str) -> bool
//	decimal(v: str | int | float | Decimal) -> Decimal
//	abs(x) -> Decimal | Amount | (int | float, Starlark universe semantics)
//
// split returns pattern's named capture groups matched against s (an
// empty, falsy dict on no match), sharing matches()'s compiled-pattern
// cache. decimal(v) parses v (a plain-syntax decimal string, an int, or a
// float — §The float boundary) into a Decimal; decimal(v) with v already a
// Decimal is the identity. abs is predeclared and intentionally shadows
// the Starlark universe builtin of the same name: on a Decimal or Amount
// it returns the absolute value (identical to .abs(), below); on anything
// else it defers to the universe's own abs.
//
// Directive constructors, used inside emit(implementation=...) callbacks
// to assemble directives by hand — the value-level counterparts of the
// Key-level construction emit_transaction wires automatically:
//
//	txn(date: Date, postings: list[Posting], flag: str = "*", payee: str = "",
//	    narration: str = "", tags: list[str] | None = None,
//	    links: list[str] | None = None,
//	    meta: dict[str, str] | None = None) -> Txn
//	posting(account: str, amount: Amount | None = None, cost: Cost | None = None,
//	        price: Price | None = None, flag: str = "",
//	        meta: dict[str, str] | None = None) -> Posting
//	bal(date: Date, account: str, amount: Amount,
//	    meta: dict[str, str] | None = None) -> Bal
//	cost(per_unit: Amount | Decimal | str | int | float | None = None,
//	     total: Amount | Decimal | str | int | float | None = None,
//	     currency: str = "", date: Date | None = None, label: str = "") -> Cost
//	price(amount: Amount, total: bool = False) -> Price
//
// Exactly one of cost's per_unit/total is required; its currency defaults
// to an Amount argument's own currency, but a plain Decimal/str/int/float
// argument requires currency explicitly. cost's string arguments are
// parsed as plain decimals — no thousands separators or placeholders, and
// the importer's configured number format (options(number=...)) does not
// apply — so for non-default formats the recommended pattern is to parse
// the number via parse_amount and pass the resulting Amount to cost(...)
// instead of a raw string (as the TRADE branch above does). A callback
// returns None to skip the row silently, a single Txn/Bal value to emit
// one directive, or a list/tuple of such values (None entries filtered
// out) to emit several at once.
//
// Amount: a number+currency value, with attributes and methods —
//
//	.number: Decimal
//	.currency: str
//	a + b, a - b, -a, and ordered comparison (currencies must match or
//	    either side be absent; a currency mismatch is an error)
//	.abs() -> Amount
//	.round(digits: int = 0) -> Amount   (half-even)
//	.floor(digits: int = 0) -> Amount
//	.ceil(digits: int = 0) -> Amount
//	.scale(factor: str | int | float | Decimal) -> Amount
//	.div(divisor: str | int | float | Decimal, scale: int) -> Amount
//
// currency is preserved by every arithmetic method. .div's scale, if
// non-negative, rounds the quotient to that many fractional places
// (half-even); negative leaves it an unreduced exact quotient.
//
// Decimal: an arbitrary-precision decimal, the value form of Amount's
// .number —
//
//	a + b, a - b, a * b, a / b       (b, or a on the reflected side: int | float | Decimal)
//	-a
//	a == b, a < b, ...                (Decimal vs Decimal only)
//	.floor(digits: int = 0) -> Decimal
//	.ceil(digits: int = 0) -> Decimal
//	.round(digits: int = 0) -> Decimal   (half-even)
//	str(a)                             exact decimal text
//
// Comparing a Decimal against a non-Decimal (e.g. decimal(1) == 1) falls
// back to Starlark's ordinary cross-type default (never equal, no error),
// which is almost never what's wanted — prefer `d > decimal(0)` for a
// numeric comparison and `if d:` for a non-zero test (Truth is the C-like
// "non-zero" rule, not identity with zero-as-object).
//
// # The float boundary
//
// Amounts never pass through a binary float. A float is accepted only in
// decimal-scalar positions — Decimal's operators, decimal(v), amount(a,
// currency=), Amount's .scale/.div, cost's per_unit/total, and nowhere
// else — and is converted at that boundary via its shortest round-trip
// decimal text (as Go's strconv.FormatFloat(v, 'g', -1, 64) would render
// it), never through binary arithmetic. A float literal therefore converts
// to exactly what was written (150.0 becomes the decimal 150, 0.1 becomes
// 0.1); a float computed in Starlark (e.g. two floats multiplied together)
// may already carry binary rounding artifacts by the time it reaches this
// boundary. Write conversion rates and other exact quantities as literals
// or strings, not as the result of float arithmetic. NaN and ±Inf are
// rejected everywhere a float is accepted.
//
// # ctx
//
// emit(implementation=...) invokes its callback as f(ctx, **deps): ctx is
// always the first positional argument (apply callbacks receive no ctx,
// having no comparable per-row context to expose). It is valid only during
// that row's callback invocation:
//
//	ctx.rowhash: str            this row's content hash (the same value
//	                            options(rowhash=...) would stamp)
//	ctx.row: Row                the raw row; unlike column(), reading it
//	                            registers no required column
//	ctx.hints: Row              the caller-supplied Input.Hints
//	ctx.path: str               the input's display path
//	ctx.line: int               the row's 1-based source line
//	ctx.warn(msg: str, code: str = "csvstar-warning") -> None
//	                            records a Warning diagnostic on this row
//
// ctx.row is unrelated to any Key: it is always available, independent of
// which columns the program's Keys happen to read.
//
// # Callback errors
//
// Any error raised during a per-row callback invocation — fail(...), a
// value-function error, an Amount currency mismatch, or a wrong return
// type — is row-scoped, never an Extract abort: Extract succeeds, the
// offending row is dropped (or, for apply, the apply key soft-fails, which
// optional() may swallow like any other soft-fail), and other rows still
// emit. The diagnostic carries code csvstar-callback and message "csvstar:
// apply: <fn>: <detail>" or "csvstar: emit: <fn>: <detail>", located at the
// row. Extract aborts only for csvstar-internal invariant violations —
// which includes calling a loading-phase builtin from inside a callback
// (§Loading phase only).
//
// # Composition substitutes
//
// Functions retired in favor of a plain-Starlark or a composed spelling:
//
//	sub_amounts(a, b)      -> add_amounts(a, negate(b))            (Key-level)
//	scale_amount, divide_amount, round_amount, floor_amount,
//	ceil_amount, abs_amount(a, ...)
//	                       -> a's Amount methods (.scale, .div, .round,
//	                          .floor, .ceil, .abs); wrap in
//	                          apply(f, a, kind="amount") if a Key result is
//	                          still needed downstream
//	trim(k)                -> s.strip()
//	join(sep, *ks)          -> sep.join([...]), dropping blanks explicitly
//	                          first — join's retired key-mode form also
//	                          trimmed and dropped blanks before joining
//	group(rk, name)         -> m["name"]                (split's result is
//	                          already a dict in value mode)
//	template(src, data)     -> ordinary str formatting (e.g. "%s" % ... or
//	                          .format(...)) inside a callback
//	map_value(k, table)     -> table.get(s, s) (or table[s] to require a
//	                          hit) — map_value itself stays Key-only; this
//	                          is its callback-side spelling when a Key
//	                          isn't otherwise needed
//	const(v)                -> a bare string literal (auto-lifted wherever
//	                          a Key[str] argument is expected)
//
// # Diagnostics
//
// New diagnostic codes introduced by this package: csvstar-required,
// csvstar-unmapped, csvstar-amount-mismatch, csvstar-callback (§Callback
// errors), and csvstar-warning (ctx.warn's default code). Every other row
// diagnostic reuses csvbase's csvbase-* codes untouched. A soft-failed
// emit(...) dependency has its message annotated with " [dep <name> at
// <file>:<line>]", naming the dependency and the .star position that
// created it.
//
// # Concurrency
//
// Loading runs once, on one goroutine, inside the factory call; Starlark
// freezes every module global when it finishes. Each callback invocation
// then runs on a fresh, Load-less *starlark.Thread — never cached or shared
// across rows — so the resulting Driver's Identify and Extract are safe for
// concurrent use.
package csvstar

import "github.com/yugui/go-beancount/pkg/importer"

func init() {
	importer.RegisterFactory("csv-star", importer.FactoryFunc(newImporter))
}
