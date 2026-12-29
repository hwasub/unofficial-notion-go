package ingest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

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
	view       map[string]any
	options    []string
	groupReply string
	rows       map[string]string // status option by row ID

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
		independent := notionrecordmap.AsMap(reducers["board_columns"])["blockResults"] != nil
		if independent && d.groupReply == "refused" {
			http.Error(w, "refused", http.StatusBadRequest)
			return
		}
		results, blocks := map[string]any{}, map[string]any{}
		for key, reducer := range reducers {
			results[key] = d.reduce(notionrecordmap.AsMap(reducer), blocks)
		}
		if independent && d.groupReply == "complete" {
			buckets := map[string]any{}
			for id, option := range d.rows {
				buckets["status:by_option-"+option] = map[string]any{"blockIds": []string{id}}
				blocks[id] = pageBlock(id, "Row", nil)[1]
			}
			notionrecordmap.AsMap(results["board_columns"])["blockResults"] = buckets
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
		{"board with buckets only", board, map[string]any{"results:status:Active": rows("row-1")}, false},
		{"board with missing bucket rows", board, map[string]any{"results:status:Active": rows("row-2")}, true},
		{"board with unrelated bucket", board, map[string]any{"results:status:Other": rows("row-1")}, true},
		{"board with legacy flat rows", board, map[string]any{"blockIds": []any{"row-1"}}, false},
		{"missing reported bucket", board, map[string]any{"board_columns": map[string]any{"results": []any{statusGroup("Active"), statusGroup("Done")}}, "results:status:Active": rows("row-1")}, true},
		{"missing list despite flat rows", board, map[string]any{"board_columns": map[string]any{"results": []any{statusGroup("Active")}}, "collection_group_results": rows("row-1"), "results:status:Active": map[string]any{}}, true},
		{"empty row list", board, map[string]any{"board_columns": map[string]any{"results": []any{statusGroup("Active")}}, "results:status:Active": map[string]any{"blockIds": []any{}}}, false},
		{"board with its rows", board, map[string]any{"board_columns": map[string]any{}, "results:status:Active": rows("row-1")}, false},
		{"board with a missing row", board, map[string]any{"board_columns": map[string]any{}, "results:status:Active": rows("row-2")}, true},
	}
	for _, tc := range tests {
		if got := collectionQueryNeedsRepair(tc.query, tc.view, recordMap); got != tc.want {
			t.Errorf("%s: needs repair = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Notion does not add a new option to the saved groups of a view, but it does
// report it as a group. Its rows must arrive like all others, while the rows of
// a group that the author hid must not.
func TestFetchSnapshotLoadsGroupsTheViewDoesNotList(t *testing.T) {
	const (
		activeRow   = "dddddddd-dddd-dddd-dddd-dddddddddd01"
		doneRow     = "dddddddd-dddd-dddd-dddd-dddddddddd02"
		archivedRow = "dddddddd-dddd-dddd-dddd-dddddddddd03"
	)
	groupBy := map[string]any{"property": "status", "type": "status"}
	hide := func(group map[string]any) map[string]any {
		group["hidden"] = true
		return group
	}
	listed := []any{statusGroup("Active"), hide(statusGroup("Archived"))}
	tests := []struct {
		name         string
		view         map[string]any
		wantArchived bool
	}{
		{"board", databaseView("board", map[string]any{"board_columns_by": groupBy, "board_columns": listed}), false},
		{"table", databaseView("table", map[string]any{"collection_group_by": groupBy, "collection_groups": listed}), false},
		{"hidden before the property became a status", databaseView("board", map[string]any{"board_columns_by": groupBy, "board_columns": []any{
			hide(map[string]any{"property": "status", "value": map[string]any{"type": "select", "value": "Archived"}}),
		}}), false},
		{"no saved groups", databaseView("board", map[string]any{"board_columns_by": "status"}), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			database := &fakeDatabase{
				view:    tc.view,
				options: []string{"Active", "Done", "Archived"},
				rows:    map[string]string{activeRow: "Active", doneRow: "Done", archivedRow: "Archived"},
			}
			recordMap := database.fetch(t).Page.RecordMap
			for id, want := range map[string]bool{activeRow: true, doneRow: true, archivedRow: tc.wantArchived} {
				if got := recordMap.Block[id] != nil; got != want {
					t.Errorf("row %s loaded = %v, want %v", id, got, want)
				}
			}
			query := recordMap.CollectionQuery.(map[string]any)[databaseID].(map[string]any)[databaseViewID].(map[string]any)
			if want := []any{doneRow}; !reflect.DeepEqual(notionrecordmap.AsMap(query["results:status:Done"])["blockIds"], want) {
				t.Errorf("rows of the unlisted group = %#v, want %v", query["results:status:Done"], want)
			}
			if len(database.queries) != 2 {
				t.Fatalf("queries = %d, want one more for the unlisted groups", len(database.queries))
			}
			filter := notionrecordmap.AsMap(notionrecordmap.AsMap(database.queries[1]["results:status:Done"])["filter"])
			if got := notionrecordmap.AsMap(notionrecordmap.AsSlice(filter["filters"])[0])["property"]; got != "status" {
				t.Errorf("unlisted group filters property %v, want the group-by property", got)
			}
		})
	}
}

// An incomplete page must not pass for a complete one when a later attempt
// would load it, because callers replace their stored copy with it.
func TestFetchSnapshotFailsWhenDatabasesHitALimit(t *testing.T) {
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	rateLimited := &notionapi.HTTPError{StatusCode: http.StatusTooManyRequests, Message: "slow down", RetryAfterMS: 30_000}
	tests := []struct {
		name     string
		ctx      context.Context
		queryErr error
		want     *HTTPError // nil when the page is returned without the failed views
		queries  int
	}{
		{"rate limit", context.Background(), rateLimited, &HTTPError{cause: rateLimited, StatusCode: 429, Code: ErrorCodeRateLimited, Message: "slow down", RetryAfterMS: 30_000}, 1},
		// No view is queried once the time is up.
		{"timeout", expired, context.DeadlineExceeded, &HTTPError{cause: context.DeadlineExceeded, StatusCode: 504, Code: ErrorCodeFetchTimeout, Message: "Notion page fetch timed out"}, 0},
		{"cancellation", cancelled, context.Canceled, &HTTPError{cause: context.Canceled, StatusCode: 499, Code: ErrorCodeCanceled, Message: "context canceled"}, 0},
		{"broken view", context.Background(), &notionapi.HTTPError{StatusCode: http.StatusBadRequest, Message: "bad filter"}, nil, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			database := boxed(map[string]any{"id": databaseBlockID, "type": "collection_view", "collection_id": databaseID, "view_ids": []any{"view-1", "view-2"}})
			page := recordMap(pageBlock(databasePageID, "Root", []string{databaseBlockID}), [2]any{databaseBlockID, database})
			page["collection_view"] = map[string]any{
				"view-1": boxed(map[string]any{"id": "view-1", "type": "table"}),
				"view-2": boxed(map[string]any{"id": "view-2", "type": "table"}),
			}
			client := &fakePageClient{getPageRecordMap: page, collectionDataFunc: func(string, string) (map[string]any, error) { return nil, tc.queryErr }}
			snapshot, err := FetchSnapshot(tc.ctx, FetchRequest{PageID: databasePageID}, testLimits(), FetchOptions{Client: client, Now: fixedNow})
			if len(client.collectionCalls) != tc.queries {
				t.Errorf("queries = %d, want %d", len(client.collectionCalls), tc.queries)
			}
			if tc.want == nil {
				if err != nil || len(snapshot.Errors) != 2 || !snapshot.Truncated.Collections {
					t.Fatalf("snapshot = %+v, error = %v, want the page with both views reported", snapshot, err)
				}
				return
			}
			if got, _ := AsHTTPError(err); snapshot != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("snapshot returned = %v, error = %#v, want %#v", snapshot != nil, err, tc.want)
			}
		})
	}
}

// The block of a linked database may leave the collection to its views. Its
// failed queries are repaired like any other, and the files in its rows follow
// the order of the view.
func TestFetchSnapshotRepairsLinkedDatabases(t *testing.T) {
	const (
		firstRow  = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
		secondRow = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	)
	row := func(id string, color string) [2]any {
		return [2]any{id, boxed(map[string]any{"id": id, "type": "page", "format": map[string]any{"page_cover": "/images/page-cover/solid_" + color + ".png"}})}
	}
	linked := boxed(map[string]any{"id": databaseBlockID, "type": "collection_view", "view_ids": []any{databaseViewID}})
	page := recordMap(pageBlock(databasePageID, "Root", []string{databaseBlockID}), [2]any{databaseBlockID, linked})
	page["collection_view"] = map[string]any{databaseViewID: boxed(databaseView("gallery", map[string]any{
		"collection_pointer": map[string]any{"table": "collection", "id": databaseID, "spaceId": "space-id"},
	}))}
	client := &fakePageClient{getPageRecordMap: page, collectionData: map[string]any{
		"result":    map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []any{firstRow, secondRow}}}},
		"recordMap": recordMap(row(firstRow, "red"), row(secondRow, "blue")),
	}}
	snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: databasePageID}, testLimits(), FetchOptions{Client: client, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if want := []collectionCall{{CollectionID: databaseID, ViewID: databaseViewID, SpaceID: "space-id"}}; !reflect.DeepEqual(client.collectionCalls, want) {
		t.Fatalf("collection calls = %#v, want %#v", client.collectionCalls, want)
	}
	owners := []string{}
	for _, asset := range snapshot.Assets {
		owners = append(owners, asset.BlockID)
	}
	if want := []string{firstRow, secondRow}; !reflect.DeepEqual(owners, want) {
		t.Fatalf("assets belong to %v, want %v", owners, want)
	}
}

func TestRepairReplacesStaleGroupRows(t *testing.T) {
	view := databaseView("board", nil)
	view["query2"] = map[string]any{"group_by": "status"}
	rm := databaseChunk()
	rm["collection_view"] = map[string]any{databaseViewID: boxed(view)}
	queries := map[string]any{databaseViewID: map[string]any{
		"board_columns":      map[string]any{"results": []any{statusGroup("Old"), statusGroup("Added")}},
		"results:status:Old": map[string]any{"blockIds": []any{"old-row"}},
	}}
	rm["collection_query"] = map[string]any{databaseID: queries}
	answer := map[string]any{
		"board_columns":        map[string]any{"results": []any{statusGroup("Added")}},
		"results:status:Added": map[string]any{"blockIds": []any{}},
	}
	client := &fakePageClient{collectionData: map[string]any{"result": map[string]any{"reducerResults": answer}}}
	if _, err := repairCollectionQueries(context.Background(), client, rm, limitsPageID, 0, collectionReducerLimit, "", func(string, map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(queries[databaseViewID], answer) {
		t.Fatalf("stale rows after repair: %v", queries[databaseViewID])
	}
}

func TestRepairUnlistedGroupsAfterFallback(t *testing.T) {
	const first = "aaaaaaaa-0000-4000-8000-000000000001"
	const second = "aaaaaaaa-0000-4000-8000-000000000002"
	const third = "aaaaaaaa-0000-4000-8000-000000000003"
	for _, reply := range []string{"refused", "missing bucket", "complete"} {
		t.Run(reply, func(t *testing.T) {
			view := databaseView("board", map[string]any{
				"board_columns_by": map[string]any{"property": "status", "type": "status"},
				"board_columns":    []any{statusGroup("Active")},
			})
			view["space_id"] = "space"
			db := fakeDatabase{view: view, groupReply: reply, options: []string{"Active", "Next", "Done"}, rows: map[string]string{first: "Active", second: "Next", third: "Done"}}
			snapshot := db.fetch(t)
			query := snapshot.Page.RecordMap.CollectionQuery.(map[string]any)[databaseID].(map[string]any)[databaseViewID].(map[string]any)
			for key, id := range map[string]string{"results:status:Active": first, "results:status:Next": second, "results:status:Done": third} {
				if got := notionrecordmap.AsMap(query[key])["blockIds"]; !reflect.DeepEqual(got, []any{id}) || snapshot.Page.RecordMap.Block[id] == nil {
					t.Errorf("%s: got %v, want %s", key, got, id)
				}
			}
			want := []int{1, 1, 1, 3}
			if reply == "complete" {
				want = want[:1]
			}
			if len(db.queries) != len(want) {
				t.Fatalf("queries=%d want %d", len(db.queries), len(want))
			}
			for i, reducers := range db.queries {
				groups := notionrecordmap.AsMap(reducers["board_columns"])
				if (groups["blockResults"] != nil) != (i%2 == 0) || len(notionrecordmap.AsSlice(groups["groupSortPreference"])) != want[i] {
					t.Errorf("request %d: %v", i+1, reducers)
				}
			}
		})
	}
}
