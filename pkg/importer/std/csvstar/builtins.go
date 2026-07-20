package csvstar

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	startime "go.starlark.net/lib/time"
	"go.starlark.net/starlark"
	"golang.org/x/text/encoding/ianaindex"

	"github.com/yugui/go-beancount/pkg/core/ast"
	"github.com/yugui/go-beancount/pkg/importer/std/csvbase"
	"github.com/yugui/go-beancount/pkg/importer/std/csvkit"
)

// numberFormatValue is the opaque result of number_format(...), consumed by
// options(number=...) and parse_amount(format=...).
type numberFormatValue struct{ nf csvkit.NumberFormat }

func (v *numberFormatValue) String() string       { return "<csvstar.number_format>" }
func (v *numberFormatValue) Type() string         { return "csvstar.number_format" }
func (v *numberFormatValue) Freeze()              {}
func (v *numberFormatValue) Truth() starlark.Bool { return starlark.True }
func (v *numberFormatValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.number_format is not hashable")
}

// excludeValue is the opaque result of exclude(...), consumed by
// options(exclude=[...]).
type excludeValue struct{ filter csvkit.RowFilter }

func (v *excludeValue) String() string       { return "<csvstar.exclude>" }
func (v *excludeValue) Type() string         { return "csvstar.exclude" }
func (v *excludeValue) Freeze()              {}
func (v *excludeValue) Truth() starlark.Bool { return starlark.True }
func (v *excludeValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("csvstar: csvstar.exclude is not hashable")
}

// builtinNumberFormat implements number_format(thousands_sep="",
// decimal_sep="", placeholders=[]).
func (st *compileState) builtinNumberFormat(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var thousandsSep, decimalSep string
	var placeholdersV starlark.Value = starlark.None
	if err := starlark.UnpackArgs("number_format", args, kwargs,
		"thousands_sep?", &thousandsSep, "decimal_sep?", &decimalSep, "placeholders?", &placeholdersV,
	); err != nil {
		return nil, err
	}
	var placeholders []string
	if placeholdersV != starlark.None {
		items, err := iterateSequence(placeholdersV)
		if err != nil {
			return nil, fmt.Errorf("csvstar: number_format: placeholders %s", err)
		}
		for _, item := range items {
			s, ok := item.(starlark.String)
			if !ok {
				return nil, fmt.Errorf("csvstar: number_format: placeholders expects strings, got %s", describeGot(item))
			}
			placeholders = append(placeholders, string(s))
		}
	}
	return &numberFormatValue{nf: csvkit.NumberFormat{
		ThousandsSep: thousandsSep,
		DecimalSep:   decimalSep,
		Placeholders: placeholders,
	}}, nil
}

// builtinExclude implements exclude(match, col="").
func (st *compileState) builtinExclude(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var match, col string
	if err := starlark.UnpackArgs("exclude", args, kwargs, "match", &match, "col?", &col); err != nil {
		return nil, err
	}
	re, err := regexp.Compile(match)
	if err != nil {
		return nil, fmt.Errorf("csvstar: exclude: %v", err)
	}
	if col == "" {
		return &excludeValue{filter: csvkit.ExcludeAnyField(re)}, nil
	}
	return &excludeValue{filter: csvkit.ExcludeMatching(col, re)}, nil
}

// headerMatcher accepts any row that contains every name in required,
// compared after trimming.
func headerMatcher(required []string) func([]string) bool {
	return func(row []string) bool {
		present := make(map[string]bool, len(row))
		for _, c := range row {
			present[strings.TrimSpace(c)] = true
		}
		for _, r := range required {
			if !present[r] {
				return false
			}
		}
		return true
	}
}

// builtinOptions implements options(...): reader/gate/filter/number/rowhash
// configuration. It must run at most once and before any step-creating
// builtin or terminal.
func (st *compileState) builtinOptions(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 {
		return nil, fmt.Errorf("csvstar: options: unexpected positional arguments")
	}
	if st.optionsDone {
		return nil, fmt.Errorf("csvstar: options: called twice")
	}
	if st.stepsMade || st.terminal != nil {
		return nil, fmt.Errorf("csvstar: options: must precede all pipeline steps")
	}

	var (
		encoding, delimiter string
		matchV              starlark.Value = starlark.None
		skipLines           int
		headerMatchV        starlark.Value = starlark.None
		columnsV            starlark.Value = starlark.None
		numberV             starlark.Value = starlark.None
		excludeV            starlark.Value = starlark.None
		rowhashStr          string
	)
	if err := starlark.UnpackArgs("options", args, kwargs,
		"encoding?", &encoding,
		"match?", &matchV,
		"delimiter?", &delimiter,
		"skip_lines?", &skipLines,
		"header_match?", &headerMatchV,
		"columns?", &columnsV,
		"number?", &numberV,
		"exclude?", &excludeV,
		"rowhash?", &rowhashStr,
	); err != nil {
		return nil, err
	}

	if encoding != "" {
		enc, err := ianaindex.IANA.Encoding(encoding)
		if err != nil || enc == nil {
			return nil, fmt.Errorf("csvstar: options: encoding %q is not a recognised IANA charset name", encoding)
		}
		st.reader.Encoding = enc
	}
	if matchV != starlark.None {
		s, ok := matchV.(starlark.String)
		if !ok {
			return nil, fmt.Errorf("csvstar: options: match expects a string, got %s", describeGot(matchV))
		}
		re, err := regexp.Compile(string(s))
		if err != nil {
			return nil, fmt.Errorf("csvstar: options: match: %v", err)
		}
		st.gate = csvbase.AllGates(csvbase.DefaultGate, csvbase.PathMatch(re))
	}
	if delimiter != "" {
		r, size := utf8.DecodeRuneInString(delimiter)
		if r == utf8.RuneError || size != len(delimiter) {
			return nil, fmt.Errorf("csvstar: options: delimiter %q must be exactly one rune", delimiter)
		}
		st.reader.Delimiter = r
	}
	if skipLines < 0 {
		return nil, fmt.Errorf("csvstar: options: skip_lines must be non-negative")
	}
	st.reader.SkipLines = skipLines
	if headerMatchV != starlark.None {
		items, err := iterateSequence(headerMatchV)
		if err != nil {
			return nil, fmt.Errorf("csvstar: options: header_match %s", err)
		}
		names := make([]string, 0, len(items))
		for _, item := range items {
			s, ok := item.(starlark.String)
			if !ok {
				return nil, fmt.Errorf("csvstar: options: header_match expects strings, got %s", describeGot(item))
			}
			names = append(names, string(s))
		}
		st.reader.HeaderMatch = headerMatcher(names)
	}
	if columnsV != starlark.None {
		items, err := iterateSequence(columnsV)
		if err != nil {
			return nil, fmt.Errorf("csvstar: options: columns %s", err)
		}
		cols := make(map[string]int, len(items))
		for _, item := range items {
			pair, err := iterateSequence(item)
			if err != nil || len(pair) != 2 {
				return nil, fmt.Errorf("csvstar: options: each columns entry must be (name, index)")
			}
			name, ok := pair[0].(starlark.String)
			if !ok {
				return nil, fmt.Errorf("csvstar: options: columns name must be a string, got %s", describeGot(pair[0]))
			}
			idx, err := starlark.AsInt32(pair[1])
			if err != nil || idx < 0 {
				return nil, fmt.Errorf("csvstar: options: columns index must be a non-negative int")
			}
			cols[string(name)] = idx
		}
		st.reader.Columns = cols
	}
	if numberV != starlark.None {
		nfv, ok := numberV.(*numberFormatValue)
		if !ok {
			return nil, fmt.Errorf("csvstar: options: number expects a number_format value, got %s", describeGot(numberV))
		}
		st.numberFmt = nfv.nf
	}
	if excludeV != starlark.None {
		items, err := iterateSequence(excludeV)
		if err != nil {
			return nil, fmt.Errorf("csvstar: options: exclude %s", err)
		}
		for _, item := range items {
			ev, ok := item.(*excludeValue)
			if !ok {
				return nil, fmt.Errorf("csvstar: options: exclude expects exclude() values, got %s", describeGot(item))
			}
			st.filters = append(st.filters, ev.filter)
		}
	}
	if rowhashStr != "" {
		st.rowhash = &csvbase.RowHash{KeyFunc: csvbase.StaticRowHashKey(rowhashStr)}
	}

	st.optionsDone = true
	return starlark.None, nil
}

// builtinColumn implements column(name).
func (st *compileState) builtinColumn(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	if err := starlark.UnpackArgs("column", args, kwargs, "name", &name); err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindString, str: csvbase.Column(st.b, name), pos: pos}, nil
}

// builtinHint implements hint(name).
func (st *compileState) builtinHint(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	if err := starlark.UnpackArgs("hint", args, kwargs, "name", &name); err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindString, str: csvbase.Hint(st.b, name), pos: pos}, nil
}

// builtinRequired implements required(k, code="csvstar-required").
func (st *compileState) builtinRequired(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var kv starlark.Value
	code := "csvstar-required"
	if err := starlark.UnpackArgs("required", args, kwargs, "k", &kv, "code?", &code); err != nil {
		return nil, err
	}
	k, err := st.asStringKey("required: k", kv)
	if err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindString, str: csvbase.Require(st.b, k, code), pos: pos}, nil
}

// builtinCoalesce implements coalesce(*ks).
func (st *compileState) builtinCoalesce(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(kwargs) > 0 {
		return nil, fmt.Errorf("csvstar: coalesce: unexpected keyword arguments")
	}
	if len(args) < 1 {
		return nil, fmt.Errorf("csvstar: coalesce: requires at least one key")
	}
	ks := make([]csvbase.Key[string], 0, len(args))
	for i, v := range args {
		k, err := st.asStringKey(fmt.Sprintf("coalesce: ks[%d]", i), v)
		if err != nil {
			return nil, err
		}
		ks = append(ks, k)
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindString, str: csvbase.Coalesce(st.b, ks...), pos: pos}, nil
}

// builtinOrElse implements or_else(primary, fallback).
func (st *compileState) builtinOrElse(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var pV, fV starlark.Value
	if err := starlark.UnpackArgs("or_else", args, kwargs, "primary", &pV, "fallback", &fV); err != nil {
		return nil, err
	}
	p, err := st.asStringKey("or_else: primary", pV)
	if err != nil {
		return nil, err
	}
	f, err := st.asStringKey("or_else: fallback", fV)
	if err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindString, str: csvbase.Else(st.b, p, f), pos: pos}, nil
}

// stringDictToMap converts a Starlark dict[str,str] to a Go map.
func stringDictToMap(fn string, d *starlark.Dict) (map[string]string, error) {
	items := d.Items()
	m := make(map[string]string, len(items))
	for _, item := range items {
		k, ok := item[0].(starlark.String)
		if !ok {
			return nil, fmt.Errorf("csvstar: %s: keys must be strings, got %s", fn, describeGot(item[0]))
		}
		v, ok := item[1].(starlark.String)
		if !ok {
			return nil, fmt.Errorf("csvstar: %s: values must be strings, got %s", fn, describeGot(item[1]))
		}
		m[string(k)] = string(v)
	}
	return m, nil
}

// builtinMapValue implements map_value(k, table, strict=False,
// code="csvstar-unmapped").
func (st *compileState) builtinMapValue(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var kv starlark.Value
	var tableV *starlark.Dict
	strict := false
	code := "csvstar-unmapped"
	if err := starlark.UnpackArgs("map_value", args, kwargs,
		"k", &kv, "table", &tableV, "strict?", &strict, "code?", &code,
	); err != nil {
		return nil, err
	}
	k, err := st.asStringKey("map_value: k", kv)
	if err != nil {
		return nil, err
	}
	m, err := stringDictToMap("map_value: table", tableV)
	if err != nil {
		return nil, err
	}
	mode := csvkit.Verbatim
	if strict {
		mode = csvkit.Strict
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindString, str: csvbase.MapValue(st.b, k, m, mode, code), pos: pos}, nil
}

// builtinDiagAsWarning implements diag_as_warning(k, code).
func (st *compileState) builtinDiagAsWarning(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var kv starlark.Value
	var code string
	if err := starlark.UnpackArgs("diag_as_warning", args, kwargs, "k", &kv, "code", &code); err != nil {
		return nil, err
	}
	k, err := st.asKey("diag_as_warning: k", kv)
	if err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	switch k.kind {
	case kindString:
		return &starKey{kind: kindString, str: csvbase.DiagAsWarning(st.b, k.str, code), pos: pos}, nil
	case kindDate:
		return &starKey{kind: kindDate, date: csvbase.DiagAsWarning(st.b, k.date, code), pos: pos}, nil
	case kindAmount:
		return &starKey{kind: kindAmount, amt: csvbase.DiagAsWarning(st.b, k.amt, code), pos: pos}, nil
	case kindAmountValue:
		return &starKey{kind: kindAmountValue, aval: csvbase.DiagAsWarning(st.b, k.aval, code), pos: pos}, nil
	default:
		panic("csvstar: unknown key kind")
	}
}

// builtinSplit implements split(s, pattern) -> dict[str,str]: a pure value
// function, any phase (csvstar spec §17.2 — the key mode is retired).
// Named-group matches, sharing matches()'s compiled-pattern cache; no
// match yields an empty (falsy) dict.
func builtinSplit(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var s, pattern string
	if err := starlark.UnpackArgs("split", args, kwargs, "s", &s, "pattern", &pattern); err != nil {
		return nil, err
	}
	re, err := compileCachedRegex(pattern)
	if err != nil {
		return nil, fmt.Errorf("csvstar: split: %v", err)
	}
	groups, ok := csvkit.NamedSubmatches(re, s)
	if !ok {
		return rowToDict(map[string]string{}), nil
	}
	return rowToDict(groups), nil
}

// builtinParseDate implements parse_date(s, layout, code=""):
// phase-polymorphic (csvstar spec §15.2). s a string key registers the
// csvbase.ParseDate step, guarded against post-freeze calls; s a plain
// string parses immediately (legal at load time and inside callbacks). A
// blank s computes to None; a parse failure is an error. code is rejected
// in value mode.
func (st *compileState) builtinParseDate(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var sV starlark.Value
	var layout string
	var codeV starlark.Value = starlark.None
	if err := starlark.UnpackArgs("parse_date", args, kwargs, "s", &sV, "layout", &layout, "code?", &codeV); err != nil {
		return nil, err
	}
	if _, isKey := sV.(*starKey); isKey {
		if st.frozen {
			return nil, phaseGuardError("parse_date")
		}
		k, err := st.asStringKey("parse_date: s", sV)
		if err != nil {
			return nil, err
		}
		code, err := optionalStringArg("parse_date: code", codeV)
		if err != nil {
			return nil, err
		}
		pos := st.markStep(thread)
		return &starKey{kind: kindDate, date: csvbase.ParseDate(st.b, k, layout, code), pos: pos}, nil
	}
	if codeV != starlark.None {
		return nil, fmt.Errorf("csvstar: parse_date: code is only valid with key arguments")
	}
	s, ok := sV.(starlark.String)
	if !ok {
		return nil, fmt.Errorf("csvstar: parse_date: s expects a string or string key, got %s", describeGot(sV))
	}
	trimmed := strings.TrimSpace(string(s))
	if trimmed == "" {
		return starlark.None, nil
	}
	t, err := time.Parse(layout, trimmed)
	if err != nil {
		return nil, fmt.Errorf("csvstar: parse_date: cannot parse date %q with format %q: %v", trimmed, layout, err)
	}
	return startime.Time(t), nil
}

// builtinDateOffset implements date_offset(d, days): phase-polymorphic. d
// a date key registers the csvbase.OffsetDate step, guarded against
// post-freeze calls; d a plain time value (or None) shifts immediately.
func (st *compileState) builtinDateOffset(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var dV starlark.Value
	var days int
	if err := starlark.UnpackArgs("date_offset", args, kwargs, "d", &dV, "days", &days); err != nil {
		return nil, err
	}
	if _, isKey := dV.(*starKey); isKey {
		if st.frozen {
			return nil, phaseGuardError("date_offset")
		}
		d, err := st.asDateKey("date_offset: d", dV)
		if err != nil {
			return nil, err
		}
		pos := st.markStep(thread)
		return &starKey{kind: kindDate, date: csvbase.OffsetDate(st.b, d, days), pos: pos}, nil
	}
	if dV == starlark.None {
		return starlark.None, nil
	}
	t, ok := dV.(startime.Time)
	if !ok {
		return nil, fmt.Errorf("csvstar: date_offset: d expects a date key or time value, got %s", describeGot(dV))
	}
	return startime.Time(time.Time(t).AddDate(0, 0, days)), nil
}

// builtinParseAmount implements parse_amount(s, format=None,
// split_currency=False, code=""): phase-polymorphic. s a string key
// registers the csvbase.ParseAmount step, guarded against post-freeze
// calls; s a plain string parses immediately (legal at load time and
// inside callbacks), using the compile state's current number format when
// format is omitted (value-mode calls before options() see the default
// format). code is rejected in value mode.
func (st *compileState) builtinParseAmount(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var sV starlark.Value
	var formatV starlark.Value = starlark.None
	var splitCurrency bool
	var codeV starlark.Value = starlark.None
	if err := starlark.UnpackArgs("parse_amount", args, kwargs,
		"s", &sV, "format?", &formatV, "split_currency?", &splitCurrency, "code?", &codeV,
	); err != nil {
		return nil, err
	}
	fmtVal, err := st.resolveNumberFormat(formatV)
	if err != nil {
		return nil, err
	}
	if _, isKey := sV.(*starKey); isKey {
		if st.frozen {
			return nil, phaseGuardError("parse_amount")
		}
		k, err := st.asStringKey("parse_amount: s", sV)
		if err != nil {
			return nil, err
		}
		code, err := optionalStringArg("parse_amount: code", codeV)
		if err != nil {
			return nil, err
		}
		pos := st.markStep(thread)
		cfg := csvbase.ParseAmountConfig{Format: fmtVal, SplitCurrency: splitCurrency, Code: code}
		return &starKey{kind: kindAmount, amt: csvbase.ParseAmount(st.b, k, cfg), pos: pos}, nil
	}
	if codeV != starlark.None {
		return nil, fmt.Errorf("csvstar: parse_amount: code is only valid with key arguments")
	}
	s, ok := sV.(starlark.String)
	if !ok {
		return nil, fmt.Errorf("csvstar: parse_amount: s expects a string or string key, got %s", describeGot(sV))
	}
	numStr := string(s)
	currency := ""
	if splitCurrency {
		numStr, currency = csvkit.SplitCurrencySuffix(numStr)
	}
	num, blank, err := csvkit.ParseNumber(numStr, fmtVal)
	if blank {
		return starlark.None, nil
	}
	if err != nil {
		return nil, fmt.Errorf("csvstar: parse_amount: cannot parse amount %q", string(s))
	}
	return newAmountValue(num, currency), nil
}

// resolveNumberFormat resolves formatV (a numberFormatValue or None) to a
// csvkit.NumberFormat, defaulting to the compile state's current one.
func (st *compileState) resolveNumberFormat(formatV starlark.Value) (csvkit.NumberFormat, error) {
	if formatV == starlark.None {
		return st.numberFmt, nil
	}
	nfv, ok := formatV.(*numberFormatValue)
	if !ok {
		return csvkit.NumberFormat{}, fmt.Errorf("csvstar: parse_amount: format expects a number_format value, got %s", describeGot(formatV))
	}
	return nfv.nf, nil
}

// optionalStringArg resolves v (a starlark.String or None) to a Go string,
// for a "code?" kwarg represented as a starlark.Value so its presence can
// be distinguished from an explicit empty string.
func optionalStringArg(fn string, v starlark.Value) (string, error) {
	if v == starlark.None {
		return "", nil
	}
	s, ok := v.(starlark.String)
	if !ok {
		return "", fmt.Errorf("csvstar: %s expects a string, got %s", fn, describeGot(v))
	}
	return string(s), nil
}

// builtinNegate implements negate(a).
func (st *compileState) builtinNegate(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var aV starlark.Value
	if err := starlark.UnpackArgs("negate", args, kwargs, "a", &aV); err != nil {
		return nil, err
	}
	a, err := st.asAmountKey("negate: a", aV)
	if err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindAmount, amt: csvbase.NegateAmount(st.b, a), pos: pos}, nil
}

// builtinAddAmounts implements add_amounts(a, b,
// code="csvstar-amount-mismatch").
func (st *compileState) builtinAddAmounts(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var aV, bV starlark.Value
	code := "csvstar-amount-mismatch"
	if err := starlark.UnpackArgs("add_amounts", args, kwargs, "a", &aV, "b", &bV, "code?", &code); err != nil {
		return nil, err
	}
	a, err := st.asAmountKey("add_amounts: a", aV)
	if err != nil {
		return nil, err
	}
	bb, err := st.asAmountKey("add_amounts: b", bV)
	if err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindAmount, amt: csvbase.AddAmounts(st.b, a, bb, code), pos: pos}, nil
}

// builtinCurrencyHint implements currency_hint(a).
func (st *compileState) builtinCurrencyHint(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var aV starlark.Value
	if err := starlark.UnpackArgs("currency_hint", args, kwargs, "a", &aV); err != nil {
		return nil, err
	}
	a, err := st.asAmountKey("currency_hint: a", aV)
	if err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	return &starKey{kind: kindString, str: csvbase.CurrencyHint(st.b, a), pos: pos}, nil
}

// builtinAmount implements amount(a, currency=None): phase-polymorphic. a
// a raw amount key registers the csvbase.Amount step, guarded against
// post-freeze calls; a a plain amountValue, decimal, or None resolves
// immediately: a nil a stays None; an amountValue takes currency non-empty
// on a copy, omitted/"" leaves it unchanged; a decimal a REQUIRES a
// non-empty currency (csvstar spec §16.2).
func (st *compileState) builtinAmount(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var aV starlark.Value
	var curV starlark.Value = starlark.None
	if err := starlark.UnpackArgs("amount", args, kwargs, "a", &aV, "currency?", &curV); err != nil {
		return nil, err
	}
	if _, isKey := aV.(*starKey); isKey {
		if st.frozen {
			return nil, phaseGuardError("amount")
		}
		a, err := st.asAmountKey("amount: a", aV)
		if err != nil {
			return nil, err
		}
		var cur csvbase.Key[string]
		if curV != starlark.None {
			if cur, err = st.asStringKey("amount: currency", curV); err != nil {
				return nil, err
			}
		}
		pos := st.markStep(thread)
		return &starKey{kind: kindAmountValue, aval: csvbase.Amount(st.b, a, cur), pos: pos}, nil
	}
	if aV == starlark.None {
		return starlark.None, nil
	}
	switch av := aV.(type) {
	case *amountValue:
		if curV == starlark.None {
			return av, nil
		}
		curS, ok := curV.(starlark.String)
		if !ok {
			return nil, fmt.Errorf("csvstar: amount: currency expects a string, got %s", describeValueGot(curV))
		}
		if curS == "" {
			return av, nil
		}
		return newAmountValue(av.number, string(curS)), nil
	case *decimalValue:
		curS, ok := curV.(starlark.String)
		if !ok || curS == "" {
			return nil, fmt.Errorf("csvstar: amount: currency is required for a decimal input")
		}
		return newAmountValue(av.d, string(curS)), nil
	default:
		return nil, fmt.Errorf("csvstar: amount: a expects an amount key, amount value, or decimal, got %s", describeGot(aV))
	}
}

// builtinApply implements apply(f, *deps, kind="string"): a scalar escape
// hatch. See callback.go for the per-row resolution/invocation logic.
func (st *compileState) builtinApply(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("csvstar: apply: requires a callable f")
	}
	f, ok := args[0].(starlark.Callable)
	if !ok {
		return nil, fmt.Errorf("csvstar: apply: f expects a callable, got %s", describeGot(args[0]))
	}
	kind := "string"
	if err := starlark.UnpackArgs("apply", nil, kwargs, "kind?", &kind); err != nil {
		return nil, err
	}
	if kind != "string" && kind != "amount" {
		return nil, fmt.Errorf(`csvstar: apply: kind must be "string" or "amount"`)
	}
	deps := make([]*starKey, 0, len(args)-1)
	for i, v := range args[1:] {
		k, err := st.asKeyLift(fmt.Sprintf("apply: deps[%d]", i), v)
		if err != nil {
			return nil, err
		}
		deps = append(deps, k)
	}
	pos := st.markStep(thread)
	fnName := f.Name()

	if kind == "amount" {
		amtKey := csvbase.AddStep(st.b, func(c *csvbase.MappingState) (*csvkit.Amount, *ast.Diagnostic, error) {
			argv, diag := resolveDeps(deps, c)
			if diag != nil {
				return nil, diag, nil
			}
			ret, err := starlark.Call(rowThread(st.name), f, argv, nil)
			if err != nil {
				diag := callbackDiag(c, "apply", fnName, err)
				return nil, &diag, nil
			}
			switch rv := ret.(type) {
			case *amountValue:
				return &csvkit.Amount{Number: rv.number, CurrencyHint: rv.currency}, nil, nil
			case starlark.NoneType:
				return nil, nil, nil
			default:
				diag := callbackDiag(c, "apply", fnName, wrongReturnType(rv))
				return nil, &diag, nil
			}
		})
		return &starKey{kind: kindAmount, amt: amtKey, pos: pos}, nil
	}

	strKey := csvbase.AddStep(st.b, func(c *csvbase.MappingState) (string, *ast.Diagnostic, error) {
		argv, diag := resolveDeps(deps, c)
		if diag != nil {
			return "", diag, nil
		}
		ret, err := starlark.Call(rowThread(st.name), f, argv, nil)
		if err != nil {
			diag := callbackDiag(c, "apply", fnName, err)
			return "", &diag, nil
		}
		switch rv := ret.(type) {
		case starlark.String:
			return string(rv), nil, nil
		case starlark.NoneType:
			return "", nil, nil
		default:
			diag := callbackDiag(c, "apply", fnName, wrongReturnType(rv))
			return "", &diag, nil
		}
	})
	return &starKey{kind: kindString, str: strKey, pos: pos}, nil
}

// builtinOptional implements optional(k): a step that swallows k's
// soft-fail, yielding the kind's zero value instead of dropping the row.
func (st *compileState) builtinOptional(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var kv starlark.Value
	if err := starlark.UnpackArgs("optional", args, kwargs, "k", &kv); err != nil {
		return nil, err
	}
	k, err := st.asKey("optional: k", kv)
	if err != nil {
		return nil, err
	}
	pos := st.markStep(thread)
	switch k.kind {
	case kindString:
		out := csvbase.AddStep(st.b, func(c *csvbase.MappingState) (string, *ast.Diagnostic, error) {
			v, d := csvbase.Value(c, k.str)
			if d != nil {
				return "", nil, nil
			}
			return v, nil, nil
		})
		return &starKey{kind: kindString, str: out, pos: pos}, nil
	case kindDate:
		out := csvbase.AddStep(st.b, func(c *csvbase.MappingState) (time.Time, *ast.Diagnostic, error) {
			v, d := csvbase.Value(c, k.date)
			if d != nil {
				return time.Time{}, nil, nil
			}
			return v, nil, nil
		})
		return &starKey{kind: kindDate, date: out, pos: pos}, nil
	case kindAmount:
		out := csvbase.AddStep(st.b, func(c *csvbase.MappingState) (*csvkit.Amount, *ast.Diagnostic, error) {
			v, d := csvbase.Value(c, k.amt)
			if d != nil {
				return nil, nil, nil
			}
			return v, nil, nil
		})
		return &starKey{kind: kindAmount, amt: out, pos: pos}, nil
	case kindAmountValue:
		out := csvbase.AddStep(st.b, func(c *csvbase.MappingState) (*ast.Amount, *ast.Diagnostic, error) {
			v, d := csvbase.Value(c, k.aval)
			if d != nil {
				return nil, nil, nil
			}
			return v, nil, nil
		})
		return &starKey{kind: kindAmountValue, aval: out, pos: pos}, nil
	default:
		panic("csvstar: unknown key kind")
	}
}

// asOptionalStringKeyArg resolves v to a string key, treating None as
// "absent" (the zero Key).
func (st *compileState) asOptionalStringKeyArg(fn string, v starlark.Value) (csvbase.Key[string], error) {
	if v == starlark.None {
		return csvbase.Key[string]{}, nil
	}
	return st.asStringKey(fn, v)
}

// stringKeyListArg converts v (a list/tuple, or None for "no items") into a
// slice of string keys, lifting bare strings to const keys.
func (st *compileState) stringKeyListArg(fn string, v starlark.Value) ([]csvbase.Key[string], error) {
	if v == starlark.None {
		return nil, nil
	}
	items, err := iterateSequence(v)
	if err != nil {
		return nil, fmt.Errorf("csvstar: %s %s", fn, err)
	}
	out := make([]csvbase.Key[string], 0, len(items))
	for i, item := range items {
		k, err := st.asStringKey(fmt.Sprintf("%s[%d]", fn, i), item)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, nil
}

// metaFieldsFromDictArg converts v (a dict[str, K:string lift], or None for
// "no entries") into a []csvbase.MetaField, preserving dict iteration order.
func (st *compileState) metaFieldsFromDictArg(fn string, v starlark.Value) ([]csvbase.MetaField, error) {
	if v == starlark.None {
		return nil, nil
	}
	d, ok := v.(*starlark.Dict)
	if !ok {
		return nil, fmt.Errorf("csvstar: %s expects a dict, got %s", fn, describeGot(v))
	}
	items := d.Items()
	out := make([]csvbase.MetaField, 0, len(items))
	for _, item := range items {
		name, ok := item[0].(starlark.String)
		if !ok {
			return nil, fmt.Errorf("csvstar: %s keys must be strings, got %s", fn, describeGot(item[0]))
		}
		k, err := st.asStringKey(fmt.Sprintf("%s[%s]", fn, string(name)), item[1])
		if err != nil {
			return nil, err
		}
		out = append(out, csvbase.MetaField{Name: string(name), Value: k})
	}
	return out, nil
}

// builtinEmit implements emit(implementation, **deps): the general
// terminal, delegating per-row directive construction to a Starlark
// callback invoked as implementation(ctx, **deps) (csvstar spec §15.4).
func (st *compileState) builtinEmit(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if st.terminal != nil {
		return nil, fmt.Errorf("csvstar: emit: terminal already set")
	}
	if len(args) != 0 {
		return nil, fmt.Errorf("csvstar: emit: unexpected positional arguments")
	}

	type dep struct {
		name string
		key  *starKey
	}
	var implFn starlark.Callable
	var deps []dep
	for _, kw := range kwargs {
		name := string(kw[0].(starlark.String))
		if name == "implementation" {
			f, ok := kw[1].(starlark.Callable)
			if !ok {
				return nil, fmt.Errorf("csvstar: emit: implementation expects a callable, got %s", describeGot(kw[1]))
			}
			implFn = f
			continue
		}
		k, err := st.asKeyLift(fmt.Sprintf("emit: %s", name), kw[1])
		if err != nil {
			return nil, err
		}
		deps = append(deps, dep{name: name, key: k})
	}
	if implFn == nil {
		return nil, fmt.Errorf("csvstar: emit: implementation is required")
	}
	sort.Slice(deps, func(i, j int) bool { return deps[i].name < deps[j].name })
	fnName := implFn.Name()
	rowhashKey := csvbase.RowHashValue(st.b, st.name)

	st.terminal = func(_ context.Context, c *csvbase.MappingState) ([]ast.Directive, []ast.Diagnostic, error) {
		kwargsOut := make([]starlark.Tuple, 0, len(deps))
		for _, d := range deps {
			v, diag := d.key.resolve(c)
			if diag != nil {
				annotated := *diag
				annotated.Message = fmt.Sprintf("%s [dep %s at %s:%d]", diag.Message, d.name, d.key.pos.Filename(), d.key.pos.Line)
				return nil, []ast.Diagnostic{annotated}, nil
			}
			kwargsOut = append(kwargsOut, starlark.Tuple{starlark.String(d.name), kindToStarlark(d.key.kind, v)})
		}
		ctx := &starCtx{c: c, rowhashKey: rowhashKey}
		ret, err := starlark.Call(rowThread(st.name), implFn, starlark.Tuple{ctx}, kwargsOut)
		if err != nil {
			diag := callbackDiag(c, "emit", fnName, err)
			return nil, []ast.Diagnostic{diag}, nil
		}
		dirs, derr := directivesFromReturn(ret)
		if derr != nil {
			diag := callbackDiag(c, "emit", fnName, derr)
			return nil, []ast.Diagnostic{diag}, nil
		}
		return dirs, nil, nil
	}
	return starlark.None, nil
}

// builtinEmitTransaction implements emit_transaction(...): the convenience
// terminal for the primary+counter transaction shape, built over the same
// csvbase construction primitives as the rest of csvstar.
func (st *compileState) builtinEmitTransaction(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if st.terminal != nil {
		return nil, fmt.Errorf("csvstar: emit: terminal already set")
	}
	var (
		dateV, amountV                                    starlark.Value
		currencyV, accountV, counterV, payeeV, narrationV starlark.Value = starlark.None, starlark.None, starlark.None, starlark.None, starlark.None
		flagStr                                                          = "*"
		tagsV, linksV                                     starlark.Value = starlark.None, starlark.None
		metaV                                             starlark.Value = starlark.None
	)
	if err := starlark.UnpackArgs("emit_transaction", args, kwargs,
		"date", &dateV, "amount", &amountV,
		"currency?", &currencyV, "account?", &accountV, "counter?", &counterV,
		"payee?", &payeeV, "narration?", &narrationV,
		"flag?", &flagStr,
		"tags?", &tagsV, "links?", &linksV, "meta?", &metaV,
	); err != nil {
		return nil, err
	}

	date, err := st.asDateKey("emit_transaction: date", dateV)
	if err != nil {
		return nil, err
	}
	amount, err := st.asAmountKey("emit_transaction: amount", amountV)
	if err != nil {
		return nil, err
	}
	currency, err := st.asOptionalStringKeyArg("emit_transaction: currency", currencyV)
	if err != nil {
		return nil, err
	}
	account, err := st.asOptionalStringKeyArg("emit_transaction: account", accountV)
	if err != nil {
		return nil, err
	}
	if account == (csvbase.Key[string]{}) {
		// :account is optional in the form but required at runtime; an
		// absent value drops every row with DiagMissingAccount, matching a
		// blank value.
		account = csvbase.Const(st.b, "")
	}
	counter, err := st.asOptionalStringKeyArg("emit_transaction: counter", counterV)
	if err != nil {
		return nil, err
	}
	payee, err := st.asOptionalStringKeyArg("emit_transaction: payee", payeeV)
	if err != nil {
		return nil, err
	}
	narration, err := st.asOptionalStringKeyArg("emit_transaction: narration", narrationV)
	if err != nil {
		return nil, err
	}
	if len(flagStr) != 1 {
		return nil, fmt.Errorf("csvstar: emit_transaction: flag must be a single character")
	}
	tagKeys, err := st.stringKeyListArg("emit_transaction: tags", tagsV)
	if err != nil {
		return nil, err
	}
	linkKeys, err := st.stringKeyListArg("emit_transaction: links", linksV)
	if err != nil {
		return nil, err
	}
	metaFields, err := st.metaFieldsFromDictArg("emit_transaction: meta", metaV)
	if err != nil {
		return nil, err
	}

	primary := csvbase.Posting(st.b, csvbase.PostingSpec{
		Account: account,
		Amount:  csvbase.Amount(st.b, csvbase.RequireAmount(st.b, amount, ""), currency),
	})
	txn := csvbase.Transaction(st.b, csvbase.TxnSpec{
		Date:      date,
		Flag:      flagStr[0],
		Payee:     payee,
		Narration: narration,
		Tags:      csvbase.StringList(st.b, tagKeys...),
		Links:     csvbase.StringList(st.b, linkKeys...),
		Meta:      csvbase.Meta(st.b, metaFields...),
		Postings:  csvbase.DoubleEntry(st.b, primary, counter),
	})
	st.terminal = csvbase.EmitTx(txn)
	st.stepsMade = true
	return starlark.None, nil
}
