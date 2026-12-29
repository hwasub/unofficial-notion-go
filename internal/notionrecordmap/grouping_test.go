package notionrecordmap

import "testing"

func TestLegacyBoardGrouping(t *testing.T) {
	view := map[string]any{
		"type": "board", "query2": map[string]any{"group_by": "stage"},
		"format": map[string]any{"board_groups2": []any{
			map[string]any{"property": "stage", "value": map[string]any{"type": "select"}, "hidden": true},
			map[string]any{"property": "stage", "value": map[string]any{"type": "select", "value": "Ready"}},
		}},
	}
	g := ViewGrouping(view)
	if g == nil || g.By["property"] != "stage" || g.By["type"] != "select" || g.ResultKey != "board_columns" || len(g.Groups) != 2 || !g.Groups[0].Hidden || g.Groups[1].Key != "select:Ready" || g.Groups[1].Filter() == nil {
		t.Fatalf("legacy grouping = %+v", g)
	}
}

func TestQueryGroupingUsesCurrentType(t *testing.T) {
	rm := map[string]any{"collection": map[string]any{"db": map[string]any{"id": "db", "schema": map[string]any{"stage": map[string]any{"type": "status"}}}}}
	columns := []any{map[string]any{"property": "stage", "value": map[string]any{"type": "select", "value": "Old"}, "hidden": true}}
	for _, view := range []map[string]any{
		{"type": "board", "format": map[string]any{"board_columns": columns, "board_columns_by": map[string]any{"property": "stage", "type": "select"}}},
		{"type": "board", "format": map[string]any{"board_columns": columns}},
		{"type": "board", "format": map[string]any{"board_groups2": columns}, "query": map[string]any{"group_by": "stage"}},
		{"type": "list", "format": map[string]any{"collection_groups": columns}, "query2": map[string]any{"group_by": map[string]any{"property": "stage", "type": "select"}}},
	} {
		query, space := QueryView(rm, "db", view, map[string]any{"format": map[string]any{"collection_pointer": map[string]any{"spaceId": "space"}}})
		g := ViewGrouping(query)
		if space != "space" || g == nil || g.By["property"] != "stage" || g.By["type"] != "status" || g.By["groupBy"] != "option" || len(g.Groups) != 1 || !g.Groups[0].Hidden {
			t.Errorf("grouping = %+v, space = %s", g, space)
		}
		if ViewGrouping(view).By["type"] != "select" {
			t.Error("saved view changed")
		}
	}
}
