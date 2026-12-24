package ingest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

const (
	databasePageID  = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	databaseBlockID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	databaseID      = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	databaseViewID  = "cccccccc-cccc-cccc-cccc-cccccccccccc"
)

// fakeDatabase is a Notion server for one page with one database view. Like
// Notion it returns the rows that match each requested group, and lists every
// status option except those the request marks as hidden.
type fakeDatabase struct {
	view    map[string]any
	options []string
	rows    map[string]string // status option by row ID

	mu      sync.Mutex
	queries []map[string]any // reducers of every queryCollection request
}

func (d *fakeDatabase) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/loadPageChunk":
		_ = json.NewEncoder(w).Encode(map[string]any{"recordMap": map[string]any{
			"block": map[string]any{
				databasePageID: pageBlock(databasePageID, "Root", []string{databaseBlockID})[1],
				databaseBlockID: boxed(map[string]any{
					"id": databaseBlockID, "type": "collection_view", "collection_id": databaseID, "view_ids": []any{databaseViewID},
				}),
			},
			"collection":      map[string]any{databaseID: boxed(map[string]any{"id": databaseID})},
			"collection_view": map[string]any{databaseViewID: boxed(d.view)},
		}})
	case "/queryCollection":
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
		d.mu.Lock()
		d.queries = append(d.queries, reducers)
		d.mu.Unlock()
		results, blocks := map[string]any{}, map[string]any{}
		for key, reducer := range reducers {
			results[key] = d.reduce(notionrecordmap.AsMap(reducer), blocks)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result":    map[string]any{"reducerResults": results},
			"recordMap": map[string]any{"block": blocks},
		})
	default:
		_, _ = w.Write([]byte(`{"recordMap":{}}`))
	}
}

func (d *fakeDatabase) reduce(reducer map[string]any, blocks map[string]any) map[string]any {
	switch reducer["type"] {
	case "groups":
		hidden := map[string]bool{}
		for _, raw := range notionrecordmap.AsSlice(reducer["groupSortPreference"]) {
			group := notionrecordmap.ParseCollectionGroup(raw)
			hidden[group.Key] = group.Hidden
		}
		groups := []any{}
		for _, option := range d.options {
			if !hidden["status:"+option] {
				groups = append(groups, map[string]any{"value": statusGroup(option)["value"], "visible": true})
			}
		}
		return map[string]any{"type": "groups", "results": groups}
	case "results":
		option := ""
		for _, raw := range notionrecordmap.AsSlice(notionrecordmap.AsMap(reducer["filter"])["filters"]) {
			filter := notionrecordmap.AsMap(notionrecordmap.AsMap(raw)["filter"])
			option = notionrecordmap.StringValue(notionrecordmap.AsMap(filter["value"])["value"])
		}
		ids := []any{}
		for id, status := range d.rows {
			if option == "" || option == status {
				ids = append(ids, id)
				blocks[id] = pageBlock(id, "Row", nil)[1]
			}
		}
		return map[string]any{"type": "results", "blockIds": ids}
	default:
		return map[string]any{"type": "aggregation", "aggregationResult": map[string]any{"type": "number", "value": 1}}
	}
}

func (d *fakeDatabase) fetch(t *testing.T) *Snapshot {
	t.Helper()
	server := httptest.NewServer(d)
	defer server.Close()
	snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: databasePageID}, testLimits(), FetchOptions{
		Client: notionapi.New(notionapi.WithAPIBaseURL(server.URL)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Errors) != 0 {
		t.Fatalf("snapshot errors = %#v", snapshot.Errors)
	}
	return snapshot
}

func statusGroup(option string) map[string]any {
	return map[string]any{"property": "status", "value": map[string]any{
		"type": "status", "value": map[string]any{"type": "by_option", "option": option},
	}}
}

func databaseView(viewType string, format map[string]any) map[string]any {
	return map[string]any{"id": databaseViewID, "type": viewType, "format": format}
}

// The first query of a view is already complete, so repeating it would only
// cost time and count against Notion's rate limit.
func TestFetchSnapshotQueriesCompleteViewsOnce(t *testing.T) {
	const rowID = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	groupBy := map[string]any{"property": "status", "type": "status"}
	counted := databaseView("table", map[string]any{"table_properties": []any{}})
	counted["query2"] = map[string]any{"aggregations": []any{map[string]any{"property": "title", "aggregator": "count"}}}
	hidden := statusGroup("Active")
	hidden["hidden"] = true
	tests := []struct {
		name string
		view map[string]any
		rows map[string]string
	}{
		{"board", databaseView("board", map[string]any{"board_columns_by": groupBy, "board_columns": []any{statusGroup("Active")}}), map[string]string{rowID: "Active"}},
		{"board with every column hidden", databaseView("board", map[string]any{"board_columns_by": groupBy, "board_columns": []any{hidden}}), map[string]string{rowID: "Active"}},
		{"grouped table", databaseView("table", map[string]any{"collection_group_by": groupBy, "collection_groups": []any{statusGroup("Active")}}), map[string]string{rowID: "Active"}},
		{"table that was grouped before", databaseView("table", map[string]any{"collection_groups": []any{statusGroup("Active")}}), map[string]string{rowID: "Active"}},
		{"table grouped by an unknown type", databaseView("table", map[string]any{
			"collection_group_by": map[string]any{"property": "size", "type": "number"},
			"collection_groups":   []any{map[string]any{"property": "size", "value": map[string]any{"type": "number", "value": 5}}},
		}), map[string]string{rowID: "Active"}},
		{"table with a count", counted, map[string]string{rowID: "Active"}},
		{"empty table", databaseView("table", map[string]any{}), nil},
		{"empty board", databaseView("board", map[string]any{"board_columns_by": groupBy, "board_columns": []any{statusGroup("Active")}}), nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			database := &fakeDatabase{view: tc.view, options: []string{"Active"}, rows: tc.rows}
			database.fetch(t)
			if len(database.queries) != 1 {
				t.Fatalf("queries = %d, want 1", len(database.queries))
			}
		})
	}
}

func TestCollectionQueryNeedsRepairForMissingRows(t *testing.T) {
	recordMap := recordMap(pageBlock("row-1", "Row", nil))
	table := databaseView("table", map[string]any{})
	board := databaseView("board", map[string]any{"board_columns_by": "status", "board_columns": []any{statusGroup("Active")}})
	rows := func(ids ...any) map[string]any { return map[string]any{"blockIds": ids} }
	tests := []struct {
		name  string
		view  map[string]any
		query any
		want  bool
	}{
		{"no answer", table, nil, true},
		{"table with its rows", table, map[string]any{"collection_group_results": rows("row-1")}, false},
		{"table with a missing row", table, map[string]any{"collection_group_results": rows("row-1", "row-2")}, true},
		{"board with its rows", board, map[string]any{"board_columns": map[string]any{}, "results:status:Active": rows("row-1")}, false},
		{"board with a missing row", board, map[string]any{"board_columns": map[string]any{}, "results:status:Active": rows("row-2")}, true},
	}
	for _, tc := range tests {
		if got := collectionQueryNeedsRepair(tc.query, tc.view, recordMap); got != tc.want {
			t.Errorf("%s: needs repair = %v, want %v", tc.name, got, tc.want)
		}
	}
}
