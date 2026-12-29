package notion

import (
	"encoding/json"
	"strings"
	"testing"
)

const (
	databasePageID       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	databaseBlockID      = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	databaseCollectionID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	databaseTableViewID  = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	databaseListViewID   = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	databaseRowID        = "ffffffff-ffff-4fff-8fff-ffffffffffff"
)

// databaseRecordMap returns a record map with the given blocks next to a
// database named "Reading list" that has a table view, a list view, and one row.
func databaseRecordMap(blocks map[string]any) map[string]any {
	blocks[databaseRowID] = map[string]any{
		"id":         databaseRowID,
		"type":       "page",
		"properties": map[string]any{"title": [][]string{{"First book"}}},
	}
	rows := map[string]any{"collection_group_results": map[string]any{"blockIds": []string{databaseRowID}}}
	pointer := map[string]any{"collection_pointer": map[string]any{"id": databaseCollectionID, "table": "collection"}}
	return map[string]any{
		"block": blocks,
		"collection": map[string]any{databaseCollectionID: map[string]any{
			"id":     databaseCollectionID,
			"name":   []any{[]any{"Reading "}, []any{"list", []any{[]any{"b"}}}},
			"schema": map[string]any{"title": map[string]any{"name": "Name", "type": "title"}},
		}},
		"collection_view": map[string]any{
			databaseTableViewID: map[string]any{"id": databaseTableViewID, "type": "table", "name": "All books", "format": pointer},
			databaseListViewID:  map[string]any{"id": databaseListViewID, "type": "list", "name": "Short list", "format": pointer},
		},
		"collection_query": map[string]any{databaseCollectionID: map[string]any{
			databaseTableViewID: rows,
			databaseListViewID:  rows,
		}},
	}
}

func TestRenderPageRendersDatabaseRoot(t *testing.T) {
	const heading = `<h1 class="notion-page-title">Reading <strong>list</strong></h1>`
	for _, tc := range []struct {
		name string
		root map[string]any
		want []string
	}{
		{
			name: "full page with one view",
			root: map[string]any{"type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
			want: []string{`<section class="notion-collection notion-collection--table notion-collection--view-page">`},
		},
		{
			name: "full page with several views and a leftover block title",
			root: map[string]any{
				"type":       "collection_view_page",
				"properties": map[string]any{"title": [][]string{{"Leftover"}}},
				"format":     map[string]any{"collection_pointer": map[string]any{"id": databaseCollectionID}},
				"view_ids":   []string{databaseTableViewID, databaseListViewID},
			},
			want: []string{`<span class="notion-tab-button__label">All books</span>`, `<span class="notion-tab-button__label">Short list</span>`},
		},
		{
			name: "inline database opened as a page",
			root: map[string]any{"type": "collection_view", "collection_id": databaseCollectionID, "view_ids": []string{databaseListViewID}},
			want: []string{`<article class="notion-collection-list__item">`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.root["id"] = databaseBlockID
			raw := marshalRecordMapObject(t, databaseRecordMap(map[string]any{databaseBlockID: tc.root}))
			html, err := RenderPage(RenderInput{RecordMap: raw, PageID: databaseBlockID})
			if err != nil {
				t.Fatal(err)
			}
			assertContains(t, html, heading)
			assertContains(t, html, "First book")
			for _, want := range tc.want {
				assertContains(t, html, want)
			}
			if got := strings.Count(html, "Reading "); got != 1 {
				t.Fatalf("database name rendered %d times: %s", got, html)
			}
			assertNotContains(t, html, "Leftover")
			assertNotContains(t, html, "notion-collection__head")
		})
	}
}

func TestRenderPageDatabaseRootWithoutLoadedViews(t *testing.T) {
	raw := marshalRecordMapObject(t, databaseRecordMap(map[string]any{
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID},
	}))
	html, err := RenderPage(RenderInput{RecordMap: raw, PageID: databaseBlockID})
	if err != nil {
		t.Fatal(err)
	}
	want := `<div class="notion-body"><h1 class="notion-page-title">Reading <strong>list</strong></h1><div class="notion-collection-placeholder">Database view</div></div>`
	if html != want {
		t.Fatalf("rendered %s, want %s", html, want)
	}
}

func TestRenderPageHidesNestedDatabaseName(t *testing.T) {
	for _, viewIDs := range [][]string{{databaseTableViewID}, {databaseTableViewID, databaseListViewID}, nil} {
		raw := marshalRecordMapObject(t, databaseRecordMap(map[string]any{
			databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}},
			databaseBlockID: map[string]any{
				"id": databaseBlockID, "type": "collection_view", "collection_id": databaseCollectionID, "view_ids": viewIDs,
				"format": map[string]any{"hide_inline_collection_name": true},
			},
		}))
		html, err := RenderPage(RenderInput{RecordMap: raw, PageID: databasePageID})
		if err != nil {
			t.Fatal(err)
		}
		assertNotContains(t, html, "Reading ")
		if len(viewIDs) > 0 {
			assertContains(t, html, "First book")
		}
	}
}

func TestRenderPageNamesLinkedDatabases(t *testing.T) {
	const aliasID = "11111111-1111-4111-8111-111111111111"
	const textID = "22222222-2222-4222-8222-222222222222"
	raw := marshalRecordMapObject(t, databaseRecordMap(map[string]any{
		databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{aliasID, textID}},
		aliasID:        map[string]any{"id": aliasID, "type": "alias", "format": map[string]any{"alias_pointer": map[string]any{"id": databaseBlockID, "table": "block"}}},
		textID: map[string]any{"id": textID, "type": "text", "properties": map[string]any{
			"title": []any{[]any{"See "}, []any{"‣", []any{[]any{"p", databaseBlockID}}}},
		}},
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
	}))
	html, err := RenderPage(RenderInput{RecordMap: raw, PageID: databasePageID, ResourceSlug: "doc", PagePaths: map[string]string{databaseBlockID: databaseBlockID}})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, html, `<p class="notion-subpage"><a href="/doc/`+databaseBlockID+`">Reading <strong>list</strong></a></p>`)
	assertContains(t, html, `<a class="notion-mention notion-mention--page" href="/doc/`+databaseBlockID+`">Reading list</a>`)

	links, err := DirectSubpageLinks(raw, databasePageID)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].PageID != databaseBlockID || links[0].Title != "Reading list" {
		t.Fatalf("subpage links = %+v", links)
	}
}

func TestRenderPageFindsCollectionOfLinkedDatabaseInItsViews(t *testing.T) {
	raw := marshalRecordMapObject(t, databaseRecordMap(map[string]any{
		databasePageID:  map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}},
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view", "view_ids": []string{databaseTableViewID, databaseListViewID}},
	}))
	html, err := RenderPage(RenderInput{RecordMap: raw, PageID: databasePageID})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, html, `<div class="notion-collection__head"><strong>Reading <strong>list</strong></strong></div>`)
	if got := strings.Count(html, "First book"); got != 2 {
		t.Fatalf("row rendered %d times, want once per view: %s", got, html)
	}
	assertNotContains(t, html, "notion-collection-placeholder")
}

func TestRenderPageHeadsTitleColumnWithItsName(t *testing.T) {
	for schemaName, want := range map[string]string{"작업 이름": "작업 이름", "": "Name"} {
		recordMap := databaseRecordMap(map[string]any{
			databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
		})
		recordMap["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["schema"] = map[string]any{
			"title": map[string]any{"name": schemaName, "type": "title"},
		}
		recordMap["collection_view"].(map[string]any)[databaseTableViewID].(map[string]any)["query2"] = map[string]any{
			"aggregations": []any{map[string]any{"property": "title", "aggregator": "count"}},
		}
		recordMap["collection_query"].(map[string]any)[databaseCollectionID].(map[string]any)[databaseTableViewID] = map[string]any{
			"collection_group_results": map[string]any{
				"blockIds":           []string{databaseRowID},
				"aggregationResults": []any{map[string]any{"type": "number", "value": 1}},
			},
		}
		html, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, recordMap), PageID: databaseBlockID})
		if err != nil {
			t.Fatal(err)
		}
		assertContains(t, html, `<span class="notion-property-head__label">`+want+`</span>`)
		assertContains(t, html, `<strong>`+want+` Count</strong> 1`)
	}
}

func TestDeniedDatabaseDoesNotShowCachedRows(t *testing.T) {
	for _, which := range []string{"collection", "collection_view"} {
		rm := databaseRecordMap(map[string]any{databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}}})
		for _, record := range rm[which].(map[string]any) {
			record.(map[string]any)["role"] = "none"
		}
		got := renderFinding(t, rm, databaseBlockID)
		assertNotContains(t, got, "First book")
		assertNotContains(t, got, "No rows")
		assertContains(t, got, "not public")
	}
}
func TestRootNeedsType(t *testing.T) {
	_, err := RenderPage(RenderInput{PageID: "root", RecordMap: []byte(`{"block":{"root":{"value":{"type":"page"}}}}`)})
	if err == nil || !strings.Contains(err.Error(), "has no type") {
		t.Error(err)
	}
}

func TestDeniedBlockWithContentIsNotRendered(t *testing.T) {
	rm := findingText([]any{"Private body"})
	rm["block"].(map[string]any)[findingTextID].(map[string]any)["role"] = "none"
	assertNotContains(t, renderFinding(t, rm, databasePageID), "Private body")
}

func TestDeniedSupportingRecords(t *testing.T) {
	raw := []byte(`{"block":{"root":{"type":"page"}},"notion_user":{"user":{"id":"user","name":"private","role":"none"}},"automation":{"button":{"role":"none","action_ids":["action"]}},"automation_action":{"action":{"role":"none","type":"open_page"}}}`)
	rm, err := parseRecordMap(raw, DefaultMaxRecordMapBytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(rm.NotionUser)+len(rm.Automation)+len(rm.AutomationAction) != 0 {
		t.Fatal("denied records available to renderer")
	}
}

func TestNonObjectSchemaDoesNotDropPage(t *testing.T) {
	rm := databaseRecordMap(map[string]any{
		databasePageID:  map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID, findingTextID}},
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
		findingTextID:   map[string]any{"id": findingTextID, "type": "text", "properties": map[string]any{"title": [][]string{{"After the database"}}}},
	})
	database := rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)
	database["schema"] = map[string]any{}
	want := renderFinding(t, rm, databasePageID)
	assertContains(t, want, "After the database")
	for _, bad := range []any{nil, []any{}, []any{"field"}, false, 42, "invalid"} {
		database["schema"] = bad
		got, err := RenderPage(RenderInput{PageID: databasePageID, RecordMap: marshalRecordMapObject(t, rm)})
		if err != nil || got != want {
			t.Errorf("schema %#v: %v, differs from empty schema=%t", bad, err, got != want)
		}
	}
}

func TestMalformedRoleClosesOnlyItsCollection(t *testing.T) {
	for _, role := range []any{true, 5, json.Number("1e400"), []any{}, map[string]any{}, nil} {
		rm := databaseRecordMap(map[string]any{
			databasePageID:  map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID, findingTextID}},
			databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
			findingTextID:   map[string]any{"id": findingTextID, "type": "text", "properties": map[string]any{"title": [][]string{{"Public neighbor"}}}},
		})
		rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["role"] = role
		got, err := RenderPage(RenderInput{PageID: databasePageID, RecordMap: marshalRecordMapObject(t, rm)})
		if err != nil || !strings.Contains(got, "Public neighbor") || !strings.Contains(got, "not public") || strings.Contains(got, "First book") {
			t.Errorf("role %#v: %v, neighbor shown=%t", role, err, strings.Contains(got, "Public neighbor"))
		}
	}
}

func TestInvalidCollectionMetadataKeepsRows(t *testing.T) {
	rm := databaseRecordMap(map[string]any{
		databasePageID:  map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}},
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
	})
	coll := rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)
	for field, value := range map[string]any{
		"icon":   json.Number("1e400"),
		"format": []any{nil, map[string]any{"property": json.Number("1e400")}},
	} {
		coll[field] = value
		got, err := RenderPage(RenderInput{PageID: databasePageID, RecordMap: marshalRecordMapObject(t, rm)})
		if err != nil || !strings.Contains(got, "First book") {
			t.Errorf("damaged %s lost a row: %v", field, err)
		}
		delete(coll, field)
	}
}
