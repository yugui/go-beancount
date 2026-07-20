package csvstar

import (
	"fmt"
	"math"
	"strconv"

	"github.com/cockroachdb/apd/v3"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// decimalValue is the callback-facing arbitrary-precision decimal type
// (csvstar spec §16.1): the value form of amountValue.number, and the
// general-purpose numeric type for rate/factor computations that must
// stay exact. It is immutable; Freeze is a no-op.
type decimalValue struct{ d apd.Decimal }

var (
	_ starlark.Value      = (*decimalValue)(nil)
	_ starlark.HasAttrs   = (*decimalValue)(nil)
	_ starlark.HasBinary  = (*decimalValue)(nil)
	_ starlark.HasUnary   = (*decimalValue)(nil)
	_ starlark.Comparable = (*decimalValue)(nil)
)

func newDecimalValue(d apd.Decimal) *decimalValue { return &decimalValue{d: d} }

func (d *decimalValue) String() string       { return d.d.String() }
func (d *decimalValue) Type() string         { return "csvstar.decimal" }
func (d *decimalValue) Freeze()              {}
func (d *decimalValue) Truth() starlark.Bool { return starlark.Bool(d.d.Sign() != 0) }
func (d *decimalValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.decimal is not hashable")
}

// decimalFromFloat converts f to an apd.Decimal via the float-boundary rule
// (csvstar spec §16 preamble): the shortest round-trip decimal text
// (strconv.FormatFloat(f, 'g', -1, 64)), never binary arithmetic — a float
// literal therefore converts to exactly what was written (150.0 → 150).
// NaN and ±Inf are rejected.
func decimalFromFloat(fn string, f float64) (apd.Decimal, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return apd.Decimal{}, fmt.Errorf("csvstar: %s: float must be finite, got %v", fn, f)
	}
	var out apd.Decimal
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if _, _, err := apd.BaseContext.SetString(&out, s); err != nil {
		return apd.Decimal{}, fmt.Errorf("csvstar: %s: invalid number %v: %v", fn, f, err)
	}
	return out, nil
}

// decimalOperand coerces y to an apd.Decimal for a csvstar.decimal binary
// operator: decimal, int, or float (boundary rule above). ok is false when
// y is a type the operator doesn't support at all, in which case Binary
// must return (nil, nil) so Starlark reports its standard "unsupported
// binary op" error; a malformed value of a supported type (e.g. NaN)
// surfaces as a real error instead.
func decimalOperand(y starlark.Value) (result apd.Decimal, ok bool, err error) {
	switch t := y.(type) {
	case *decimalValue:
		return t.d, true, nil
	case starlark.Int:
		if _, _, err := apd.BaseContext.SetString(&result, t.String()); err != nil {
			return apd.Decimal{}, true, fmt.Errorf("csvstar: decimal op: invalid int %v: %v", t, err)
		}
		return result, true, nil
	case starlark.Float:
		r, ferr := decimalFromFloat("decimal op", float64(t))
		return r, true, ferr
	default:
		return apd.Decimal{}, false, nil
	}
}

func (d *decimalValue) Binary(op syntax.Token, y starlark.Value, side starlark.Side) (starlark.Value, error) {
	other, ok, err := decimalOperand(y)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	left, right := d.d, other
	if side == starlark.Right {
		left, right = other, d.d
	}
	var result apd.Decimal
	switch op {
	case syntax.PLUS:
		if _, err := apd.BaseContext.Add(&result, &left, &right); err != nil {
			return nil, fmt.Errorf("csvstar: decimal op: %v", err)
		}
	case syntax.MINUS:
		if _, err := apd.BaseContext.Sub(&result, &left, &right); err != nil {
			return nil, fmt.Errorf("csvstar: decimal op: %v", err)
		}
	case syntax.STAR:
		if _, err := apd.BaseContext.Mul(&result, &left, &right); err != nil {
			return nil, fmt.Errorf("csvstar: decimal op: %v", err)
		}
	case syntax.SLASH:
		if _, err := apd.BaseContext.WithPrecision(34).Quo(&result, &left, &right); err != nil {
			return nil, fmt.Errorf("csvstar: decimal op: %v", err)
		}
		result.Reduce(&result)
	default:
		return nil, nil
	}
	return newDecimalValue(result), nil
}

func (d *decimalValue) Unary(op syntax.Token) (starlark.Value, error) {
	switch op {
	case syntax.MINUS:
		var neg apd.Decimal
		if _, err := apd.BaseContext.Neg(&neg, &d.d); err != nil {
			return nil, fmt.Errorf("csvstar: decimal op: %v", err)
		}
		return newDecimalValue(neg), nil
	case syntax.PLUS:
		return d, nil
	}
	return nil, nil
}

// CompareSameType orders two decimals; comparison against any other type
// falls back to Starlark's default cross-type ordering (undocumented but
// stable), per csvstar spec §16.1.
func (d *decimalValue) CompareSameType(op syntax.Token, y starlark.Value, depth int) (bool, error) {
	other := y.(*decimalValue)
	cmp := d.d.Cmp(&other.d)
	switch op {
	case syntax.EQL:
		return cmp == 0, nil
	case syntax.NEQ:
		return cmp != 0, nil
	case syntax.LT:
		return cmp < 0, nil
	case syntax.LE:
		return cmp <= 0, nil
	case syntax.GT:
		return cmp > 0, nil
	case syntax.GE:
		return cmp >= 0, nil
	}
	return false, fmt.Errorf("csvstar: decimal op: unsupported comparison")
}

func (d *decimalValue) Attr(name string) (starlark.Value, error) {
	switch name {
	case "floor":
		return starlark.NewBuiltin("floor", d.methodFloor), nil
	case "ceil":
		return starlark.NewBuiltin("ceil", d.methodCeil), nil
	case "round":
		return starlark.NewBuiltin("round", d.methodRound), nil
	}
	return nil, nil
}

func (d *decimalValue) AttrNames() []string { return []string{"floor", "ceil", "round"} }

// quantizeMethod implements .floor(digits=0)/.ceil(digits=0)/.round(digits=0).
func (d *decimalValue) quantizeMethod(name string, args starlark.Tuple, kwargs []starlark.Tuple, rounding apd.Rounder) (starlark.Value, error) {
	digits := 0
	if err := starlark.UnpackArgs(name, args, kwargs, "digits?", &digits); err != nil {
		return nil, err
	}
	q, err := quantizeDecimal("decimal."+name, &d.d, digits, rounding)
	if err != nil {
		return nil, err
	}
	return newDecimalValue(q), nil
}

func (d *decimalValue) methodFloor(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return d.quantizeMethod("floor", args, kwargs, apd.RoundFloor)
}

func (d *decimalValue) methodCeil(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return d.quantizeMethod("ceil", args, kwargs, apd.RoundCeiling)
}

func (d *decimalValue) methodRound(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return d.quantizeMethod("round", args, kwargs, apd.RoundHalfEven)
}

// builtinDecimal implements the predeclared decimal(v) constructor
// (csvstar spec §16.1): v is a string (plain apd syntax), int, float
// (boundary rule above), or another decimal — the same scalar forms
// decimalFromScalar already accepts.
func builtinDecimal(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var v starlark.Value
	if err := starlark.UnpackArgs("decimal", args, kwargs, "v", &v); err != nil {
		return nil, err
	}
	d, err := decimalFromScalar("decimal: v", v)
	if err != nil {
		return nil, err
	}
	return newDecimalValue(d), nil
}

// builtinAbs implements the predeclared abs(x), shadowing the Starlark
// universe builtin (csvstar spec §16.4): decimal and amount inputs return
// their absolute value; every other type defers to the universe abs.
func builtinAbs(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x starlark.Value
	if err := starlark.UnpackArgs("abs", args, kwargs, "x", &x); err != nil {
		return nil, err
	}
	switch v := x.(type) {
	case *decimalValue:
		var abs apd.Decimal
		if _, err := apd.BaseContext.Abs(&abs, &v.d); err != nil {
			return nil, fmt.Errorf("csvstar: abs: %v", err)
		}
		return newDecimalValue(abs), nil
	case *amountValue:
		return v.methodAbs(thread, b, nil, nil)
	default:
		return starlark.Call(thread, starlark.Universe["abs"], args, kwargs)
	}
}
