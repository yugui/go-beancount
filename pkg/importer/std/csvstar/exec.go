package csvstar

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/yugui/go-beancount/pkg/importer/std/csvbase"
	"github.com/yugui/go-beancount/pkg/importer/std/csvkit"
)

// compileState carries everything a program builds up during execution: the
// pipeline builder, reader/gate/filter configuration, and the ordering
// flags that the loading-phase builtins enforce. One compileState backs one
// compileProgram call, including every module it loads.
type compileState struct {
	name        string
	b           *csvbase.Builder
	reader      csvkit.Reader
	gate        csvbase.Gate
	filters     []csvkit.RowFilter
	rowhash     *csvbase.RowHash
	numberFmt   csvkit.NumberFormat
	optionsDone bool
	stepsMade   bool
	terminal    csvbase.EmitFunc

	// frozen is set once, after the loading phase's ExecFileOptions call
	// returns successfully, and is read (never written) thereafter by every
	// row-time callback goroutine. Because the write happens-before any
	// callback can run — callbacks only execute once compileProgram has
	// returned a *csvbase.Driver — reads from concurrent Extract calls need
	// no synchronization.
	frozen bool
}

// markStep records that a step-creating builtin ran and returns the .star
// call site position — the frame of the builtin's caller — to stamp onto
// the resulting starKey.
func (st *compileState) markStep(thread *starlark.Thread) syntax.Position {
	st.stepsMade = true
	return thread.CallStack().At(1).Pos
}

// compileProgram executes src once (the loading phase) and assembles a
// *csvbase.Driver bound to name from the steps and terminal the program
// registered. displayName is the source name reported in Starlark
// positions and error messages; baseDir is the directory load() paths
// resolve against.
func compileProgram(name, src, displayName, baseDir string) (*csvbase.Driver, error) {
	st := &compileState{
		name:   name,
		b:      csvbase.NewBuilder(),
		reader: csvkit.Reader{Delimiter: ',', LazyQuotes: true},
		gate:   csvbase.DefaultGate,
	}
	predeclared := buildPredeclared(st)
	thread := &starlark.Thread{
		Name: "csvstar:" + name,
		Load: newLoader(baseDir, predeclared),
	}

	if _, err := starlark.ExecFileOptions(&syntax.FileOptions{}, thread, displayName, src, predeclared); err != nil {
		if ee, ok := err.(*starlark.EvalError); ok {
			return nil, fmt.Errorf("csvstar: %s", ee.Backtrace())
		}
		return nil, err
	}
	st.frozen = true
	if st.terminal == nil {
		return nil, fmt.Errorf("csvstar: program must call emit or emit_transaction exactly once")
	}

	return csvbase.New(name, csvbase.Config{
		Reader:  st.reader,
		Gate:    st.gate,
		Mapper:  st.b.Emit(st.terminal),
		Filters: st.filters,
		RowHash: st.rowhash,
	})
}

// loadEntry caches one loaded module's result. A nil *loadEntry stored in
// the cache marks a module whose load is in progress, letting newLoader
// detect a load cycle.
type loadEntry struct {
	globals starlark.StringDict
	err     error
}

// newLoader returns the Load callback for programs compiled from baseDir,
// sharing predeclared (and thus compileState) across every module it
// loads. Each module is read and executed at most once per compile; a
// second load of an in-progress module is a cycle. The cache and the
// in-progress marker are keyed by the resolved path, not the raw module
// string, so equivalent spellings (e.g. "a.star" vs "./a.star") share one
// entry and one cycle check.
func newLoader(baseDir string, predeclared starlark.StringDict) func(thread *starlark.Thread, module string) (starlark.StringDict, error) {
	cache := map[string]*loadEntry{}
	return func(thread *starlark.Thread, module string) (starlark.StringDict, error) {
		full, ok := resolveModulePath(baseDir, module)
		if !ok {
			return nil, fmt.Errorf("csvstar: load %q: outside program directory", module)
		}
		e, inCache := cache[full]
		if e == nil {
			if inCache {
				return nil, fmt.Errorf("csvstar: load %q: cycle", module)
			}
			cache[full] = nil
			data, err := os.ReadFile(full)
			if err != nil {
				return nil, fmt.Errorf("csvstar: load %q: %w", module, err)
			}
			modThread := &starlark.Thread{Name: thread.Name, Load: thread.Load}
			globals, gerr := starlark.ExecFileOptions(&syntax.FileOptions{}, modThread, full, string(data), predeclared)
			e = &loadEntry{globals: globals, err: gerr}
			cache[full] = e
		}
		return e.globals, e.err
	}
}

// resolveModulePath joins baseDir and module and reports whether the
// result stays within baseDir. An absolute module path, or one that
// escapes baseDir via "..", is rejected.
func resolveModulePath(baseDir, module string) (string, bool) {
	if filepath.IsAbs(module) {
		return "", false
	}
	full := filepath.Clean(filepath.Join(baseDir, module))
	base := filepath.Clean(baseDir)
	rel, err := filepath.Rel(base, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return full, true
}

// guardedBuiltin is the signature shared by every loading-phase builtin
// method on *compileState.
type guardedBuiltin = func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error)

// phaseGuardError reports that a loading-phase builtin (or the step-mode
// path of a phase-polymorphic one) was called after the loading phase has
// ended — i.e. from a per-row callback.
func phaseGuardError(name string) error {
	return fmt.Errorf("csvstar: %s: loading-phase builtin called from a per-row callback; build keys at the top level and pass them as deps of emit() or apply()", name)
}

// guarded wraps a loading-phase builtin so that calling it once the
// loading phase has ended (st.frozen, i.e. a per-row callback invoking it)
// fails with a didactic error instead of silently mutating the frozen
// Builder — a data race under concurrent Extract — or surfacing a
// confusing type error further downstream. Value-level constructors
// (txn, posting, bal, cost, price, matches, split) are legal inside
// callbacks and are registered directly with starlark.NewBuiltin instead;
// so are the four phase-polymorphic builtins (parse_date, parse_amount,
// date_offset, amount), which apply this same guard themselves but only on
// their step-creating dispatch path (see builtins.go).
func (st *compileState) guarded(name string, fn guardedBuiltin) *starlark.Builtin {
	return starlark.NewBuiltin(name, func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		if st.frozen {
			return nil, phaseGuardError(name)
		}
		return fn(thread, b, args, kwargs)
	})
}

// buildPredeclared assembles the Starlark global environment for one
// compile: the loading-phase builtins (closing over st, guarded against
// post-freeze calls), the four phase-polymorphic builtins (self-guarded on
// their step-creating path only), and the value functions and constructors
// usable in any phase — including decimal(...) and abs(...), the latter
// intentionally shadowing the Starlark universe builtin of the same name
// (csvstar spec §16.4).
func buildPredeclared(st *compileState) starlark.StringDict {
	return starlark.StringDict{
		"number_format":    st.guarded("number_format", st.builtinNumberFormat),
		"exclude":          st.guarded("exclude", st.builtinExclude),
		"options":          st.guarded("options", st.builtinOptions),
		"column":           st.guarded("column", st.builtinColumn),
		"hint":             st.guarded("hint", st.builtinHint),
		"required":         st.guarded("required", st.builtinRequired),
		"coalesce":         st.guarded("coalesce", st.builtinCoalesce),
		"or_else":          st.guarded("or_else", st.builtinOrElse),
		"map_value":        st.guarded("map_value", st.builtinMapValue),
		"diag_as_warning":  st.guarded("diag_as_warning", st.builtinDiagAsWarning),
		"negate":           st.guarded("negate", st.builtinNegate),
		"add_amounts":      st.guarded("add_amounts", st.builtinAddAmounts),
		"currency_hint":    st.guarded("currency_hint", st.builtinCurrencyHint),
		"apply":            st.guarded("apply", st.builtinApply),
		"optional":         st.guarded("optional", st.builtinOptional),
		"emit":             st.guarded("emit", st.builtinEmit),
		"emit_transaction": st.guarded("emit_transaction", st.builtinEmitTransaction),
		"parse_date":       starlark.NewBuiltin("parse_date", st.builtinParseDate),
		"date_offset":      starlark.NewBuiltin("date_offset", st.builtinDateOffset),
		"parse_amount":     starlark.NewBuiltin("parse_amount", st.builtinParseAmount),
		"amount":           starlark.NewBuiltin("amount", st.builtinAmount),
		"split":            starlark.NewBuiltin("split", builtinSplit),
		"matches":          starlark.NewBuiltin("matches", builtinMatches),
		"txn":              starlark.NewBuiltin("txn", builtinTxn),
		"posting":          starlark.NewBuiltin("posting", builtinPosting),
		"bal":              starlark.NewBuiltin("bal", builtinBal),
		"cost":             starlark.NewBuiltin("cost", builtinCost),
		"price":            starlark.NewBuiltin("price", builtinPrice),
		"decimal":          starlark.NewBuiltin("decimal", builtinDecimal),
		"abs":              starlark.NewBuiltin("abs", builtinAbs),
	}
}
