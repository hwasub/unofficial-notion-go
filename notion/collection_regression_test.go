package notion

import (
	"strings"
	"testing"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func TestRollupOriginalDateKeepsRangeAndMidnight(t *testing.T) {
	rm, coll, row := rollupFixture(t)
	ids := collectionPageRowIDs(2)
	row.Properties["rel"] = richMentions("p", ids...)
	for i, id := range ids {
		rm.Block[id].Properties["due"] = timedProperty("2024-01-01", "00:00", []string{"2024-02-01", "2024-03-01"}[i], "14:35", "")
	}
	for _, op := range []string{"show_original", "show_unique"} {
		prop := coll.Schema["total"]
		prop.Rollup.target, prop.Rollup.targetType, prop.Rollup.operator = "due", "date", op
		coll.Schema["dates"] = prop
		got := visibleText(collectionPropertyHTML(rm, row, coll, "dates", RenderInput{}))
		for _, part := range []string{"Jan 1, 2024", "Feb 1, 2024", "Mar 1, 2024", "12:00 AM", "2:35 PM"} {
			assertContains(t, got, part)
		}
	}
}

func TestRollupRejectsWrongParentActiveCellAndDepth(t *testing.T) {
	for _, which := range []string{"parent", "cycle", "depth"} {
		t.Run(which, func(t *testing.T) {
			rm, coll, row := rollupFixture(t)
			ctx := newFormulaContext(row, coll, rm, RenderInput{})
			switch which {
			case "parent":
				coll.Schema["rel"] = collectionProperty{Type: "relation", CollectionID: databaseBlockID}
				rm.Collection[databaseBlockID] = coll
			case "cycle":
				ctx.active[formulaCell{row.ID, "total"}] = true
			case "depth":
				ctx.depth = maxFormulaDepth
			}
			if _, ok := ctx.computed("total", coll.Schema["total"], false); ok {
				t.Error("unsafe rollup accepted")
			}
		})
	}
}

func TestEmptyRollupSumKeepsTargetCurrency(t *testing.T) {
	rm, coll, row := rollupFixture(t)
	coll.Schema["amount"] = collectionProperty{Type: "number", NumberFormat: "dollar"}
	coll.Schema["rel"] = collectionProperty{Type: "relation", CollectionID: databaseCollectionID}
	delete(row.Properties, "rel")
	assertContains(t, visibleText(collectionPropertyHTML(rm, row, coll, "total", RenderInput{})), "$0.00")
}

func TestReferenceOrdinalsAndEquationBrackets(t *testing.T) {
	for d, want := range map[int]string{11: "11th", 12: "12th", 13: "13th", 21: "21st"} {
		if got := dateToken(time.Date(2024, 1, d, 0, 0, 0, 0, time.UTC), "Do"); got != want {
			t.Error(got)
		}
	}
	v := []any{[]any{"‣", []any{[]any{"e", "[a,b]"}}}}
	if equationText(v) != "[a,b]" {
		t.Error("lost equation brackets")
	}
	assertContains(t, richText(v), `data-tex="[a,b]">[a,b]</span>`)
}

func TestMissingRelationsIgnoreRouting(t *testing.T) {
	ids := collectionPageRowIDs(2)
	in := RenderInput{PageURLs: map[string]string{ids[0]: "/first", ids[1]: "/second"}}
	assertContains(t, renderCollectionRelation(richMentions("p", ids...), recordMap{}, in), "2 linked pages")
}

func TestEmptyGroupUsesPropertyLabel(t *testing.T) {
	for _, kind := range []string{"board", "list", "table"} {
		v := groupedView{viewType: kind, schemaType: "select", reported: []any{groupOf("select", nil)}, rows: map[string][]string{"results:select:uncategorized": {"Row"}}}
		rm := v.recordMap()
		rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["schema"].(map[string]any)["group"].(map[string]any)["name"] = "Priority"
		assertContains(t, visibleText(renderFinding(t, rm, databasePageID)), "No Priority")
	}
}

func TestEmailPropertyPreservesAddress(t *testing.T) {
	for addr, want := range map[string]string{"a/b@b.com": "a/b@b.com", "a@b.com?subject=x": "a@b.com?subject=x", "a&b@b.com": "a&amp;b@b.com", "user@münchen.de": "user@münchen.de"} {
		assertContains(t, renderEmailLink(addr), `href="mailto:`+want+`"`)
	}
}

func TestOddDatabaseFormatDoesNotDropPage(t *testing.T) {
	for _, key := range []string{"collection", "collection_view"} {
		for _, bad := range []any{"invalid", []any{}} {
			rm := databaseRecordMap(map[string]any{databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}}})
			for _, rec := range rm[key].(map[string]any) {
				rec.(map[string]any)["format"] = bad
			}
			got, err := RenderPage(RenderInput{PageID: databaseBlockID, RecordMap: marshalRecordMapObject(t, rm)})
			if err != nil || !strings.Contains(got, "First book") {
				t.Error(key, err)
			}
		}
	}
}

func TestClockCacheMatchesTrimmedFormula(t *testing.T) {
	for _, name := range []string{" now ", "\tnow\n", "\u2002now\u2002"} {
		page := collectionPage{view: map[string]any{"type": "table"}, schema: map[string]any{"time": map[string]any{"type": "formula", "formula": formulaCall(name)}}, rows: []map[string]any{{}}}
		in := RenderInput{PageID: collectionPageRootID, RecordMap: page.marshal(t), Now: time.Unix(1800000000, 0)}
		key := RenderCacheKey(in, "")
		in.Now = in.Now.Add(time.Minute)
		if key == RenderCacheKey(in, "") {
			t.Errorf("same cache key for %q", name)
		}
	}
}

func TestSavedComputedLists(t *testing.T) {
	items := []any{map[string]any{"type": "number", "value": 12.5}, map[string]any{"type": "number", "value": 30}}
	page := collectionPage{view: map[string]any{"type": "table"}, schema: map[string]any{
		"calc": map[string]any{"type": "formula", "result_type": "number"},
		"sum":  map[string]any{"type": "rollup", "result_type": "number", "aggregation": "show_original", "relation_property": "rel", "target_property": "cost"},
	}, rows: []map[string]any{{"calc": items, "sum": items, "rel": richMentions("p", databaseRowID)}}}
	got, err := RenderPage(RenderInput{PageID: collectionPageRootID, RecordMap: page.marshal(t)})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{">12.5<", ">30<"} {
		if strings.Count(got, want) != 2 {
			t.Errorf("stored formula and rollup should both contain %s: %s", want, got)
		}
	}
}

func TestTypedRollupAndDependentFormula(t *testing.T) {
	for _, tc := range []struct {
		kind, op string
		value    any
		want     string
	}{
		{"boolean", "checked", true, "1"}, {"boolean", "checked", false, "0"}, {"number", "sum", 12.5, "12.5"}, {"date", "earliest_date", map[string]any{"start_date": "2024-02-01"}, "Feb 1, 2024"},
	} {
		rm, coll, row := rollupFixture(t)
		id := collectionPageRowIDs(1)[0]
		row.Properties["rel"] = richMentions("p", id)
		target := rm.Block[id]
		target.Properties["f"] = map[string]any{"type": tc.kind, tc.kind: tc.value}
		coll.Schema["f"] = collectionProperty{Type: "formula", ResultType: tc.kind}
		coll.Schema["r"] = collectionProperty{Type: "rollup", Rollup: rollupSpec{relation: "rel", target: "f", targetType: "formula", operator: tc.op}}
		if got := visibleText(collectionPropertyHTML(rm, row, coll, "r", RenderInput{})); got != tc.want {
			t.Errorf("%s rollup = %q, want %q", tc.kind, got, tc.want)
		}
		if tc.kind == "boolean" {
			checked := tc.value.(bool)
			if got := collectionPropertyHTML(rm, target, coll, "f", RenderInput{}); strings.Contains(got, " checked>") != checked {
				t.Errorf("checkbox = %s", got)
			}
			node := formulaCall("if", formulaPropertyValue("f", "boolean"), "yes", "no")
			if v, ok := evalCollectionFormula(node, target, coll, rm.scratch); !ok || (v == "yes") != checked {
				t.Errorf("condition for %t = %v", checked, v)
			}
		}
	}
}

func TestComputedCurrencyPreservesCents(t *testing.T) {
	for _, kind := range []string{"formula", "rollup"} {
		schema := collectionProperty{Type: kind, ResultType: "number", NumberFormat: "dollar"}
		for amount, want := range map[string]string{"123456789012.34": "$123,456,789,012.34", "12345678901234.25": "$12,345,678,901,234.25", "-12345678901234.25": "-$12,345,678,901,234.25"} {
			got := renderCollectionComputedProperty([]any{[]any{amount}}, schema, recordMap{}, RenderInput{})
			if !strings.Contains(got, want) {
				t.Errorf("%s %s = %q, want %s", kind, amount, got, want)
			}
		}
	}
}

func TestEmptyValuesUseComputedAndTimestampFallbacks(t *testing.T) {
	for _, value := range []any{nil, "", []any{}, map[string]any{}, []any{[]any{""}}, map[string]any{"type": "array", "value": []any{}}, map[string]any{"type": "number", "value": nil}} {
		rm, coll, row := rollupFixture(t)
		row.CreatedTime, row.LastEditedTime = float64(1780297200000), float64(1780297200000)
		coll.Schema["calc"] = collectionProperty{Type: "formula", ResultType: "number", Formula: formulaCall("add", 2.0, 3.0)}
		coll.Schema["created"] = collectionProperty{Type: "created_time"}
		coll.Schema["edited"] = collectionProperty{Type: "last_edited_time"}
		coll.Schema["sum"] = collectionProperty{Type: "rollup", Rollup: rollupSpec{relation: "rel", target: "calc", operator: "sum", targetType: "formula"}}
		id := collectionPageRowIDs(1)[0]
		row.Properties["rel"] = richMentions("p", id)
		rm.Block[id].Properties["calc"] = value
		for field, want := range map[string]string{"calc": ">5<", "created": "Jun 1, 2026", "edited": "Jun 1, 2026", "sum": ">5<"} {
			row.Properties[field] = value
			if got := collectionPropertyHTML(rm, row, coll, field, RenderInput{}); !strings.Contains(got, want) {
				t.Errorf("%s with %#v: got %q, want %q", field, value, got, want)
			}
		}
		if got, ok := evalCollectionFormula(formulaPropertyValue("calc", "number"), row, coll, rm.scratch); !ok || got != float64(5) {
			t.Errorf("dependent formula for %#v = %v, %v", value, got, ok)
		}
	}
}

func TestComputedNumberDisplay(t *testing.T) {
	for value, want := range map[float64]string{
		0.30000000000000004: "0.3", 0.7999999999999999: "0.8", 434.99999999999994: "435",
		12345678901234.25: "12345678901234.25", 10000000000000.01: "10000000000000.01",
		1.2345678901234567: "1.2345678901234567",
	} {
		for _, kind := range []string{"formula", "rollup"} {
			got := collectionNumberHTML(value, collectionProperty{Type: kind})
			assertContains(t, got, ">"+want+"<")
		}
		if got := formatCollectionAggregationNumber(value, "number", notionrecordmap.CollectionCalculation{Aggregator: "sum"}, collection{}); got != want {
			t.Errorf("sum %v: got %s, want %s", value, got, want)
		}
		if got, ok := evalCollectionFormula(formulaCall("format", value), block{}, collection{}, &renderScratch{}); !ok || got != want {
			t.Errorf("format %v: got %v, want %s", value, got, want)
		}
	}
}

func TestTimestampListUsesBlockTime(t *testing.T) {
	for _, kind := range []string{"created_time", "last_edited_time"} {
		row := block{CreatedTime: float64(1780297200000), LastEditedTime: float64(1780297200000), Properties: map[string]any{"when": []any{map[string]any{"type": "date", "start_date": "2026-03-04"}}}}
		coll := collection{Schema: map[string]collectionProperty{"when": {Type: kind}}}
		got := collectionPropertyHTML(recordMap{}, row, coll, "when", RenderInput{})
		if !strings.Contains(got, "Jun 1, 2026") {
			t.Errorf("%s: %s", kind, got)
		}
	}
}
