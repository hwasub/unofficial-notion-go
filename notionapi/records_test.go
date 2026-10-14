package notionapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

type recordSyncRequest struct {
	Table string
	IDs   []string
}

// recordServer is a fake Notion API. blocks answers the flat block requests of
// GetBlocks; records answers pointer requests by table; query answers
// queryCollection.
type recordServer struct {
	t       *testing.T
	root    map[string]any
	blocks  map[string]map[string]any
	records map[string]map[string]map[string]any
	query   map[string]any
	failFor string

	mu          sync.Mutex
	syncs       []recordSyncRequest
	queryBodies []map[string]any
}

func (s *recordServer) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/loadPageChunk":
		_ = json.NewEncoder(w).Encode(map[string]any{"recordMap": s.root})
	case "/syncRecordValuesMain":
		var body struct {
			Requests []map[string]any `json:"requests"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.t.Error(err)
		}
		request := recordSyncRequest{}
		out := map[string]any{}
		for _, item := range body.Requests {
			table, id := notionrecordmap.StringValue(item["table"]), notionrecordmap.StringValue(item["id"])
			if pointer := notionrecordmap.AsMap(item["pointer"]); pointer != nil {
				table, id = notionrecordmap.StringValue(pointer["table"]), notionrecordmap.StringValue(pointer["id"])
			}
			request.Table = table
			request.IDs = append(request.IDs, id)
			source := s.blocks
			if pointer := notionrecordmap.AsMap(item["pointer"]); pointer != nil {
				source = s.records[table]
			}
			if value, ok := source[id]; ok {
				byTable := notionrecordmap.AsMap(out[table])
				if byTable == nil {
					byTable = map[string]any{}
					out[table] = byTable
				}
				byTable[id] = map[string]any{"value": map[string]any{"value": value, "role": "reader"}}
			}
		}
		s.mu.Lock()
		s.syncs = append(s.syncs, request)
		s.mu.Unlock()
		if request.Table == s.failFor {
			http.Error(w, `{"message":"upstream failure"}`, http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"recordMap": out})
	case "/queryCollection":
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.t.Error(err)
		}
		s.mu.Lock()
		s.queryBodies = append(s.queryBodies, body)
		s.mu.Unlock()
		query := s.query
		if query == nil {
			query = map[string]any{"recordMap": map[string]any{"block": map[string]any{}}, "result": map[string]any{"reducerResults": map[string]any{}}}
		}
		_ = json.NewEncoder(w).Encode(query)
	default:
		http.NotFound(w, r)
	}
}

func (s *recordServer) pointerSyncs(table string) []recordSyncRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []recordSyncRequest{}
	for _, request := range s.syncs {
		if request.Table == table {
			out = append(out, request)
		}
	}
	return out
}

func boxed(value map[string]any) map[string]any {
	return map[string]any{"value": value}
}

func TestGetPageSyncsCollectionRecordsForLateLoadedDatabase(t *testing.T) {
	const (
		rootID       = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		toggleID     = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		databaseID   = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		collectionID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		viewID       = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	)
	server := &recordServer{
		t: t,
		root: map[string]any{"block": map[string]any{
			rootID: boxed(map[string]any{"id": rootID, "type": "page", "content": []any{toggleID}}),
		}},
		blocks: map[string]map[string]any{
			toggleID:   {"id": toggleID, "type": "toggle", "content": []any{databaseID}},
			databaseID: {"id": databaseID, "type": "collection_view", "view_ids": []any{viewID}},
		},
		records: map[string]map[string]map[string]any{
			"collection_view": {viewID: {
				"id": viewID, "type": "board",
				"format": map[string]any{"collection_pointer": map[string]any{"id": collectionID, "table": "collection"}, "board_columns_by": "status"},
			}},
			"collection": {collectionID: {"id": collectionID, "name": []any{[]any{"Tasks"}}}},
		},
	}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	defer httpServer.Close()

	recordMap, err := New(WithAPIBaseURL(httpServer.URL)).GetPage(context.Background(), rootID, PageOptions{FetchMissingBlocks: true, FetchCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	if view := notionrecordmap.GetBlockValue(notionrecordmap.AsMap(recordMap["collection_view"])[viewID]); notionrecordmap.StringValue(view["type"]) != "board" {
		t.Fatalf("collection_view = %#v, want the late database's board view", recordMap["collection_view"])
	}
	if collection := notionrecordmap.GetBlockValue(notionrecordmap.AsMap(recordMap["collection"])[collectionID]); collection == nil {
		t.Fatalf("collection = %#v, want the linked collection resolved through its view", recordMap["collection"])
	}
	if got := server.pointerSyncs("collection_view"); len(got) != 1 || !reflect.DeepEqual(got[0].IDs, []string{viewID}) {
		t.Fatalf("collection_view syncs = %#v", got)
	}
	if len(server.queryBodies) != 1 {
		t.Fatalf("queryCollection calls = %d, want 1", len(server.queryBodies))
	}
	reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(server.queryBodies[0]["loader"])["reducers"])
	if _, ok := reducers["board_columns"]; !ok {
		t.Fatalf("query reducers = %#v, want the view's board reducer", reducers)
	}
	if got := notionrecordmap.StringValue(notionrecordmap.AsMap(server.queryBodies[0]["collection"])["id"]); got != collectionID {
		t.Fatalf("queried collection = %q, want %q", got, collectionID)
	}
}

func TestGetPageSkipsCollectionRecordSyncWhenRecordsArePresent(t *testing.T) {
	const (
		rootID       = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		databaseID   = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		collectionID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		viewID       = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	)
	server := &recordServer{t: t, root: map[string]any{
		"block": map[string]any{
			rootID:     boxed(map[string]any{"id": rootID, "type": "page", "content": []any{databaseID}}),
			databaseID: boxed(map[string]any{"id": databaseID, "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}}),
		},
		"collection":      map[string]any{collectionID: boxed(map[string]any{"id": collectionID})},
		"collection_view": map[string]any{viewID: boxed(map[string]any{"id": viewID, "type": "table"})},
	}}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	defer httpServer.Close()

	if _, err := New(WithAPIBaseURL(httpServer.URL)).GetPage(context.Background(), rootID, PageOptions{FetchMissingBlocks: true, FetchCollections: true}); err != nil {
		t.Fatal(err)
	}
	if len(server.syncs) != 0 {
		t.Fatalf("syncRecordValuesMain calls = %#v, want none", server.syncs)
	}
}

func TestGetPageSyncsReferencedUsers(t *testing.T) {
	const (
		rootID   = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		textID   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		mention  = "11111111-1111-1111-1111-111111111111"
		person   = "22222222-2222-2222-2222-222222222222"
		existing = "33333333-3333-3333-3333-333333333333"
	)
	server := &recordServer{
		t: t,
		root: map[string]any{
			"block": map[string]any{
				rootID: boxed(map[string]any{"id": rootID, "type": "page", "content": []any{textID}}),
				textID: boxed(map[string]any{"id": textID, "type": "text", "properties": map[string]any{
					"title":  []any{[]any{"Ask "}, []any{"‣", []any{[]any{"u", mention}}}, []any{"‣", []any{[]any{"u", existing}}}},
					"people": []any{[]any{"‣", []any{[]any{"u", person}}}},
				}}),
			},
			"notion_user": map[string]any{existing: boxed(map[string]any{"id": existing, "name": "Known"})},
		},
		records: map[string]map[string]map[string]any{"notion_user": {
			mention: {"id": mention, "name": "Mina", "email": "mina@example.com"},
			person:  {"id": person, "name": "Pat", "email": "pat@example.com"},
		}},
	}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	defer httpServer.Close()

	recordMap, err := New(WithAPIBaseURL(httpServer.URL)).GetPage(context.Background(), rootID, PageOptions{FetchMissingBlocks: true})
	if err != nil {
		t.Fatal(err)
	}
	syncs := server.pointerSyncs("notion_user")
	if len(syncs) != 1 {
		t.Fatalf("notion_user syncs = %#v, want one batched request", syncs)
	}
	got := append([]string(nil), syncs[0].IDs...)
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{mention, person}) {
		t.Fatalf("requested users = %#v, want only the missing referenced users", got)
	}
	users := notionrecordmap.AsMap(recordMap["notion_user"])
	for id, name := range map[string]string{mention: "Mina", person: "Pat", existing: "Known"} {
		if got := notionrecordmap.StringValue(notionrecordmap.GetBlockValue(users[id])["name"]); got != name {
			t.Fatalf("user %s name = %q, want %q", id, got, name)
		}
	}
}

func TestGetPageLoadsPageContentCoverBlocks(t *testing.T) {
	const (
		rootID       = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		databaseID   = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		collectionID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		viewID       = "dddddddd-dddd-dddd-dddd-dddddddddddd"
		shortRowID   = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeee01"
		longRowID    = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeee02"
		imageRowID   = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeee03"
		hugeRowID    = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeee04"
	)
	child := func(row int, index int) string {
		return fmt.Sprintf("ffffffff-ffff-ffff-ff%02d-%012d", row, index)
	}
	queryBlocks := map[string]any{}
	addRow := func(rowID string, row int, total int, loaded int, imageAt int) []string {
		content := []any{}
		unloaded := []string{}
		for i := 0; i < total; i++ {
			id := child(row, i)
			content = append(content, id)
			blockType := "text"
			if i == imageAt {
				blockType = "image"
			}
			if i < loaded {
				queryBlocks[id] = boxed(map[string]any{"id": id, "type": blockType})
			} else {
				unloaded = append(unloaded, id)
			}
		}
		queryBlocks[rowID] = boxed(map[string]any{"id": rowID, "type": "page", "content": content})
		return unloaded
	}
	addRow(shortRowID, 1, 3, 3, -1)
	longMissing := addRow(longRowID, 2, 12, 8, 9)
	addRow(imageRowID, 3, 12, 8, 2)
	hugeMissing := addRow(hugeRowID, 4, 60, 8, -1)

	blocks := map[string]map[string]any{}
	for _, id := range append(append([]string{}, longMissing...), hugeMissing...) {
		blockType := "text"
		if id == child(2, 9) {
			blockType = "image"
		}
		blocks[id] = map[string]any{"id": id, "type": blockType}
	}
	server := &recordServer{
		t: t,
		root: map[string]any{
			"block": map[string]any{
				rootID:     boxed(map[string]any{"id": rootID, "type": "page", "content": []any{databaseID}}),
				databaseID: boxed(map[string]any{"id": databaseID, "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}}),
			},
			"collection": map[string]any{collectionID: boxed(map[string]any{"id": collectionID})},
			"collection_view": map[string]any{viewID: boxed(map[string]any{
				"id": viewID, "type": "gallery",
				"format": map[string]any{"gallery_cover": map[string]any{"type": "page_content"}},
			})},
		},
		records: map[string]map[string]map[string]any{"block": blocks},
		query: map[string]any{
			"recordMap": map[string]any{"block": queryBlocks},
			"result": map[string]any{"reducerResults": map[string]any{
				"collection_group_results": map[string]any{"type": "results", "blockIds": []any{shortRowID, longRowID, imageRowID, hugeRowID}},
			}},
		},
	}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	defer httpServer.Close()

	recordMap, err := New(WithAPIBaseURL(httpServer.URL)).GetPage(context.Background(), rootID, PageOptions{FetchCollections: true})
	if err != nil {
		t.Fatal(err)
	}
	syncs := server.pointerSyncs("block")
	if len(syncs) != 1 {
		t.Fatalf("block syncs = %#v, want one batched request", syncs)
	}
	want := append(append([]string{}, longMissing...), hugeMissing[:pageContentCoverBlocksPerRow-8]...)
	if !reflect.DeepEqual(syncs[0].IDs, want) {
		t.Fatalf("requested cover blocks = %#v, want the long row's unloaded blocks and the huge row's blocks up to position %d", syncs[0].IDs, pageContentCoverBlocksPerRow)
	}
	client := New(WithAPIBaseURL(httpServer.URL))
	if err := client.LoadReferencedRecords(context.Background(), recordMap, PageOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := len(server.pointerSyncs("block")); got != 1 {
		t.Fatalf("block syncs after a repeated load = %d, want 1: the searched positions are already loaded", got)
	}
	if image := notionrecordmap.GetBlockValue(notionrecordmap.AsMap(recordMap["block"])[child(2, 9)]); notionrecordmap.StringValue(image["type"]) != "image" {
		t.Fatalf("cover image block was not merged: %#v", image)
	}
}

func TestGetPageCapsPageContentCoverBlocksByMaxBlocks(t *testing.T) {
	const (
		rootID       = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		databaseID   = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		collectionID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		viewID       = "dddddddd-dddd-dddd-dddd-dddddddddddd"
		rowID        = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeee01"
	)
	content := []any{}
	blocks := map[string]map[string]any{}
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("ffffffff-ffff-ffff-ffff-%012d", i)
		content = append(content, id)
		blocks[id] = map[string]any{"id": id, "type": "text"}
	}
	server := &recordServer{
		t: t,
		root: map[string]any{
			"block": map[string]any{
				rootID:     boxed(map[string]any{"id": rootID, "type": "page", "content": []any{databaseID}}),
				databaseID: boxed(map[string]any{"id": databaseID, "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}}),
			},
			"collection":      map[string]any{collectionID: boxed(map[string]any{"id": collectionID})},
			"collection_view": map[string]any{viewID: boxed(map[string]any{"id": viewID, "type": "board", "format": map[string]any{"board_cover": map[string]any{"type": "page_content_first"}}})},
		},
		records: map[string]map[string]map[string]any{"block": blocks},
		query: map[string]any{
			"recordMap": map[string]any{"block": map[string]any{rowID: boxed(map[string]any{"id": rowID, "type": "page", "content": content})}},
			"result": map[string]any{"reducerResults": map[string]any{
				"results:status:Todo": map[string]any{"type": "results", "blockIds": []any{rowID}},
			}},
		},
	}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	defer httpServer.Close()

	recordMap, err := New(WithAPIBaseURL(httpServer.URL)).GetPage(context.Background(), rootID, PageOptions{FetchCollections: true, MaxBlocks: 15})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(notionrecordmap.AsMap(recordMap["block"])); got != 6 {
		t.Fatalf("block count = %d, want 3 page blocks plus a quarter of the 12 left by MaxBlocks", got)
	}
	if syncs := server.pointerSyncs("block"); len(syncs) != 1 || len(syncs[0].IDs) != 3 {
		t.Fatalf("block syncs = %#v, want one request for 3 cover blocks", syncs)
	}
}

func TestGetPageReferencedRecordErrorsFollowThrowOnCollectionErrors(t *testing.T) {
	const (
		rootID   = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		textID   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		personID = "11111111-1111-1111-1111-111111111111"
	)
	newServer := func() *recordServer {
		return &recordServer{t: t, failFor: "notion_user", root: map[string]any{"block": map[string]any{
			rootID: boxed(map[string]any{"id": rootID, "type": "page", "content": []any{textID}}),
			textID: boxed(map[string]any{"id": textID, "type": "text", "properties": map[string]any{
				"title": []any{[]any{"‣", []any{[]any{"u", personID}}}},
			}}),
		}}}
	}

	lenient := httptest.NewServer(http.HandlerFunc(newServer().handler))
	defer lenient.Close()
	recordMap, err := New(WithAPIBaseURL(lenient.URL)).GetPage(context.Background(), rootID, PageOptions{FetchMissingBlocks: true})
	if err != nil {
		t.Fatalf("lenient GetPage error = %v, want the page without the user", err)
	}
	if users := notionrecordmap.AsMap(recordMap["notion_user"]); len(users) != 0 {
		t.Fatalf("users = %#v, want none after a failed sync", users)
	}

	strict := httptest.NewServer(http.HandlerFunc(newServer().handler))
	defer strict.Close()
	if _, err := New(WithAPIBaseURL(strict.URL)).GetPage(context.Background(), rootID, PageOptions{FetchMissingBlocks: true, ThrowOnCollectionErrors: true}); err == nil {
		t.Fatal("strict GetPage error = nil, want the user sync failure")
	}
}

func TestRecordKeyIndexResolvesEveryIDForm(t *testing.T) {
	const (
		dashed  = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		compact = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		aliased = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	)
	records := map[string]any{
		dashed:  boxed(map[string]any{"id": dashed}),
		compact: boxed(map[string]any{"id": compact}),
		"alias": boxed(map[string]any{"id": aliased}),
	}
	index := newRecordKeyIndex(records)
	for id, want := range map[string]string{
		dashed:                                 dashed,
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa":     dashed,
		"bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb": compact,
		aliased:                                "alias",
		"dddddddd-dddd-dddd-dddd-dddddddddddd": "",
		"":                                     "",
	} {
		if got := index.key(id); got != want {
			t.Errorf("key(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestLoadReferencedRecordsCoversRowsAddedAfterGetPage(t *testing.T) {
	const (
		rowID  = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeee01"
		userID = "11111111-1111-1111-1111-111111111111"
	)
	server := &recordServer{t: t, records: map[string]map[string]map[string]any{
		"notion_user": {userID: {"id": userID, "name": "Owner"}},
	}}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	defer httpServer.Close()
	client := New(WithAPIBaseURL(httpServer.URL))

	recordMap := map[string]any{"block": map[string]any{
		rowID: boxed(map[string]any{"id": rowID, "type": "page", "properties": map[string]any{
			"owner": []any{[]any{"‣", []any{[]any{"u", userID}}}},
		}}),
	}}
	if err := client.LoadReferencedRecords(context.Background(), recordMap, PageOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := notionrecordmap.StringValue(notionrecordmap.GetBlockValue(notionrecordmap.AsMap(recordMap["notion_user"])[userID])["name"]); got != "Owner" {
		t.Fatalf("user name = %q, want Owner", got)
	}
	if err := client.LoadReferencedRecords(context.Background(), recordMap, PageOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(server.syncs) != 1 {
		t.Fatalf("syncRecordValuesMain calls = %d, want 1 (the second call has nothing missing)", len(server.syncs))
	}
}

func TestGetPageCapsCoverBlocksPerCall(t *testing.T) {
	const (
		rootID       = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		databaseID   = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		collectionID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		viewID       = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	)
	queryBlocks := map[string]any{}
	rows := []any{}
	for r := 0; r < 20; r++ {
		rowID := fmt.Sprintf("eeeeeeee-eeee-eeee-eeee-%012d", r)
		rows = append(rows, rowID)
		content := []any{}
		for i := 0; i < pageContentCoverBlocksPerRow; i++ {
			content = append(content, fmt.Sprintf("ffffffff-ffff-ffff-%04d-%012d", r, i))
		}
		queryBlocks[rowID] = boxed(map[string]any{"id": rowID, "type": "page", "content": content})
	}
	server := &recordServer{
		t: t,
		root: map[string]any{
			"block": map[string]any{
				rootID:     boxed(map[string]any{"id": rootID, "type": "page", "content": []any{databaseID}}),
				databaseID: boxed(map[string]any{"id": databaseID, "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}}),
			},
			"collection":      map[string]any{collectionID: boxed(map[string]any{"id": collectionID})},
			"collection_view": map[string]any{viewID: boxed(map[string]any{"id": viewID, "type": "gallery", "format": map[string]any{"gallery_cover": map[string]any{"type": "page_content"}}})},
		},
		query: map[string]any{
			"recordMap": map[string]any{"block": queryBlocks},
			"result":    map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": rows}}},
		},
	}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	defer httpServer.Close()

	if _, err := New(WithAPIBaseURL(httpServer.URL)).GetPage(context.Background(), rootID, PageOptions{FetchCollections: true}); err != nil {
		t.Fatal(err)
	}
	requested := 0
	for _, request := range server.pointerSyncs("block") {
		requested += len(request.IDs)
	}
	if requested != pageContentCoverMaxBlocks {
		t.Fatalf("requested cover blocks = %d, want the per-call cap %d of %d candidates", requested, pageContentCoverMaxBlocks, 20*pageContentCoverBlocksPerRow)
	}
}

func TestGetPageKeepsThePageWhenOptionalRecordsFail(t *testing.T) {
	const (
		rootID   = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		textID   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		personID = "11111111-1111-1111-1111-111111111111"
	)
	server := &recordServer{t: t, failFor: "notion_user", root: map[string]any{"block": map[string]any{
		rootID: boxed(map[string]any{"id": rootID, "type": "page", "content": []any{textID}}),
		textID: boxed(map[string]any{"id": textID, "type": "text", "properties": map[string]any{
			"title": []any{[]any{"‣", []any{[]any{"u", personID}}}},
		}}),
	}}}
	httpServer := httptest.NewServer(http.HandlerFunc(server.handler))
	defer httpServer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	client := New(WithAPIBaseURL(httpServer.URL))
	recordMap, err := client.GetPage(ctx, rootID, PageOptions{FetchMissingBlocks: true})
	cancel()
	if err != nil || recordMap == nil {
		t.Fatalf("GetPage = %v, want the page without the user", err)
	}
	if err := client.LoadReferencedRecords(ctx, recordMap, PageOptions{}); err != nil {
		t.Fatalf("LoadReferencedRecords after cancel = %v, want nil: user records are optional", err)
	}
}
