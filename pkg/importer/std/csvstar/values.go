package csvstar

import (
	"fmt"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/cockroachdb/apd/v3"
	startime "go.starlark.net/lib/time"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/yugui/go-beancount/pkg/core/ast"
)

// amountValue is the callback-facing representation of a number+currency
// pair (a resolved amount or amount_value). It is immutable; Freeze is a
// no-op.
type amountValue struct {
	number   apd.Decimal
	currency string
}

var (
	_ starlark.Value      = (*amountValue)(nil)
	_ starlark.HasAttrs   = (*amountValue)(nil)
	_ starlark.HasBinary  = (*amountValue)(nil)
	_ starlark.HasUnary   = (*amountValue)(nil)
	_ starlark.Comparable = (*amountValue)(nil)
)

func newAmountValue(number apd.Decimal, currency string) *amountValue {
	return &amountValue{number: number, currency: currency}
}

func (a *amountValue) String() string {
	if a.currency == "" {
		return a.number.String()
	}
	return a.number.String() + " " + a.currency
}

func (a *amountValue) Type() string         { return "csvstar.amount" }
func (a *amountValue) Freeze()              {}
func (a *amountValue) Truth() starlark.Bool { return starlark.Bool(a.number.Sign() != 0) }
func (a *amountValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.amount is not hashable")
}

func (a *amountValue) Attr(name string) (starlark.Value, error) {
	switch name {
	case "number":
		return newDecimalValue(a.number), nil
	case "currency":
		return starlark.String(a.currency), nil
	case "abs":
		return starlark.NewBuiltin("abs", a.methodAbs), nil
	case "round":
		return starlark.NewBuiltin("round", a.methodRound), nil
	case "floor":
		return starlark.NewBuiltin("floor", a.methodFloor), nil
	case "ceil":
		return starlark.NewBuiltin("ceil", a.methodCeil), nil
	case "scale":
		return starlark.NewBuiltin("scale", a.methodScale), nil
	case "div":
		return starlark.NewBuiltin("div", a.methodDiv), nil
	}
	return nil, nil
}

func (a *amountValue) AttrNames() []string {
	return []string{"number", "currency", "abs", "round", "floor", "ceil", "scale", "div"}
}

// quantize32Ctx returns a 34-digit apd.Context rounding with mode, matching
// csvbase's RoundAmount/FloorAmount/CeilAmount precision exactly (csvstar
// spec §15.3).
func quantize32Ctx(mode apd.Rounder) *apd.Context {
	ctx := apd.BaseContext.WithPrecision(34)
	ctx.Rounding = mode
	return ctx
}

// quantizeDecimal computes d quantized to digits fractional places under
// rounding: the shared numeric core of amountValue's and decimalValue's
// .round/.floor/.ceil (csvstar spec §16.1/§16.2).
func quantizeDecimal(name string, d *apd.Decimal, digits int, rounding apd.Rounder) (apd.Decimal, error) {
	var q apd.Decimal
	if _, err := quantize32Ctx(rounding).Quantize(&q, d, -int32(digits)); err != nil {
		return apd.Decimal{}, fmt.Errorf("csvstar: %s: %v", name, err)
	}
	return q, nil
}

// methodAbs implements .abs(): the absolute value, currency preserved.
func (a *amountValue) methodAbs(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs("abs", args, kwargs); err != nil {
		return nil, err
	}
	var abs apd.Decimal
	if _, err := apd.BaseContext.Abs(&abs, &a.number); err != nil {
		return nil, fmt.Errorf("csvstar: amount.abs: %v", err)
	}
	return newAmountValue(abs, a.currency), nil
}

// quantizeMethod implements .round(digits=0)/.floor(digits=0)/.ceil(digits=0):
// quantize to digits fractional places under rounding, currency preserved.
func (a *amountValue) quantizeMethod(name string, args starlark.Tuple, kwargs []starlark.Tuple, rounding apd.Rounder) (starlark.Value, error) {
	digits := 0
	if err := starlark.UnpackArgs(name, args, kwargs, "digits?", &digits); err != nil {
		return nil, err
	}
	q, err := quantizeDecimal("amount."+name, &a.number, digits, rounding)
	if err != nil {
		return nil, err
	}
	return newAmountValue(q, a.currency), nil
}

func (a *amountValue) methodRound(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return a.quantizeMethod("round", args, kwargs, apd.RoundHalfEven)
}

func (a *amountValue) methodFloor(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return a.quantizeMethod("floor", args, kwargs, apd.RoundFloor)
}

func (a *amountValue) methodCeil(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return a.quantizeMethod("ceil", args, kwargs, apd.RoundCeiling)
}

// methodScale implements .scale(factor): exact multiplication by the
// scalar factor, currency preserved.
func (a *amountValue) methodScale(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var factorV starlark.Value
	if err := starlark.UnpackArgs("scale", args, kwargs, "factor", &factorV); err != nil {
		return nil, err
	}
	factor, err := decimalFromScalar("amount.scale: factor", factorV)
	if err != nil {
		return nil, err
	}
	var prod apd.Decimal
	if _, err := apd.BaseContext.Mul(&prod, &a.number, &factor); err != nil {
		return nil, fmt.Errorf("csvstar: amount.scale: %v", err)
	}
	return newAmountValue(prod, a.currency), nil
}

// methodDiv implements .div(divisor, scale): division by the scalar
// divisor at 34-digit precision, then
// half-even rounding to scale fractional places when scale is
// non-negative (an unreduced exact quotient otherwise), currency
// preserved — identical to csvbase.DivideAmount.
func (a *amountValue) methodDiv(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var divisorV starlark.Value
	var scale int
	if err := starlark.UnpackArgs("div", args, kwargs, "divisor", &divisorV, "scale", &scale); err != nil {
		return nil, err
	}
	divisor, err := decimalFromScalar("amount.div: divisor", divisorV)
	if err != nil {
		return nil, err
	}
	var quo apd.Decimal
	if _, err := apd.BaseContext.WithPrecision(34).Quo(&quo, &a.number, &divisor); err != nil {
		return nil, fmt.Errorf("csvstar: amount.div: %v", err)
	}
	if scale >= 0 {
		if _, err := quantize32Ctx(apd.RoundHalfEven).Quantize(&quo, &quo, -int32(scale)); err != nil {
			return nil, fmt.Errorf("csvstar: amount.div: %v", err)
		}
	} else {
		quo.Reduce(&quo)
	}
	return newAmountValue(quo, a.currency), nil
}

// combineCurrency resolves the shared currency of a binary amount operation:
// equal currencies (including both empty) pass through, either side empty
// defers to the other, and conflicting non-empty currencies are an error.
func combineCurrency(a, b string) (string, error) {
	switch {
	case a == b:
		return a, nil
	case a == "":
		return b, nil
	case b == "":
		return a, nil
	default:
		return "", fmt.Errorf("csvstar: amount op: currency mismatch: %s vs %s", a, b)
	}
}

func (a *amountValue) Binary(op syntax.Token, y starlark.Value, side starlark.Side) (starlark.Value, error) {
	other, ok := y.(*amountValue)
	if !ok {
		return nil, nil
	}
	left, right := a, other
	if side == starlark.Right {
		left, right = other, a
	}
	cur, err := combineCurrency(left.currency, right.currency)
	if err != nil {
		return nil, err
	}
	var result apd.Decimal
	switch op {
	case syntax.PLUS:
		if _, err := apd.BaseContext.Add(&result, &left.number, &right.number); err != nil {
			return nil, fmt.Errorf("csvstar: amount op: %v", err)
		}
	case syntax.MINUS:
		if _, err := apd.BaseContext.Sub(&result, &left.number, &right.number); err != nil {
			return nil, fmt.Errorf("csvstar: amount op: %v", err)
		}
	default:
		return nil, nil
	}
	return newAmountValue(result, cur), nil
}

func (a *amountValue) Unary(op syntax.Token) (starlark.Value, error) {
	switch op {
	case syntax.MINUS:
		var neg apd.Decimal
		if _, err := apd.BaseContext.Neg(&neg, &a.number); err != nil {
			return nil, fmt.Errorf("csvstar: amount op: %v", err)
		}
		return newAmountValue(neg, a.currency), nil
	case syntax.PLUS:
		return a, nil
	}
	return nil, nil
}

func (a *amountValue) CompareSameType(op syntax.Token, y starlark.Value, depth int) (bool, error) {
	other := y.(*amountValue)
	if _, err := combineCurrency(a.currency, other.currency); err != nil {
		return false, err
	}
	cmp := a.number.Cmp(&other.number)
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
	return false, fmt.Errorf("csvstar: amount op: unsupported comparison")
}

// txnValue, postingValue, balValue, costValue, and priceValue wrap the
// directive-construction types assembled by the txn/posting/bal/cost/price
// builtins. Each is immutable; Freeze is a no-op.
type txnValue struct{ txn *ast.Transaction }
type postingValue struct{ posting ast.Posting }
type balValue struct{ bal *ast.Balance }
type costValue struct{ cost *ast.CostSpec }
type priceValue struct{ price *ast.PriceAnnotation }

func (v *txnValue) String() string       { return "<csvstar.txn>" }
func (v *txnValue) Type() string         { return "csvstar.txn" }
func (v *txnValue) Freeze()              {}
func (v *txnValue) Truth() starlark.Bool { return starlark.True }
func (v *txnValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.txn is not hashable")
}

func (v *postingValue) String() string       { return "<csvstar.posting>" }
func (v *postingValue) Type() string         { return "csvstar.posting" }
func (v *postingValue) Freeze()              {}
func (v *postingValue) Truth() starlark.Bool { return starlark.True }
func (v *postingValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.posting is not hashable")
}

func (v *balValue) String() string       { return "<csvstar.balance>" }
func (v *balValue) Type() string         { return "csvstar.balance" }
func (v *balValue) Freeze()              {}
func (v *balValue) Truth() starlark.Bool { return starlark.True }
func (v *balValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.balance is not hashable")
}

func (v *costValue) String() string       { return "<csvstar.cost>" }
func (v *costValue) Type() string         { return "csvstar.cost" }
func (v *costValue) Freeze()              {}
func (v *costValue) Truth() starlark.Bool { return starlark.True }
func (v *costValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.cost is not hashable")
}

func (v *priceValue) String() string       { return "<csvstar.price>" }
func (v *priceValue) Type() string         { return "csvstar.price" }
func (v *priceValue) Freeze()              {}
func (v *priceValue) Truth() starlark.Bool { return starlark.True }
func (v *priceValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.price is not hashable")
}

// describeValueGot names v for a value-level type-mismatch error message
// (txn/posting/bal/cost/price and their argument helpers). Unlike
// describeGot, it never reports a starKey's kind: these constructors never
// accept a Key at all, so echoing "string" for a kindString key would look
// like a real string instead of the pipeline handle it is. It reports the
// full Starlark type, with a hint steering the caller toward passing the
// key as an emit()/apply() dep instead.
func describeValueGot(v starlark.Value) string {
	if _, ok := v.(*starKey); ok {
		return fmt.Sprintf("%s (a pipeline handle; pass it as an emit()/apply() dep instead)", v.Type())
	}
	return v.Type()
}

// iterateSequence returns the elements of v, which must be a *starlark.List
// or starlark.Tuple.
func iterateSequence(v starlark.Value) ([]starlark.Value, error) {
	switch seq := v.(type) {
	case *starlark.List:
		out := make([]starlark.Value, seq.Len())
		for i := range out {
			out[i] = seq.Index(i)
		}
		return out, nil
	case starlark.Tuple:
		return append([]starlark.Value(nil), seq...), nil
	default:
		return nil, fmt.Errorf("expects a list, got %s", describeValueGot(v))
	}
}

// stringSlice converts v (a list/tuple of strings, or None for "no
// elements") into a []string, for callback-facing constructors such as txn.
func stringSlice(fn string, v starlark.Value) ([]string, error) {
	if v == starlark.None {
		return nil, nil
	}
	items, err := iterateSequence(v)
	if err != nil {
		return nil, fmt.Errorf("csvstar: %s: %s", fn, err)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(starlark.String)
		if !ok {
			return nil, fmt.Errorf("csvstar: %s: expects strings, got %s", fn, describeValueGot(item))
		}
		out = append(out, string(s))
	}
	return out, nil
}

// metadataFromDict converts v (a dict[str,str], or None for "no entries")
// into an ast.Metadata, for callback-facing constructors.
func metadataFromDict(fn string, v starlark.Value) (ast.Metadata, error) {
	if v == starlark.None {
		return ast.Metadata{}, nil
	}
	d, ok := v.(*starlark.Dict)
	if !ok {
		return ast.Metadata{}, fmt.Errorf("csvstar: %s: expects a dict, got %s", fn, describeValueGot(v))
	}
	items := d.Items()
	if len(items) == 0 {
		return ast.Metadata{}, nil
	}
	props := make(map[string]ast.MetaValue, len(items))
	for _, item := range items {
		name, ok := item[0].(starlark.String)
		if !ok {
			return ast.Metadata{}, fmt.Errorf("csvstar: %s: keys must be strings, got %s", fn, describeValueGot(item[0]))
		}
		val, ok := item[1].(starlark.String)
		if !ok {
			return ast.Metadata{}, fmt.Errorf("csvstar: %s: values must be strings, got %s", fn, describeValueGot(item[1]))
		}
		props[string(name)] = ast.MetaValue{Kind: ast.MetaString, String: string(val)}
	}
	return ast.Metadata{Props: props}, nil
}

// decimalFromScalarValue converts v — an *amountValue, a *decimalValue, a
// plain decimal string, an int, or a float (boundary rule, csvstar spec
// §16 preamble) — to an apd.Decimal plus the currency v carried, if any
// (only an *amountValue carries one).
func decimalFromScalarValue(fn string, v starlark.Value) (apd.Decimal, string, error) {
	switch t := v.(type) {
	case *amountValue:
		return t.number, t.currency, nil
	case *decimalValue:
		return t.d, "", nil
	case starlark.String:
		var d apd.Decimal
		if _, _, err := apd.BaseContext.SetString(&d, string(t)); err != nil {
			return apd.Decimal{}, "", fmt.Errorf("csvstar: %s: invalid number %q: %v", fn, string(t), err)
		}
		return d, "", nil
	case starlark.Int:
		var d apd.Decimal
		if _, _, err := apd.BaseContext.SetString(&d, t.String()); err != nil {
			return apd.Decimal{}, "", fmt.Errorf("csvstar: %s: invalid number %q: %v", fn, t.String(), err)
		}
		return d, "", nil
	case starlark.Float:
		d, err := decimalFromFloat(fn, float64(t))
		return d, "", err
	default:
		return apd.Decimal{}, "", fmt.Errorf("csvstar: %s expects an amount, decimal, string, float, or int, got %s", fn, describeValueGot(v))
	}
}

// decimalFromScalar is decimalFromScalarValue restricted to pure-scalar
// forms (no *amountValue, since a factor/divisor is not itself an amount):
// string, int, float (boundary rule), or decimal. Used by amountValue's
// .scale/.div and the decimal constructor.
func decimalFromScalar(fn string, v starlark.Value) (apd.Decimal, error) {
	switch v.(type) {
	case starlark.String, starlark.Int, starlark.Float, *decimalValue:
		d, _, err := decimalFromScalarValue(fn, v)
		return d, err
	default:
		return apd.Decimal{}, fmt.Errorf("csvstar: %s expects a string, int, float, or decimal, got %s", fn, describeValueGot(v))
	}
}

// rowToDict converts a resolved row map to a frozen Starlark dict, keyed in
// sorted order for deterministic iteration.
func rowToDict(m map[string]string) *starlark.Dict {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	d := starlark.NewDict(len(m))
	for _, k := range keys {
		_ = d.SetKey(starlark.String(k), starlark.String(m[k])) // string keys always hash
	}
	d.Freeze()
	return d
}

// builtinTxn implements txn(date, postings, flag="*", payee="",
// narration="", tags=[], links=[], meta={}).
func builtinTxn(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		dateV, postingsV starlark.Value
		flagStr          = "*"
		payee, narration string
		tagsV, linksV    starlark.Value = starlark.None, starlark.None
		metaV            starlark.Value = starlark.None
	)
	if err := starlark.UnpackArgs("txn", args, kwargs,
		"date", &dateV, "postings", &postingsV,
		"flag?", &flagStr, "payee?", &payee, "narration?", &narration,
		"tags?", &tagsV, "links?", &linksV, "meta?", &metaV,
	); err != nil {
		return nil, err
	}
	t, ok := dateV.(startime.Time)
	if !ok {
		return nil, fmt.Errorf("csvstar: txn: date expects a time.time, got %s", describeValueGot(dateV))
	}
	postingItems, err := iterateSequence(postingsV)
	if err != nil {
		return nil, fmt.Errorf("csvstar: txn: postings %s", err)
	}
	postings := make([]ast.Posting, 0, len(postingItems))
	for _, item := range postingItems {
		pv, ok := item.(*postingValue)
		if !ok {
			return nil, fmt.Errorf("csvstar: txn: postings expects posting values, got %s", describeValueGot(item))
		}
		postings = append(postings, pv.posting)
	}
	if len(flagStr) != 1 {
		return nil, fmt.Errorf("csvstar: txn: flag must be a single character")
	}
	tags, err := stringSlice("txn: tags", tagsV)
	if err != nil {
		return nil, err
	}
	links, err := stringSlice("txn: links", linksV)
	if err != nil {
		return nil, err
	}
	meta, err := metadataFromDict("txn: meta", metaV)
	if err != nil {
		return nil, err
	}
	return &txnValue{txn: &ast.Transaction{
		Date:      time.Time(t),
		Flag:      flagStr[0],
		Payee:     payee,
		Narration: narration,
		Tags:      tags,
		Links:     links,
		Postings:  postings,
		Meta:      meta,
	}}, nil
}

// builtinPosting implements posting(account, amount=None, cost=None,
// price=None, flag="", meta={}).
func builtinPosting(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		accountStr             string
		amountV, costV, priceV starlark.Value = starlark.None, starlark.None, starlark.None
		flagStr                string
		metaV                  starlark.Value = starlark.None
	)
	if err := starlark.UnpackArgs("posting", args, kwargs,
		"account", &accountStr, "amount?", &amountV, "cost?", &costV,
		"price?", &priceV, "flag?", &flagStr, "meta?", &metaV,
	); err != nil {
		return nil, err
	}
	if len(accountStr) == 0 {
		return nil, fmt.Errorf("csvstar: posting: account must not be blank")
	}
	p := ast.Posting{Account: ast.Account(accountStr)}
	if amountV != starlark.None {
		av, ok := amountV.(*amountValue)
		if !ok {
			return nil, fmt.Errorf("csvstar: posting: amount expects an amount, got %s", describeValueGot(amountV))
		}
		if av.currency == "" {
			return nil, fmt.Errorf("csvstar: posting: amount requires a currency")
		}
		p.Amount = &ast.Amount{Number: av.number, Currency: av.currency}
	}
	if costV != starlark.None {
		cv, ok := costV.(*costValue)
		if !ok {
			return nil, fmt.Errorf("csvstar: posting: cost expects a cost value, got %s", describeValueGot(costV))
		}
		p.Cost = cv.cost
	}
	if priceV != starlark.None {
		pv, ok := priceV.(*priceValue)
		if !ok {
			return nil, fmt.Errorf("csvstar: posting: price expects a price value, got %s", describeValueGot(priceV))
		}
		p.Price = pv.price
	}
	if flagStr != "" {
		if len(flagStr) != 1 {
			return nil, fmt.Errorf("csvstar: posting: flag must be a single character")
		}
		p.Flag = flagStr[0]
	}
	meta, err := metadataFromDict("posting: meta", metaV)
	if err != nil {
		return nil, err
	}
	p.Meta = meta
	return &postingValue{posting: p}, nil
}

// builtinBal implements bal(date, account, amount, meta={}).
func builtinBal(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		dateV, amountV starlark.Value
		accountStr     string
		metaV          starlark.Value = starlark.None
	)
	if err := starlark.UnpackArgs("bal", args, kwargs,
		"date", &dateV, "account", &accountStr, "amount", &amountV, "meta?", &metaV,
	); err != nil {
		return nil, err
	}
	t, ok := dateV.(startime.Time)
	if !ok {
		return nil, fmt.Errorf("csvstar: bal: date expects a time.time, got %s", describeValueGot(dateV))
	}
	if len(accountStr) == 0 {
		return nil, fmt.Errorf("csvstar: bal: account must not be blank")
	}
	av, ok := amountV.(*amountValue)
	if !ok {
		return nil, fmt.Errorf("csvstar: bal: amount expects an amount, got %s", describeValueGot(amountV))
	}
	if av.currency == "" {
		return nil, fmt.Errorf("csvstar: bal: amount requires a currency")
	}
	meta, err := metadataFromDict("bal: meta", metaV)
	if err != nil {
		return nil, err
	}
	return &balValue{bal: &ast.Balance{
		Date:    time.Time(t),
		Account: ast.Account(accountStr),
		Amount:  ast.Amount{Number: av.number, Currency: av.currency},
		Meta:    meta,
	}}, nil
}

// builtinCost implements cost(per_unit=None, total=None, currency="",
// date=None, label=""). per_unit/total accept an amount, decimal, string,
// int, or float (boundary rule, csvstar spec §16.3).
func builtinCost(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var (
		perUnitV, totalV starlark.Value = starlark.None, starlark.None
		currencyStr      string
		dateV            starlark.Value = starlark.None
		labelStr         string
	)
	if err := starlark.UnpackArgs("cost", args, kwargs,
		"per_unit?", &perUnitV, "total?", &totalV, "currency?", &currencyStr,
		"date?", &dateV, "label?", &labelStr,
	); err != nil {
		return nil, err
	}
	hasPU := perUnitV != starlark.None
	hasTotal := totalV != starlark.None
	if hasPU == hasTotal {
		return nil, fmt.Errorf("csvstar: cost: exactly one of per_unit or total is required")
	}
	isTotal := hasTotal
	v := perUnitV
	if isTotal {
		v = totalV
	}
	num, curFromVal, err := decimalFromScalarValue("cost", v)
	if err != nil {
		return nil, err
	}
	cur := currencyStr
	if cur == "" {
		cur = curFromVal
	}
	if cur == "" {
		return nil, fmt.Errorf("csvstar: cost: currency is required")
	}
	cs := &ast.CostSpec{Currency: cur, Label: labelStr}
	if isTotal {
		cs.Total = &num
	} else {
		cs.PerUnit = &num
	}
	if dateV != starlark.None {
		t, ok := dateV.(startime.Time)
		if !ok {
			return nil, fmt.Errorf("csvstar: cost: date expects a time.time, got %s", describeValueGot(dateV))
		}
		tv := time.Time(t)
		cs.Date = &tv
	}
	return &costValue{cost: cs}, nil
}

// builtinPrice implements price(amount, total=False).
func builtinPrice(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var amountV starlark.Value
	var totalBool bool
	if err := starlark.UnpackArgs("price", args, kwargs, "amount", &amountV, "total?", &totalBool); err != nil {
		return nil, err
	}
	av, ok := amountV.(*amountValue)
	if !ok {
		return nil, fmt.Errorf("csvstar: price: amount expects an amount, got %s", describeValueGot(amountV))
	}
	if av.currency == "" {
		return nil, fmt.Errorf("csvstar: price: amount requires a currency")
	}
	return &priceValue{price: &ast.PriceAnnotation{
		Amount:  ast.Amount{Number: av.number, Currency: av.currency},
		IsTotal: totalBool,
	}}, nil
}

// regexCache memoizes compiled patterns for matches(), shared across all
// row-scoped threads (Extract may run concurrently across Inputs).
var regexCache sync.Map // string -> *regexp.Regexp

func compileCachedRegex(pattern string) (*regexp.Regexp, error) {
	if v, ok := regexCache.Load(pattern); ok {
		return v.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	actual, _ := regexCache.LoadOrStore(pattern, re)
	return actual.(*regexp.Regexp), nil
}

// builtinMatches implements matches(s, pattern) -> bool.
func builtinMatches(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var s, pattern string
	if err := starlark.UnpackArgs("matches", args, kwargs, "s", &s, "pattern", &pattern); err != nil {
		return nil, err
	}
	re, err := compileCachedRegex(pattern)
	if err != nil {
		return nil, fmt.Errorf("csvstar: matches: %v", err)
	}
	return starlark.Bool(re.MatchString(s)), nil
}
