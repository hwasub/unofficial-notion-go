package notion

import (
	"strings"
	"testing"
)

func TestLegacyBoardKeepsHiddenLanesPrivate(t *testing.T) {
	for _, server := range []bool{true, false} {
		groups := []any{groupOf("select", "Ready"), hiddenGroupOf("select", "Closed"), groupOf("select", "Later")}
		view := groupedView{viewType: "board", schemaType: "select", values: map[string]string{"A": "Ready", "B": "Closed"}, rows: map[string][]string{"collection_group_results": {"A", "B"}}}
		if server {
			view.reported = []any{groups[0], groupOf("select", "Closed"), groups[2]}
			view.rows = map[string][]string{"results:select:Ready": {"A"}, "results:select:Closed": {"B"}, "results:select:Later": {}}
		}
		rm := view.recordMap()
		v := rm["collection_view"].(map[string]any)[databaseListViewID].(map[string]any)
		v["format"] = map[string]any{"board_groups2": groups}
		v["query2"] = map[string]any{"group_by": "group"}
		want := "A | B"
		if server {
			want = "Ready | A | Later"
		}
		if got := visibleText(renderFinding(t, rm, databasePageID)); got != want {
			t.Errorf("server=%t got %q", server, got)
		}
	}
}

func TestCollectionHideEmptyGroups(t *testing.T) {
	for _, kind := range []string{"list", "table"} {
		for _, hide := range []bool{true, false} {
			for _, server := range []bool{true, false} {
				v := groupedView{viewType: kind, schemaType: "select", listed: []any{groupOf("select", "Empty"), groupOf("select", "Open")}, values: map[string]string{"Plan": "Open"}, rows: map[string][]string{"collection_group_results": {"Plan"}}}
				if server {
					v.rows = map[string][]string{"results:select:Empty": {}, "results:select:Open": {"Plan"}}
				}
				rm := v.recordMap()
				format := rm["collection_view"].(map[string]any)[databaseListViewID].(map[string]any)["format"].(map[string]any)
				format["collection_group_by"].(map[string]any)["hideEmptyGroups"] = hide
				got := visibleText(renderFinding(t, rm, databasePageID))
				if strings.Contains(got, "Empty | 0") == hide {
					t.Errorf("%s hide=%t server=%t got %q", kind, hide, server, got)
				}
			}
		}
	}
}

func TestCollectionViewMessages(t *testing.T) {
	for _, tc := range []struct {
		kind, want string
		private    bool
	}{
		{"chart", "Chart views are not supported", false},
		{"map", "This view is not supported", false},
		{"table", "This database is not public", true},
		{"table", "Name | No rows", false},
		{"board", "No rows", false},
	} {
		v := groupedView{viewType: tc.kind, schemaType: "select", listed: []any{groupOf("select", "Ready")}, rows: map[string][]string{"collection_group_results": {}}}
		if tc.kind != "board" {
			v.listed = nil
		}
		rm := v.recordMap()
		if tc.private {
			delete(rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any), "schema")
		}
		if got := visibleText(renderFinding(t, rm, databasePageID)); got != tc.want {
			t.Errorf("%s got %q want %q", tc.kind, got, tc.want)
		}
	}
}

func TestCollectionAuditColumnsRequireValues(t *testing.T) {
	p := collectionPage{schema: map[string]any{"a": map[string]any{"name": "Author", "type": "created_by"}, "e": map[string]any{"name": "Editor", "type": "last_edited_by"}}, view: map[string]any{"type": "table"}, rows: []map[string]any{{"e": [][]string{{"Kim"}}}}}
	for _, empty := range []any{nil, "", []any{}, map[string]any{}, map[string]any{"type": "array", "value": []any{}}} {
		for _, absent := range []string{"a", "e"} {
			p.rows[0] = map[string]any{"a": [][]string{{"Kim"}}, "e": [][]string{{"Kim"}}}
			if empty == nil {
				delete(p.rows[0], absent)
			} else {
				p.rows[0][absent] = empty
			}
			got, err := RenderPage(RenderInput{RecordMap: p.marshal(t), PageID: collectionPageRootID})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got, "Author") != (absent != "a") || strings.Contains(got, "Editor") != (absent != "e") || strings.Count(got, "Kim") != 1 {
				t.Errorf("wrong attribution for %s with %#v", absent, empty)
			}
		}
	}
}

func TestRowPageOrderAndVisibility(t *testing.T) {
	raw := `{"block":{"` + databaseRowID + `":{"id":"` + databaseRowID + `","type":"page","parent_table":"collection","parent_id":"` + databaseCollectionID + `","properties":{"title":[["Title"]],"z":[["1"]],"a":[["2"]],"b":[["private"]],"f":[["hidden"]]}}},"collection":{"` + databaseCollectionID + `":{"schema":{"z":{"type":"text","name":"Last"},"a":{"type":"number","name":"First"},"b":{"type":"text","name":"Secret"},"c":{"type":"text","name":"Empty"},"f":{"type":"text","name":"Hidden"}},"format":{"property_visibility":[{"property":"b","visibility":"hide"}],"collection_page_properties":[{"property":"f","visible":false}]}}}}`
	in := RenderInput{RecordMap: []byte(raw), PageID: databaseRowID}
	off := RenderCacheKey(in, "")
	got, err := RenderPage(in)
	if err != nil || visibleText(got) != "Title" {
		t.Fatalf("off = %s, %v", got, err)
	}
	in.ShowRowProperties = true
	if RenderCacheKey(in, "") == off {
		t.Fatal("shared key for two render options")
	}
	got, err = RenderPage(in)
	if err != nil || visibleText(got) != "Title | Last | 1 | First | 2" {
		t.Fatalf("on = %s, %v", got, err)
	}
	assertContains(t, got, "</h1><dl")
	assertContains(t, got, "notion-property-number")
}

func TestViewCalculationsByKey(t *testing.T) {
	page := collectionPage{view: map[string]any{"type": "table", "query2": map[string]any{"aggregations": []any{
		map[string]any{"property": "price", "aggregator": "sum"},
		map[string]any{"property": "title", "aggregator": "count"},
		map[string]any{"property": "due", "aggregator": "date_range"},
	}}}, schema: map[string]any{"price": map[string]any{"type": "number", "number_format": "dollar", "name": "Price"}, "due": map[string]any{"type": "date", "name": "Due"}}, query: map[string]any{
		"collection_group_results":   map[string]any{"blockIds": []string{}},
		"aggregation:count:title":    map[string]any{"aggregationResult": map[string]any{"type": "number", "value": 5}},
		"aggregation:sum:price":      map[string]any{"aggregationResult": map[string]any{"type": "number", "value": 1002.5}},
		"aggregation:average:price":  map[string]any{"aggregationResult": map[string]any{"type": "number", "value": 999}},
		"aggregation:date_range:due": map[string]any{"aggregationResult": map[string]any{"type": "date", "value": map[string]any{"start_date": "2026-01-01", "end_date": "2026-01-10"}}},
	}}
	got, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, visibleText(got), "Price Sum | $1,002.50 | Name Count | 5 | Due Date range | Jan 1, 2026 → Jan 10, 2026")
	assertNotContains(t, got, "999")
}

func TestRowPageVisibilityOverridesLegacyOrderFlags(t *testing.T) {
	rm := databaseRecordMap(map[string]any{})
	coll := rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)
	coll["format"] = map[string]any{
		"collection_page_properties": []any{map[string]any{"property": "author", "visible": false}, map[string]any{"property": "private", "visible": true}},
		"property_visibility":        []any{map[string]any{"property": "author", "visibility": "hide_if_empty"}, map[string]any{"property": "private", "visibility": "hide"}},
	}
	coll["schema"] = map[string]any{"author": map[string]any{"type": "text", "name": "Author"}, "private": map[string]any{"type": "text", "name": "Hidden"}}
	row := rm["block"].(map[string]any)[databaseRowID].(map[string]any)
	row["parent_id"], row["parent_table"] = databaseCollectionID, "collection"
	row["properties"] = map[string]any{"author": [][]string{{"Jane"}}, "private": [][]string{{"Hidden value"}}}
	for _, title := range []string{"First book", ""} {
		row["properties"].(map[string]any)["title"] = [][]string{{title}}
		got, err := RenderPage(RenderInput{PageID: databaseRowID, RecordMap: marshalRecordMapObject(t, rm), ShowRowProperties: true})
		if err != nil || !strings.Contains(got, "Jane") || strings.Contains(got, "Hidden") {
			t.Errorf("title %q got %s, %v", title, got, err)
		}
	}
}

func TestEmptyGroupsVisibleUnlessHidden(t *testing.T) {
	for _, kind := range []string{"list", "table"} {
		rm := groupedView{viewType: kind, schemaType: "select", listed: []any{groupOf("select", "Later")}, rows: map[string][]string{"results:select:Later": {}}}.recordMap()
		got := visibleText(renderFinding(t, rm, databasePageID))
		if !strings.Contains(got, "Later | 0") || !strings.Contains(got, "No rows") {
			t.Errorf("%s = %q", kind, got)
		}
	}
}

func TestBoardUsesOnlyTheReportedMemberships(t *testing.T) {
	v := groupedView{viewType: "board", schemaType: "select", listed: []any{groupOf("select", "Open"), hiddenGroupOf("select", "Closed")},
		rows:   map[string][]string{"results:select:Open": {"Shared", "Public"}, "results:select:Closed": {"Shared", "Private"}, "collection_group_results": {"Extra"}},
		values: map[string]string{"Public": "Closed", "Private": "Open"}}
	rm := v.recordMap()
	format := rm["collection_view"].(map[string]any)[databaseListViewID].(map[string]any)["format"].(map[string]any)
	delete(format, "board_columns_by")
	if got := visibleText(renderFinding(t, rm, databasePageID)); got != "Open | Shared | Public | Other | Extra" {
		t.Error(got)
	}
}

func TestHiddenSecondLabelWithoutItsOwnReducer(t *testing.T) {
	v := groupedView{viewType: "board", schemaType: "multi_select", listed: []any{groupOf("multi_select", "Ready"), hiddenGroupOf("multi_select", "Closed")}, rows: map[string][]string{"results:multi_select:Ready": {"Public", "Secret"}}, values: map[string]string{"Public": "Ready", "Secret": "Ready,Closed"}}
	got := renderFinding(t, v.recordMap(), databasePageID)
	assertContains(t, got, "Public")
	assertContains(t, got, "Secret")
}
