package ingest

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notion"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

func TestVisibleAssetsMatchRenderedCells(t *testing.T) {
	const target = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	for _, mode := range []string{"linked", "inline", "default", "title-only", "cover", "hidden-board"} {
		t.Run(mode, func(t *testing.T) {
			api := newFakeNotion(t)
			var queries atomic.Int32
			kind := "collection_view_page"
			if mode == "inline" || mode == "cover" || mode == "title-only" || mode == "hidden-board" {
				kind = "collection_view"
			}
			viewType := "table"
			format := map[string]any{"table_properties": []any{map[string]any{"property": "title", "visible": true}, map[string]any{"property": "rel", "visible": true}, map[string]any{"property": "hidden", "visible": false}}}
			if mode == "cover" || mode == "title-only" {
				viewType = "gallery"
				if mode == "cover" {
					format["gallery_cover"] = map[string]any{"type": "property", "property": "hidden"}
				}
			}
			if mode == "hidden-board" {
				viewType = "board"
				format["board_columns_by"] = map[string]any{"property": "hidden"}
				format["board_columns"] = []any{map[string]any{"hidden": true, "value": map[string]any{"type": "date", "value": "private"}}}
			}
			blocks := map[string]any{
				limitsPageID:    boxedBlock(limitsPageID, "page", map[string]any{"content": []any{databaseBlockID}}),
				databaseBlockID: boxedBlock(databaseBlockID, kind, map[string]any{"collection_id": databaseID, "view_ids": []any{databaseViewID}}),
			}
			coll := map[string]any{"id": databaseID, "name": [][]string{{"Things"}}, "icon": "/icons/database.png", "cover": "attachment:cover:private.png", "schema": map[string]any{"title": map[string]any{"type": "title"}, "rel": map[string]any{"name": "Related", "type": "relation"}, "hidden": map[string]any{"type": "file"}}}
			api.page(blocks, map[string]any{"collection": map[string]any{databaseID: boxed(coll)}, "collection_view": map[string]any{databaseViewID: boxed(databaseView(viewType, format))}})
			api.handlers["queryCollection"] = func(map[string]any) any {
				queries.Add(1)
				return map[string]any{"recordMap": map[string]any{"block": map[string]any{
					"row":  boxedBlock("row", "page", map[string]any{"properties": map[string]any{"title": [][]string{{"Row title"}}, "hidden": [][]string{{"attachment:file:private.png"}}, "rel": mention(target)}}),
					target: boxedBlock(target, "page", map[string]any{"format": map[string]any{"page_icon": "attachment:icon:related.png", "page_cover": "attachment:cover:private.png"}}),
				}}, "result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []string{"row"}}}}}
			}
			var signed atomic.Int32
			api.handlers["getSignedFileUrls"] = func(body map[string]any) any {
				files := notionrecordmap.AsSlice(body["urls"])
				for _, file := range files {
					src := notionrecordmap.AsMap(file)["url"]
					if src == "attachment:icon:related.png" && (mode == "default" || mode == "inline") || mode == "cover" && src == "attachment:file:private.png" {
						signed.Add(1)
					} else {
						t.Error("signed invisible asset", src)
					}
				}
				return map[string]any{"signedUrls": make([]string, len(files))}
			}
			opts := FetchOptions{LinkChildDatabases: mode != "default", Client: notionapi.New(notionapi.WithAPIBaseURL(api.server.URL))}
			snap, err := FetchSnapshot(context.Background(), FetchRequest{PageID: limitsPageID}, testLimits(), opts)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "linked" && (queries.Load() != 0 || snap.Page.RecordMap.Block["row"] != nil || len(snap.Errors) > 0) {
				t.Error("linked child queried or incomplete", queries.Load(), snap.Errors)
			}
			if mode != "linked" && queries.Load() == 0 {
				t.Error("inline query skipped")
			}
			var keys []string
			for _, a := range snap.Assets {
				keys = append(keys, a.BlockID)
			}
			want := databaseBlockID + ":icon"
			if mode == "default" || mode == "inline" {
				want += "," + target + ":icon"
			} else if mode == "cover" {
				want += ",row:hidden:0"
			}
			if strings.Join(keys, ",") != want || int(signed.Load()) != strings.Count(want, ",") {
				t.Errorf("assets %v signed %d, want %s", keys, signed.Load(), want)
			}
			s, err := snap.RenderSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			input := notion.InputForSnapshot(s)
			input.AssetURLs = map[string]string{databaseBlockID + ":icon": "/db.png", target + ":icon": "/related.png"}
			input.AssetURLs["attachment:file:private.png"] = "/distinct-cover.png"
			got, err := notion.RenderPage(input)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got, `src="/distinct-cover.png"`) != (mode == "cover") {
				t.Error("gallery property cover missing or used in the wrong view")
			}
			if !strings.Contains(got, "/db.png") || !strings.Contains(got, "Things") {
				t.Error("database title or icon missing")
			}
			if mode == "linked" && (!strings.Contains(got, "https://www.notion.so/") || strings.Contains(got, "Row title")) {
				t.Error("missing external fallback", got)
			}
			if mode == "default" || mode == "inline" {
				if !strings.Contains(got, "Row title") || !strings.Contains(got, "/related.png") {
					t.Error("missing row or relation icon", got)
				}
			}
		})
	}
}

func TestHiddenRowPagePropertiesSkipSigning(t *testing.T) {
	api := newFakeNotion(t)
	api.page(map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"parent_table": "collection", "parent_id": databaseID, "properties": map[string]any{"private": [][]string{{"attachment:id:file.png"}}}})}, map[string]any{"collection": map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "format": map[string]any{"property_visibility": []any{map[string]any{"property": "private", "visibility": "hide"}}}})}})
	snap, err := api.fetch(testLimits())
	if err != nil || api.requests.Load() != 1 || len(snap.Assets) != 0 {
		t.Errorf("requests %d, err %v", api.requests.Load(), err)
	}
}

func TestLinkedChildrenWithIncompleteOrPreloadedMetadata(t *testing.T) {
	for _, preloaded := range []bool{false, true} {
		api := newFakeNotion(t)
		child := map[string]any{"properties": map[string]any{"title": [][]string{{"Child"}}}}
		blocks := map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"content": []string{databaseBlockID}})}
		if preloaded {
			child["collection_id"] = databaseID
			blocks["unneeded"] = boxedBlock("unneeded", "page", map[string]any{"parent_table": "collection", "parent_id": databaseID})
		}
		blocks[databaseBlockID] = boxedBlock(databaseBlockID, "collection_view_page", child)
		api.page(blocks, map[string]any{"collection": map[string]any{databaseID: boxed(map[string]any{"id": databaseID})}})
		limits := testLimits()
		limits.MaxBlocks = 2
		opts := FetchOptions{Client: notionapi.New(notionapi.WithAPIBaseURL(api.server.URL)), LinkChildDatabases: true}
		page, err := FetchSnapshot(context.Background(), FetchRequest{PageID: limitsPageID}, limits, opts)
		if err != nil {
			t.Error(preloaded, err)
			continue
		}
		snap, err := page.RenderSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		html, err := notion.RenderPage(notion.InputForSnapshot(snap))
		if err != nil || !strings.Contains(html, `href="https://www.notion.so/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`) || len(page.Page.RecordMap.Block) != 2 {
			t.Error(preloaded, html, err)
		}
	}
}

func TestLinkedDatabaseKeepsDeliveredRelationAndRollupTargets(t *testing.T) {
	const projects = "22222222-2222-4222-8222-222222222222"
	const parent = "33333333-3333-4333-8333-333333333333"
	const first = "44444444-4444-4444-8444-444444444444"
	const second = "55555555-5555-4555-8555-555555555555"
	for _, delivery := range []string{"omitted", "chunk", "query", "rollup-only"} {
		t.Run(delivery, func(t *testing.T) {
			api := newFakeNotion(t)
			blocks := map[string]any{
				limitsPageID:    boxedBlock(limitsPageID, "page", map[string]any{"content": []string{databaseBlockID, projects}}),
				databaseBlockID: boxedBlock(databaseBlockID, "collection_view", map[string]any{"collection_id": databaseID, "view_ids": []string{databaseViewID}}),
				projects:        boxedBlock(projects, "collection_view_page", map[string]any{"collection_id": parent, "view_ids": []string{"other"}}),
			}
			schema := map[string]any{"title": map[string]any{"type": "title"}, "project": map[string]any{"type": "relation", "collection_id": parent}, "cost": map[string]any{"type": "rollup", "relation_property": "project", "target_property": "price", "target_property_type": "number", "aggregation": "sum"}}
			fields := []any{map[string]any{"property": "title"}, map[string]any{"property": "cost"}, map[string]any{"property": "project", "visible": delivery != "rollup-only"}}
			coll := map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "schema": schema}), parent: boxed(map[string]any{"id": parent, "name": [][]string{{"Projects"}}, "schema": map[string]any{"price": map[string]any{"type": "number"}}})}
			rows := map[string]any{"task": boxedBlock("task", "page", map[string]any{"properties": map[string]any{"title": [][]string{{"Task"}}, "project": append(mention(first), mention(second)...)}})}
			for i, id := range []string{first, second, "unused"} {
				b := boxedBlock(id, "page", map[string]any{"parent_id": parent, "parent_table": "collection", "properties": map[string]any{"title": [][]string{{[]string{"Alpha", "Beta", "Unused"}[i]}}, "price": [][]string{{[]string{"5", "7", "8"}[i]}}}})
				switch delivery {
				case "chunk":
					blocks[id] = b
				case "query", "rollup-only":
					rows[id] = b
				}
			}
			api.page(blocks, map[string]any{"collection": coll, "collection_view": map[string]any{databaseViewID: boxed(databaseView("table", map[string]any{"table_properties": fields}))}})
			api.handlers["queryCollection"] = func(body map[string]any) any {
				if notionrecordmap.AsMap(body["collection"])["id"] != databaseID {
					t.Error("queried linked projects")
				}
				return map[string]any{"recordMap": map[string]any{"block": rows}, "result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []string{"task"}}}}}
			}
			snap, err := FetchSnapshot(t.Context(), FetchRequest{PageID: limitsPageID}, testLimits(), FetchOptions{LinkChildDatabases: true, Client: notionapi.New(notionapi.WithAPIBaseURL(api.server.URL))})
			if err != nil {
				t.Fatal(err)
			}
			if api.requests.Load() != 2 || snap.Page.RecordMap.Block["unused"] != nil {
				t.Errorf("requests %d, unrelated record kept %t", api.requests.Load(), snap.Page.RecordMap.Block["unused"] != nil)
			}
			s, err := snap.RenderSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			got, err := notion.RenderPage(notion.InputForSnapshot(s))
			if err != nil {
				t.Fatal(err)
			}
			for what, want := range map[string]bool{">12<": delivery != "omitted", "Alpha": delivery == "chunk" || delivery == "query", "Beta": delivery == "chunk" || delivery == "query", "2 linked pages": delivery == "omitted"} {
				if strings.Contains(got, what) != want {
					t.Errorf("expected %q presence %t", what, want)
				}
			}
		})
	}
}

func TestScheduleCardsOmitCovers(t *testing.T) {
	for _, kind := range []string{"calendar", "timeline", "gallery", "board"} {
		t.Run(kind, func(t *testing.T) {
			const cover = "attachment:cover:cover.png"
			api := newFakeNotion(t)
			rm := databaseChunk()
			rm["collection_view"] = map[string]any{databaseViewID: boxed(databaseView(kind, nil))}
			rm["collection"] = map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "schema": map[string]any{"title": map[string]any{"type": "title"}}})}
			api.page(notionrecordmap.AsMap(rm["block"]), rm)
			api.handlers["queryCollection"] = func(map[string]any) any {
				rows := map[string]any{
					"a": boxedBlock("a", "page", map[string]any{"format": map[string]any{"page_cover": cover}, "properties": map[string]any{"title": [][]string{{"Image"}}}}),
					"b": boxedBlock("b", "page", map[string]any{"format": map[string]any{"page_icon": "⭐"}, "properties": map[string]any{"title": [][]string{{"Star"}}}}),
				}
				return map[string]any{"recordMap": map[string]any{"block": rows}, "result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []string{"a", "b"}}}}}
			}
			signed := false
			api.handlers["getSignedFileUrls"] = func(map[string]any) any {
				signed = true
				return map[string]any{"signedUrls": []string{"https://example.org/cover.png"}}
			}
			snap, err := api.fetch(testLimits())
			if err != nil {
				t.Fatal(err)
			}
			rs, err := snap.RenderSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			input := notion.InputForSnapshot(rs)
			input.AssetURLs = map[string]string{cover: "/cover.png"}
			got, err := notion.RenderPage(input)
			if err != nil {
				t.Fatal(err)
			}
			want := kind == "board" || kind == "gallery"
			if signed != want || (len(snap.Assets) > 0) != want || strings.Contains(got, "/cover.png") != want || strings.Contains(got, "notion-collection-card__cover--icon") != want || !strings.Contains(got, "⭐") {
				t.Errorf("signed=%t assets=%d html=%s", signed, len(snap.Assets), got)
			}
		})
	}
}

func TestRootRowFileRequiresReadableDatabase(t *testing.T) {
	for _, state := range []string{"denied", "missing", "readable"} {
		t.Run(state, func(t *testing.T) {
			api := newFakeNotion(t)
			coll := map[string]any{}
			if state != "missing" {
				record := boxed(map[string]any{"id": databaseID, "schema": map[string]any{"file": map[string]any{"type": "file", "name": "File"}}})
				if state == "denied" {
					record["role"] = "none"
				}
				coll[databaseID] = record
			}
			api.page(map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{
				"parent_table": "collection", "parent_id": databaseID, "properties": map[string]any{
					"title": [][]string{{"Row"}}, "file": []any{[]any{"notes.pdf", []any{[]any{"a", "attachment:id:notes.pdf"}}}},
				},
			})}, map[string]any{"collection": coll})
			var signed atomic.Int32
			api.handlers["getSignedFileUrls"] = func(body map[string]any) any {
				signed.Add(int32(len(notionrecordmap.AsSlice(body["urls"]))))
				return map[string]any{"signedUrls": []string{""}}
			}
			snap, err := api.fetch(testLimits())
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if state == "readable" {
				want = 1
			}
			if len(snap.Assets) != want || int(signed.Load()) != want || snap.Page.Title != "Row" {
				t.Errorf("title %q, signed %d, assets %d, want %d files", snap.Page.Title, signed.Load(), len(snap.Assets), want)
			}
		})
	}
}

func TestSuggestedFilesAreNotSignedOrListed(t *testing.T) {
	const visible = "attachment:file:report.pdf"
	const draft = "attachment:file:draft.pdf"
	files := []any{
		[]any{"draft.pdf", []any{[]any{"a", draft}, []any{"si", "x"}}},
		[]any{"report.pdf", []any{[]any{"a", visible}}},
	}
	api := newFakeNotion(t)
	rm := databaseChunk()
	rm["collection_view"] = map[string]any{databaseViewID: boxed(databaseView("table", nil))}
	rm["collection"] = map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "schema": map[string]any{"file": map[string]any{"type": "file"}}})}
	api.page(notionrecordmap.AsMap(rm["block"]), rm)
	api.handlers["queryCollection"] = func(map[string]any) any {
		row := boxedBlock(databaseBlockID, "page", map[string]any{"properties": map[string]any{"file": files}})
		return map[string]any{
			"result":    map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []string{databaseBlockID}}}},
			"recordMap": map[string]any{"block": map[string]any{databaseBlockID: row}},
		}
	}
	var signed []string
	api.handlers["getSignedFileUrls"] = func(body map[string]any) any {
		urls := notionrecordmap.AsSlice(body["urls"])
		for _, url := range urls {
			signed = append(signed, notionrecordmap.StringValue(notionrecordmap.AsMap(url)["url"]))
		}
		return map[string]any{"signedUrls": make([]string, len(urls))}
	}
	snap, err := api.fetch(testLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(signed) != 1 || signed[0] != visible || len(snap.Assets) != 1 || snap.Assets[0].Source != visible {
		t.Errorf("signed %v, assets %v", signed, snap.Assets)
	}
}
