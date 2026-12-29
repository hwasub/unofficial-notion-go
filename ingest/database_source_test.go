package ingest

import (
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notion"
)

func TestCollectionUsesEachViewsSource(t *testing.T) {
	const (
		secondDB   = "00000001-1111-4111-8111-111111111111"
		secondView = "00000002-1111-4111-8111-111111111111"
		firstRow   = "00000003-1111-4111-8111-111111111111"
		secondRow  = "00000004-1111-4111-8111-111111111111"
		file       = "attachment:" + secondRow + ":report.pdf"
	)
	api := newFakeNotion(t)
	rm := databaseChunk()
	root := notionrecordmap.GetBlockValue(notionrecordmap.AsMap(rm["block"])[limitsPageID])
	root["view_ids"] = []any{databaseViewID, secondView}
	rm["collection_view"] = map[string]any{
		databaseViewID: boxed(databaseView("table", nil)),
		secondView:     boxed(map[string]any{"id": secondView, "type": "table", "format": map[string]any{"collection_pointer": map[string]any{"id": secondDB, "spaceId": "second"}}}),
	}
	rm["collection"] = map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "schema": map[string]any{"title": map[string]any{"name": "First column", "type": "title"}}})}
	api.page(notionrecordmap.AsMap(rm["block"]), rm)
	var calls atomic.Int32
	api.handlers["queryCollection"] = func(body map[string]any) any {
		vid := notionrecordmap.AsMap(body["collectionView"])["id"]
		cid, row := databaseID, firstRow
		if vid == secondView {
			cid, row = secondDB, secondRow
		}
		if got := notionrecordmap.AsMap(body["source"])["id"]; got != cid {
			t.Errorf("view %v queried %v, want %s", vid, got, cid)
		}
		if vid == secondView && calls.Add(1) == 1 {
			return map[string]any{}
		}
		return map[string]any{"result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []string{row}}}}}
	}
	api.handlers["syncRecordValuesMain"] = func(body map[string]any) any {
		records := map[string]any{}
		for _, req := range notionrecordmap.AsSlice(body["requests"]) {
			ptr := notionrecordmap.AsMap(notionrecordmap.AsMap(req)["pointer"])
			id := notionrecordmap.IDValue(ptr["id"])
			switch id {
			case secondDB:
				records["collection"] = map[string]any{secondDB: boxed(map[string]any{"id": id, "schema": map[string]any{"title": map[string]any{"type": "title", "name": "Second column"}, "file": map[string]any{"type": "file", "name": "File"}}})}
			case firstRow, secondRow:
				fields := map[string]any{"title": [][]string{{"First row"}}}
				if id == secondRow {
					fields["title"] = [][]string{{"Second row"}}
					fields["file"] = []any{[]any{"report.pdf", []any{[]any{"a", file}}}}
				}
				notionrecordmap.EnsureMap(records, "block")[id] = boxedBlock(id, "page", map[string]any{"properties": fields})
			}
		}
		return map[string]any{"recordMap": records}
	}
	var signed []string
	api.handlers["getSignedFileUrls"] = func(body map[string]any) any {
		for _, raw := range notionrecordmap.AsSlice(body["urls"]) {
			signed = append(signed, notionrecordmap.StringValue(notionrecordmap.AsMap(raw)["url"]))
		}
		return map[string]any{"signedUrls": []string{"https://example.org/report.pdf"}}
	}
	snap, err := api.fetch(testLimits())
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || snap.Truncated.Collections || len(snap.Errors) != 0 {
		t.Errorf("second view queries %d, errors %v", calls.Load(), snap.Errors)
	}
	if ids := CollectionQueryBlockIDs(snap.Page.RecordMap, limitsPageID); !slices.Equal(ids, []string{firstRow, secondRow}) {
		t.Errorf("rows %v", ids)
	}
	if !slices.Equal(signed, []string{file}) || len(snap.Assets) != 1 || snap.Assets[0].Source != file {
		t.Errorf("signed %v assets %v", signed, snap.Assets)
	}
	rs, err := snap.RenderSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	html, err := notion.RenderPage(notion.InputForSnapshot(rs))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"First column", "Second column", "First row", "Second row", "report.pdf"} {
		if !strings.Contains(html, s) {
			t.Errorf("missing %q", s)
		}
	}
}

func TestIndependentTabWithDeniedPrimarySource(t *testing.T) {
	const source = "11111111-abcd-4000-8000-000000000001"
	const tab = "11111111-abcd-4000-8000-000000000002"
	const row = "11111111-abcd-4000-8000-000000000003"
	const file = "attachment:" + row + ":public.jpg"
	rm := databaseChunk()
	root := notionrecordmap.GetBlockValue(notionrecordmap.AsMap(rm["block"])[limitsPageID])
	root["view_ids"] = []any{databaseViewID, tab}
	rm["collection"] = map[string]any{
		databaseID: map[string]any{"role": "none", "value": map[string]any{"id": databaseID, "name": [][]string{{"Secret database"}}}},
		source:     boxed(map[string]any{"id": source, "schema": map[string]any{"title": map[string]any{"type": "title"}}}),
	}
	rm["collection_view"] = map[string]any{
		databaseViewID: boxed(map[string]any{"id": databaseViewID, "type": "gallery", "name": "Secret tab"}),
	}
	hidden := map[string]any{"collection_group_results": map[string]any{"blockIds": []any{"Secret row"}}}
	rm["collection_query"] = map[string]any{databaseID: map[string]any{databaseViewID: hidden}}
	api := newFakeNotion(t)
	api.page(notionrecordmap.AsMap(rm["block"]), rm)
	api.handlers["syncRecordValuesMain"] = func(body map[string]any) any {
		for _, req := range notionrecordmap.AsSlice(body["requests"]) {
			if notionrecordmap.AsMap(notionrecordmap.AsMap(req)["pointer"])["id"] != tab {
				t.Errorf("unexpected lookup %v", req)
			}
		}
		view := boxed(map[string]any{"id": tab, "type": "gallery", "name": "Public tab", "format": map[string]any{"collection_pointer": map[string]any{"id": source}}})
		return map[string]any{"recordMap": map[string]any{"collection_view": map[string]any{tab: view}}}
	}
	var queries atomic.Int32
	api.handlers["queryCollection"] = func(body map[string]any) any {
		if notionrecordmap.AsMap(body["source"])["id"] != source || notionrecordmap.AsMap(body["collectionView"])["id"] != tab {
			t.Error("queried the denied tab")
		}
		if queries.Add(1) == 1 {
			return map[string]any{}
		}
		card := boxedBlock(row, "page", map[string]any{
			"parent_table": "collection", "parent_id": source,
			"properties": map[string]any{"title": [][]string{{"Public row"}}},
			"format":     map[string]any{"page_cover": file},
		})
		return map[string]any{
			"result":    map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []string{row}}}},
			"recordMap": map[string]any{"block": map[string]any{row: card}},
		}
	}
	api.handlers["getSignedFileUrls"] = func(body map[string]any) any {
		urls := notionrecordmap.AsSlice(body["urls"])
		if len(urls) != 1 || notionrecordmap.AsMap(urls[0])["url"] != file {
			t.Errorf("unexpected files: %v", urls)
		}
		return map[string]any{"signedUrls": []string{"https://example.org/public.jpg"}}
	}
	snap, err := api.fetch(testLimits())
	if err != nil {
		t.Fatal(err)
	}
	if queries.Load() != 2 || len(snap.Assets) != 1 || snap.Assets[0].Source != file {
		t.Errorf("queries %d assets %v", queries.Load(), snap.Assets)
	}
	rs, err := snap.RenderSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	page, err := notion.RenderPage(notion.InputForSnapshot(rs))
	if err != nil || !strings.Contains(page, "Public row") || !strings.Contains(page, "not public") || strings.Contains(page+string(rs.Page.RecordMap), "Secret") {
		t.Fatalf("unexpected tabs: %s %v", page, err)
	}

	snap.Page.RecordMap.CollectionView[databaseViewID] = map[string]any{"id": databaseViewID, "type": "gallery", "name": "Secret tab"}
	stored, err := json.Marshal(snap.Page.RecordMap)
	if err != nil {
		t.Fatal(err)
	}
	page, err = notion.RenderPage(notion.RenderInput{RecordMap: stored, PageID: limitsPageID})
	if err != nil || !strings.Contains(page, "Public row") || strings.Contains(page, "Secret") {
		t.Error("stored record map exposed a denied tab or lost the readable tab", err)
	}
}
