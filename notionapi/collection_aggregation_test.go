package notionapi

import (
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func TestCollectionCalculationReducers(t *testing.T) {
	loader := queryLoader(t, map[string]any{"type": "table", "query2": map[string]any{"aggregations": []any{
		map[string]any{"property": "title", "aggregator": "count"},
		map[string]any{"property": "p:x", "aggregator": "sum"},
		map[string]any{"property": "date", "aggregator": "date_range"},
		map[string]any{"property": "bad", "aggregator": "unknown"},
	}}})
	reducers := notionrecordmap.AsMap(loader["reducers"])
	for property, op := range map[string]string{"title": "count", "p:x": "sum", "date": "date_range"} {
		reducer := notionrecordmap.AsMap(reducers["aggregation:"+op+":"+property])
		agg := notionrecordmap.AsMap(reducer["aggregation"])
		if reducer["type"] != "aggregation" || agg["aggregator"] != op || agg["property"] != property {
			t.Errorf("missing %s %s in %v", property, op, reducers)
		}
	}
	if len(reducers) != 4 {
		t.Errorf("unexpected reducers %v", reducers)
	}
}

func TestCalculationsCannotCountHiddenGroups(t *testing.T) {
	view := groupedBoard(map[string]any{"property": "prop", "hidden": true, "value": map[string]any{"type": "select", "value": "Closed"}})
	view["query2"] = map[string]any{"aggregations": []any{map[string]any{"property": "title", "aggregator": "count"}}}
	reducers := notionrecordmap.AsMap(queryLoader(t, view)["reducers"])
	if _, ok := reducers["aggregation:count:title"]; ok {
		t.Fatal("requested a total including hidden rows")
	}
}
