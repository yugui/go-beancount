package csvstar

import (
	"fmt"
	"time"

	startime "go.starlark.net/lib/time"
	"go.starlark.net/starlark"

	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/importer/std/csvbase"
	"github.com/yugui/go-beancount/pkg/importer/std/csvkit"
)

// resolve reads k's value for the current row via c, returning the raw Go
// value (string, time.Time, *csvkit.Amount, or *ast.Amount) and any
// soft-fail diagnostic.
func (k *starKey) resolve(c *csvbase.MappingState) (any, *ast.Diagnostic) {
	switch k.kind {
	case kindString:
		return csvbase.Value(c, k.str)
	case kindDate:
		return csvbase.Value(c, k.date)
	case kindAmount:
		return csvbase.Value(c, k.amt)
	case kindAmountValue:
		return csvbase.Value(c, k.aval)
	default:
		panic("csvstar: unknown key kind")
	}
}

// kindToStarlark converts a resolved dep value to its callback-facing
// Starlark representation: a zero/nil value converts to None except for a
// blank string, which stays "".
func kindToStarlark(kind keyKind, v any) starlark.Value {
	switch kind {
	case kindString:
		return starlark.String(v.(string))
	case kindDate:
		t := v.(time.Time)
		if t.IsZero() {
			return starlark.None
		}
		return startime.Time(t)
	case kindAmount:
		a := v.(*csvkit.Amount)
		if a == nil {
			return starlark.None
		}
		return newAmountValue(a.Number, a.CurrencyHint)
	case kindAmountValue:
		a := v.(*ast.Amount)
		if a == nil {
			return starlark.None
		}
		return newAmountValue(a.Number, a.Currency)
	default:
		panic("csvstar: unknown key kind")
	}
}

// rowThread returns a fresh, Load-less thread for one callback invocation:
// no thread is shared or cached across rows, so concurrent Extract calls
// stay safe.
func rowThread(name string) *starlark.Thread {
	return &starlark.Thread{Name: "csvstar-row:" + name}
}

// resolveDeps resolves each dep in order, converting successes to their
// callback-facing Starlark value. The first soft-fail short-circuits and is
// returned as the diagnostic to propagate.
func resolveDeps(deps []*starKey, c *csvbase.MappingState) (starlark.Tuple, *ast.Diagnostic) {
	argv := make(starlark.Tuple, len(deps))
	for i, dk := range deps {
		v, d := dk.resolve(c)
		if d != nil {
			return nil, d
		}
		argv[i] = kindToStarlark(dk.kind, v)
	}
	return argv, nil
}

// diagCallback is the diagnostic code for any error raised during a
// per-row callback invocation (apply or emit implementation): fail(),
// value-builtin errors, currency mismatches, and wrong return types are row
// data problems, not Extract aborts (csvstar spec §15.1). Extract aborts
// remain reserved for csvstar-internal invariant violations.
const diagCallback = "csvstar-callback"

// callbackDiag converts a callback failure into a row-scoped
// csvstar-callback diagnostic located at c's row. role is "apply" or
// "emit"; fnName is the callback function's name. A *starlark.EvalError
// contributes its backtrace as detail; any other error contributes its
// message verbatim.
func callbackDiag(c *csvbase.MappingState, role, fnName string, err error) ast.Diagnostic {
	detail := err.Error()
	if ee, ok := err.(*starlark.EvalError); ok {
		detail = ee.Backtrace()
	}
	info := c.Info()
	return csvbase.ErrorDiag(diagCallback, info.Path, info.Line,
		fmt.Sprintf("csvstar: %s: %s: %s", role, fnName, detail))
}

// wrongReturnType reports a callback return value outside its expected
// shape. The caller (callbackDiag) supplies the role/function-name context.
func wrongReturnType(got starlark.Value) error {
	return fmt.Errorf("unexpected return value of type %s", got.Type())
}

// directivesFromReturn converts an emit(implementation=...) return value
// into directives: None skips the row, a single txn/bal value emits one
// directive, and a list/tuple emits its non-None elements in order.
func directivesFromReturn(ret starlark.Value) ([]ast.Directive, error) {
	switch v := ret.(type) {
	case starlark.NoneType:
		return nil, nil
	case *txnValue:
		return []ast.Directive{v.txn}, nil
	case *balValue:
		return []ast.Directive{v.bal}, nil
	case starlark.Tuple:
		return directiveList([]starlark.Value(v))
	case *starlark.List:
		items := make([]starlark.Value, v.Len())
		for i := range items {
			items[i] = v.Index(i)
		}
		return directiveList(items)
	default:
		return nil, wrongReturnType(ret)
	}
}

func directiveList(items []starlark.Value) ([]ast.Directive, error) {
	var out []ast.Directive
	for _, item := range items {
		switch v := item.(type) {
		case starlark.NoneType:
			continue
		case *txnValue:
			out = append(out, v.txn)
		case *balValue:
			out = append(out, v.bal)
		default:
			return nil, wrongReturnType(item)
		}
	}
	return out, nil
}

// starCtx is emit(implementation=...)'s first positional argument: a
// row-scoped view over the row's csvbase.MappingState, valid only during
// that row's callback invocation. apply callbacks do not receive a ctx.
type starCtx struct {
	c          *csvbase.MappingState
	rowhashKey csvbase.Key[string]
}

var _ starlark.HasAttrs = (*starCtx)(nil)

func (x *starCtx) String() string       { return "<csvstar.ctx>" }
func (x *starCtx) Type() string         { return "csvstar.ctx" }
func (x *starCtx) Freeze()              {}
func (x *starCtx) Truth() starlark.Bool { return starlark.True }
func (x *starCtx) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.ctx is not hashable")
}

// Attr implements ctx.rowhash (str, resolved lazily through rowhashKey),
// ctx.row and ctx.hints (frozen dict[str,str]; reading ctx.row registers no
// required columns, unlike column()), ctx.path (str), ctx.line (int), and
// ctx.warn (bound method).
func (x *starCtx) Attr(name string) (starlark.Value, error) {
	switch name {
	case "rowhash":
		v, _ := csvbase.Value(x.c, x.rowhashKey) // RowHashValue never soft-fails
		return starlark.String(v), nil
	case "row":
		return rowToDict(x.c.Row()), nil
	case "hints":
		return rowToDict(x.c.Info().Hints), nil
	case "path":
		return starlark.String(x.c.Info().Path), nil
	case "line":
		return starlark.MakeInt(x.c.Info().Line), nil
	case "warn":
		return starlark.NewBuiltin("warn", x.methodWarn), nil
	}
	return nil, nil
}

func (x *starCtx) AttrNames() []string {
	return []string{"rowhash", "row", "hints", "path", "line", "warn"}
}

// methodWarn implements ctx.warn(msg, code="csvstar-warning"): records a
// Warning diagnostic located at the row via MappingState.Warn.
func (x *starCtx) methodWarn(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var msg string
	code := "csvstar-warning"
	if err := starlark.UnpackArgs("warn", args, kwargs, "msg", &msg, "code?", &code); err != nil {
		return nil, err
	}
	info := x.c.Info()
	x.c.Warn(csvbase.WarnDiag(code, info.Path, info.Line, msg))
	return starlark.None, nil
}
