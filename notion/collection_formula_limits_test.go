package notion

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func formulaPropertyValue(id string, resultType string) map[string]any {
	return map[string]any{"type": "property", "id": id, "result_type": resultType}
}

// Reading a property costs its length each time, however little of it the
// formula goes on to use.
func TestFormulaPropertyReadsAreChargedBySize(t *testing.T) {
	const size, reads = 1 << 20, 8
	parts := make([]any, 0, size/64)
	for range size / 64 {
		parts = append(parts, []any{strings.Repeat("x", 64)})
	}
	row := block{ID: hardeningID('c', 0), Properties: map[string]any{"big": parts}}
	coll := collection{Schema: map[string]collectionProperty{"big": {Type: "text"}}}
	scratch := &renderScratch{}
	for range reads {
		evalCollectionFormula(formulaPropertyValue("big", "text"), row, coll, scratch)
	}
	if want := reads * size / 64; scratch.formulaWork < want {
		t.Errorf("%d reads of a %d byte property were charged %d units of work, want at least %d", reads, size, scratch.formulaWork, want)
	}
}

// A list has no length that the limit on text sees, so a formula takes none
// for a value: not in the place of a node and not as a constant.
func TestFormulaTakesNoListForAValue(t *testing.T) {
	list := []any{"y", "y", "y"}
	for name, formula := range map[string]map[string]any{
		"list as an argument":  formulaCall("contains", list, formulaText("z")),
		"list as a constant":   formulaCall("contains", map[string]any{"type": "constant", "value_type": "string", "value": list}, formulaText("z")),
		"object as a constant": formulaCall("format", map[string]any{"type": "constant", "value_type": "string", "value": map[string]any{"a": "y"}}),
	} {
		if value, ok := evalCollectionFormula(formula, block{}, collection{}, &renderScratch{}); ok {
			t.Errorf("%s: the formula returned %v", name, value)
		}
	}
	if value, ok := evalCollectionFormula(formulaCall("contains", "xyz", formulaText("y")), block{}, collection{}, &renderScratch{}); !ok || value != true {
		t.Errorf("text as an argument: the formula returned %v, %v", value, ok)
	}
}

// With "a+b|a" every match looks at the rest of the text before it settles for
// one byte, so replacing all matches takes the square of the length. The work
// is charged for as the matches are found, and a long text is refused.
func TestFormulaReplaceAllChargesForEveryMatch(t *testing.T) {
	replace := func(size int) (any, bool) {
		formula := formulaCall("replaceAll", formulaPropertyValue("text", "text"), formulaText("a+b|a"), formulaText(""))
		row := block{Properties: map[string]any{"text": []any{[]any{strings.Repeat("a", size)}}}}
		coll := collection{Schema: map[string]collectionProperty{"text": {Type: "text"}}}
		return evalCollectionFormula(formula, row, coll, &renderScratch{})
	}
	if value, ok := replace(256); !ok || value != "" {
		t.Errorf("a short text: the formula returned %v, %v", value, ok)
	}
	within(t, 30*time.Second, func() {
		if value, ok := replace(maxFormulaText); ok {
			t.Errorf("a text of %d bytes: the formula returned %d bytes", maxFormulaText, len(formulaString(value)))
		}
	})
}

// Every match of a pattern with capture groups takes two integers for each
// group, and an empty pattern matches at every byte.
func TestFormulaReplaceAllBoundsItsMatches(t *testing.T) {
	formula := formulaCall("replaceAll", formulaPropertyValue("text", "text"), formulaText(strings.Repeat("()", maxFormulaPatternGroups)), formulaText(""))
	row := block{Properties: map[string]any{"text": []any{[]any{strings.Repeat("a", maxFormulaText)}}}}
	coll := collection{Schema: map[string]collectionProperty{"text": {Type: "text"}}}
	allocated := allocatedBytes(func() { evalCollectionFormula(formula, row, coll, &renderScratch{}) })
	if allocated > 4<<20 {
		t.Errorf("one replaceAll over %d bytes allocated %d MiB", maxFormulaText, allocated>>20)
	}
}

// A short pattern with nested counted repetition compiles to a program of a
// hundred megabytes. Its size shows before it is compiled.
func TestFormulaPatternsAreSizedBeforeTheyAreCompiled(t *testing.T) {
	for _, pattern := range []string{
		`(?:` + strings.Repeat("a", maxFormulaPattern-12) + `){1000}`,
		`(?:` + strings.Repeat("a?", (maxFormulaPattern-12)/2) + `){1000}`,
		`(?:` + strings.Repeat("(?i:k)", (maxFormulaPattern-12)/6) + `){1000}`,
	} {
		var compiled formulaPattern
		allocated := allocatedBytes(func() { compiled = compileFormulaPattern(pattern) })
		if compiled.re != nil {
			t.Errorf("pattern %.24q… of %d bytes was compiled", pattern, len(pattern))
		}
		if allocated > 4<<20 {
			t.Errorf("refusing pattern %.24q… of %d bytes allocated %d MiB", pattern, len(pattern), allocated>>20)
		}
	}
}

// Arithmetic at the edges returns no number that is not finite and no date
// outside the years 0 to 9999, and its results can be shown.
func TestFormulaResultsStayInRangeAtNumericEdges(t *testing.T) {
	num := func(value string) map[string]any {
		return map[string]any{"type": "constant", "value_type": "number", "value": value}
	}
	date := formulaPropertyValue("when", "date")
	text := formulaPropertyValue("text", "text")
	row := block{Properties: map[string]any{
		"when": []any{[]any{"‣", []any{[]any{"d", map[string]any{"start_date": "9999-12-31", "end_date": "0000-01-01"}}}}},
		"text": []any{[]any{"héllo wörld"}},
	}}
	coll := collection{Schema: map[string]collectionProperty{"when": {Type: "date"}, "text": {Type: "text"}}}
	numbers := []string{"0", "-0", "1", "-1", "0.5", "1e9", "1e9+1", "1000000001", "-1000000001", "1e308", "-1e308", "5e-324", "9.3e18", "-9.3e18", "8.64e15", "8640000000000001", "2147483648", "NaN", "Inf", "-Inf", "1e999"}
	units := []string{"years", "quarters", "months", "weeks", "days", "hours", "minutes", "", "bogus"}
	check := func(formula map[string]any) {
		value, ok := evalCollectionFormula(formula, row, coll, &renderScratch{})
		if !ok {
			return
		}
		switch typed := value.(type) {
		case float64:
			if typed != typed || typed > 1.797e308 || typed < -1.797e308 {
				t.Errorf("%v = %v", formula, typed)
			}
		case time.Time:
			if year := typed.Year(); year < 0 || year > 9999 {
				t.Errorf("%v = year %d", formula, year)
			}
		}
		renderCollectionFormulaResult(value, collectionProperty{NumberFormat: "dollar"}, recordMap{}, RenderInput{})
	}
	for _, a := range numbers {
		for _, unit := range units {
			check(formulaCall("dateAdd", date, num(a), formulaText(unit)))
			check(formulaCall("dateSubtract", formulaCall("now"), num(a), formulaText(unit)))
			check(formulaCall("dateBetween", formulaCall("dateAdd", formulaCall("now"), num(a), formulaText(unit)), formulaCall("end", date), formulaText(unit)))
		}
		check(formulaCall("fromTimestamp", num(a)))
		check(formulaCall("formatDate", formulaCall("fromTimestamp", num(a)), formulaText("YYYY [x] dddd [")))
		for _, b := range numbers {
			for _, op := range []string{"add", "subtract", "multiply", "divide", "mod", "pow", "min", "max"} {
				check(formulaCall(op, num(a), num(b)))
			}
			check(formulaCall("slice", text, num(a), num(b)))
			check(formulaCall("slice", text, num(a)))
		}
		for _, op := range []string{"sqrt", "cbrt", "exp", "ln", "log2", "log10", "round", "floor", "ceil", "sign", "abs", "unaryMinus"} {
			check(formulaCall(op, num(a)))
		}
	}
}

func TestUnusedFormulaArguments(t *testing.T) {
	const count = 1000
	large := strings.Repeat(`{"type":"constant","value":"x"},`, count) + "0"
	raw := []byte(`{"type":"formula","formula2":[` + large + `],"formula":{"type":"function","name":"add","args":[` + large + `]}}`)
	allocs := testing.AllocsPerRun(3, func() {
		var field collectionProperty
		if err := json.Unmarshal(raw, &field); err != nil {
			t.Fatal(err)
		}
	})
	if allocs >= count {
		t.Errorf("decoding a field without evaluating it took %.0f allocations for %d arguments", allocs, count)
	}
}

func TestFormulaArgumentsAreEvaluatedForEachRow(t *testing.T) {
	const raw = `{"type":"formula","formula2":"unused","formula":{"type":"function","name":"add","result_type":"number","args":[{"type":"property","id":"n","result_type":"number"},{"type":"function","name":"add","args":[1,2]}]}}`
	var field collectionProperty
	if err := json.Unmarshal([]byte(raw), &field); err != nil {
		t.Fatal(err)
	}
	coll := collection{Schema: map[string]collectionProperty{"n": {Type: "number"}, "sum": field}}
	for n, want := range map[string]float64{"2": 5, "5": 8} {
		row := block{ID: n, Properties: map[string]any{"n": []any{[]any{n}}}}
		if got, ok := evalCollectionFormula(field.Formula, row, coll, &renderScratch{}); !ok || got != want {
			t.Errorf("evaluating n + 3 with n = %s gave %v, %t", n, got, ok)
		}
	}
}
