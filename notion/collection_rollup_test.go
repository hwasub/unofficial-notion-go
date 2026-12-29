package notion

import (
	"encoding/json"
	"strings"
	"testing"
)

func richMentions(kind string, ids ...string) []any {
	var parts []any
	for _, id := range ids {
		if len(parts) > 0 {
			parts = append(parts, []any{","})
		}
		parts = append(parts, []any{"‣", []any{[]any{kind, id}}})
	}
	return parts
}

func rollupFixture(t *testing.T) (recordMap, collection, block) {
	t.Helper()
	var coll collection
	if err := json.Unmarshal([]byte(`{"schema":{
		"amount":{"type":"number"},"done":{"type":"checkbox"},
		"due":{"type":"date"},"tag":{"type":"multi_select"},
		"twice":{"type":"formula","formula":{"type":"function","name":"multiply","args":[{"type":"property","id":"amount"},2]}},
		"stage":{"type":"status","options":[{"id":"a","value":"Shipped"},{"id":"b","value":"Pending"}],"groups":[{"name":"Complete","optionIds":["a"]},{"name":"Open","optionIds":["b"]}]},
		"total":{"type":"rollup","relation_property":"rel","target_property":"amount","target_property_type":"number","aggregation":"sum"},
		"calc":{"type":"formula","formula":{"type":"function","name":"add","args":[{"type":"property","id":"total","result_type":"number"},1]}},
		"loop":{"type":"rollup","relation_property":"self","target_property":"recur","target_property_type":"formula","aggregation":"sum"},
		"recur":{"type":"formula","formula":{"type":"property","id":"loop"}}
	}}`), &coll); err != nil {
		t.Fatal(err)
	}
	rm := recordMap{Block: map[string]block{}, Collection: map[string]collection{databaseCollectionID: coll}, scratch: &renderScratch{}}
	ids := collectionPageRowIDs(4)
	for i, id := range ids {
		props := map[string]any{"amount": []any{[]any{[]string{"2", "8", "2", "4"}[i]}}, "stage": []any{[]any{"Pending"}}}
		if i == 1 {
			props["done"] = []any{[]any{"Yes"}}
			props["stage"] = []any{[]any{"Shipped"}}
			props["tag"] = []any{[]any{"A,B"}}
		}
		if i == 2 {
			props["tag"] = []any{[]any{"A"}}
		}
		if i < 2 {
			props["due"] = timedProperty([]string{"2026-05-01", "2026-04-01"}[i], "", "", "", "")
		}
		rm.Block[id] = block{ID: id, Type: "page", ParentID: databaseCollectionID, Properties: props}
	}
	root := block{ID: databaseRowID, ParentID: databaseCollectionID, Type: "page", Properties: map[string]any{"rel": richMentions("p", ids...), "self": richMentions("p", databaseRowID)}}
	rm.Block[root.ID] = root
	return rm, coll, root
}

func TestLoadedRollups(t *testing.T) {
	rm, coll, row := rollupFixture(t)
	for _, tc := range []struct{ target, aggregation, want string }{
		{"amount", "show_original", "2 | , | 8 | , | 2 | , | 4"}, {"amount", "show_unique", "2 | , | 8 | , | 4"},
		{"amount", "sum", "16"}, {"amount", "average", "4"}, {"amount", "median", "3"}, {"amount", "min", "2"}, {"amount", "max", "8"}, {"amount", "range", "6"},
		{"tag", "count", "4"}, {"tag", "count_values", "3"}, {"tag", "unique", "2"}, {"tag", "empty", "2"}, {"tag", "not_empty", "2"}, {"tag", "percent_empty", "50%"}, {"tag", "percent_not_empty", "50%"},
		{"done", "checked", "1"}, {"done", "unchecked", "3"}, {"done", "percent_checked", "25%"}, {"done", "percent_unchecked", "75%"},
		{"stage", "percent_per_group", "25%"}, {"stage", "count_per_group", "1"},
		{"due", "earliest_date", "Apr 1, 2026"}, {"due", "latest_date", "May 1, 2026"}, {"due", "date_range", "Apr 1, 2026 → May 1, 2026"},
		{"twice", "sum", "32"}, {"amount", "unknown", ""},
	} {
		var aggregation any = tc.aggregation
		if strings.HasSuffix(tc.aggregation, "_per_group") {
			aggregation = map[string]any{"operator": tc.aggregation, "groupName": "Complete"}
		}
		var prop collectionProperty
		raw, _ := json.Marshal(map[string]any{"type": "rollup", "relation_property": "rel", "target_property": tc.target, "target_property_type": coll.Schema[tc.target].Type, "aggregation": aggregation})
		if err := json.Unmarshal(raw, &prop); err != nil {
			t.Fatal(err)
		}
		coll.Schema["result"] = prop
		if got := visibleText(collectionPropertyHTML(rm, row, coll, "result", RenderInput{})); got != tc.want {
			t.Errorf("%s/%s = %q want %q", tc.target, tc.aggregation, got, tc.want)
		}
	}
	if got := visibleText(collectionPropertyHTML(rm, row, coll, "calc", RenderInput{})); got != "17" {
		t.Errorf("formula reading sum = %q", got)
	}
}

func TestIncompleteAndRecursiveRollupsStayBlank(t *testing.T) {
	rm, coll, row := rollupFixture(t)
	for _, property := range []string{"loop", "recur"} {
		if got := collectionPropertyHTML(rm, row, coll, property, RenderInput{}); got != "" {
			t.Errorf("cycle returned %s", got)
		}
	}
	delete(rm.Block, collectionPageRowIDs(1)[0])
	for _, property := range []string{"total", "calc"} {
		if got := collectionPropertyHTML(rm, row, coll, property, RenderInput{}); got != "" {
			t.Errorf("partial rollup returned %s", got)
		}
	}
	ids := make([]string, maxCollectionCellValues+1)
	for i := range ids {
		ids[i] = hardeningID('f', i)
		rm.Block[ids[i]] = rm.Block[collectionPageRowIDs(2)[1]]
	}
	row.Properties["rel"] = richMentions("p", ids...)
	if got := collectionPropertyHTML(rm, row, coll, "total", RenderInput{}); got != "" {
		t.Errorf("too-wide rollup returned %s", got)
	}
}

func TestRollupUsesDeclaredTypeWhenOnlyRowsAreLoaded(t *testing.T) {
	rm, coll, row := rollupFixture(t)
	rm.Collection = nil
	prop := coll.Schema["total"]
	prop.Rollup.target = "done"
	prop.Rollup.targetType = "checkbox"
	prop.Rollup.operator = "percent_checked"
	coll.Schema["progress"] = prop
	if got := visibleText(collectionPropertyHTML(rm, row, coll, "progress", RenderInput{})); got != "25%" {
		t.Fatalf("progress = %s", got)
	}
}

func TestRollupDateRangeEndAndEmpty(t *testing.T) {
	rm, coll, row := rollupFixture(t)
	prop := coll.Schema["total"]
	prop.Rollup.target = "due"
	prop.Rollup.targetType = "date"
	prop.Rollup.operator = "date_range"
	coll.Schema["dates"] = prop
	coll.Schema["last"] = collectionProperty{Type: "formula", Formula: formulaCall("formatDate", formulaCall("end", formulaPropertyValue("dates", "date")), "YYYY-MM-DD")}
	if got := visibleText(collectionPropertyHTML(rm, row, coll, "last", RenderInput{})); got != "2026-05-01" {
		t.Errorf("end = %s", got)
	}
	coll.Schema["hasNoDates"] = collectionProperty{Type: "formula", Formula: formulaCall("empty", formulaPropertyValue("dates", "date"))}
	row.Properties["rel"] = richMentions("p", collectionPageRowIDs(4)[3])
	if got := collectionPropertyHTML(rm, row, coll, "hasNoDates", RenderInput{}); !strings.Contains(got, " checked") {
		t.Errorf("empty = %s", got)
	}
}

func TestMissingRelationDoesNotBecomeFalse(t *testing.T) {
	rm, coll, row := rollupFixture(t)
	delete(rm.Block, collectionPageRowIDs(1)[0])
	coll.Schema["ready"] = collectionProperty{Type: "formula", ResultType: "checkbox", Formula: formulaCall("larger", formulaPropertyValue("total", "number"), 1.0)}
	if got := collectionPropertyHTML(rm, row, coll, "ready", RenderInput{}); got != "" {
		t.Errorf("missing target became %s", got)
	}
}
