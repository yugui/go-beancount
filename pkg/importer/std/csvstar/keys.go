package csvstar

import (
	"errors"
	"fmt"
	"time"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/importer/std/csvbase"
	"github.com/yugui/go-beancount/pkg/importer/std/csvkit"
)

// keyKind identifies which csvbase.Key type a starKey wraps.
type keyKind int

const (
	kindString keyKind = iota
	kindDate
	kindAmount
	kindAmountValue
)

// String names the kind as it appears in csvstar error messages and in
// starKey's Type()/String() representations.
func (k keyKind) String() string {
	switch k {
	case kindString:
		return "string"
	case kindDate:
		return "date"
	case kindAmount:
		return "amount"
	case kindAmountValue:
		return "amount_value"
	default:
		return fmt.Sprintf("keyKind(%d)", int(k))
	}
}

// starKey is the opaque Starlark handle for one pipeline step's output. Only
// the field matching kind is populated. A starKey never resolves to a row
// value itself: per-row logic reads it only through apply, emit, or
// optional, which convert its resolved csvbase value to a Starlark value
// (see callback.go).
type starKey struct {
	kind keyKind
	str  csvbase.Key[string]
	date csvbase.Key[time.Time]
	amt  csvbase.Key[*csvkit.Amount]
	aval csvbase.Key[*ast.Amount]
	pos  syntax.Position // .star call site that created the step
}

var (
	_ starlark.Value      = (*starKey)(nil)
	_ starlark.Comparable = (*starKey)(nil)
)

// errKeyComparison is returned for every comparison attempted on a starKey:
// keys are load-time handles, and per-row logic belongs in a callback.
var errKeyComparison = errors.New("csvstar: keys are pipeline handles; per-row comparison belongs in an apply() or emit(implementation=...) callback")

func (k *starKey) String() string {
	return fmt.Sprintf("<csvstar.key %s at %s:%d>", k.kind, k.pos.Filename(), k.pos.Line)
}

func (k *starKey) Type() string { return "csvstar.key<string|date|amount|amount_value>" }

func (k *starKey) Freeze() {}

// Truth always reports true. Keys are handles, not row values, so their
// truthiness carries no meaning; misuse in a boolean context is guarded at
// the comparison level instead (CompareSameType), not here.
func (k *starKey) Truth() starlark.Bool { return starlark.True }

func (k *starKey) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: keys are not hashable")
}

// CompareSameType always fails: see errKeyComparison.
func (k *starKey) CompareSameType(op syntax.Token, y starlark.Value, depth int) (bool, error) {
	return false, errKeyComparison
}

// describeGot names v for a kind-mismatch error message: a starKey reports
// its kind, and any other Starlark value reports its Type().
func describeGot(v starlark.Value) string {
	if k, ok := v.(*starKey); ok {
		return k.kind.String()
	}
	return v.Type()
}

// asStringKey resolves v to a string key for the calling context fn
// (formatted "builtin: param", used verbatim in the error message). A
// kindString starKey passes through; a bare starlark.String is lifted to a
// fresh csvbase.Const key.
func (st *compileState) asStringKey(fn string, v starlark.Value) (csvbase.Key[string], error) {
	if k, ok := v.(*starKey); ok {
		if k.kind != kindString {
			return csvbase.Key[string]{}, fmt.Errorf("csvstar: %s expects string key, got %s", fn, k.kind)
		}
		return k.str, nil
	}
	if s, ok := v.(starlark.String); ok {
		return csvbase.Const(st.b, string(s)), nil
	}
	return csvbase.Key[string]{}, fmt.Errorf("csvstar: %s expects string key, got %s", fn, describeGot(v))
}

// asDateKey resolves v to a date key. No lift: v must already be a
// kindDate starKey.
func (st *compileState) asDateKey(fn string, v starlark.Value) (csvbase.Key[time.Time], error) {
	if k, ok := v.(*starKey); ok && k.kind == kindDate {
		return k.date, nil
	}
	return csvbase.Key[time.Time]{}, fmt.Errorf("csvstar: %s expects date key, got %s", fn, describeGot(v))
}

// asAmountKey resolves v to an amount key. No lift: v must already be a
// kindAmount starKey.
func (st *compileState) asAmountKey(fn string, v starlark.Value) (csvbase.Key[*csvkit.Amount], error) {
	if k, ok := v.(*starKey); ok && k.kind == kindAmount {
		return k.amt, nil
	}
	return csvbase.Key[*csvkit.Amount]{}, fmt.Errorf("csvstar: %s expects amount key, got %s", fn, describeGot(v))
}

// asKey resolves v to a starKey of any kind, with no lift from plain
// values. Used by builtins (e.g. diag_as_warning) that operate uniformly
// across kinds.
func (st *compileState) asKey(fn string, v starlark.Value) (*starKey, error) {
	if k, ok := v.(*starKey); ok {
		return k, nil
	}
	return nil, fmt.Errorf("csvstar: %s expects a key, got %s", fn, describeGot(v))
}

// asKeyLift resolves v to a starKey of any kind, lifting a bare
// starlark.String to a const string key. Used for apply/emit dependency
// arguments, whose kind is not fixed by the calling builtin.
func (st *compileState) asKeyLift(fn string, v starlark.Value) (*starKey, error) {
	if k, ok := v.(*starKey); ok {
		return k, nil
	}
	if s, ok := v.(starlark.String); ok {
		return &starKey{kind: kindString, str: csvbase.Const(st.b, string(s))}, nil
	}
	return nil, fmt.Errorf("csvstar: %s expects a key, got %s", fn, describeGot(v))
}
