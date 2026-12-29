package ingest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notion"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

func TestGroupedViewVisibility(t *testing.T) {
	for _, view := range []string{"board", "table", "list", "gallery"} {
		for _, kind := range []string{"select", "status", "multi_select", "person", "checkbox", "date"} {
			for _, hidden := range []int{-1, 0, 2} {
				t.Run(fmt.Sprintf("%s/%s/hide%d", view, kind, hidden), func(t *testing.T) {
					checkGroupedView(t, view, kind, hidden)
				})
			}
		}
	}
}

func checkGroupedView(t *testing.T, view, kind string, hidden int) {
	t.Helper()
	api := newFakeNotion(t)
	labels := []string{"No Field", "Ready", "Done"}
	groups := []any{}
	buckets := map[string]any{}
	var reported []any
	rows := map[string]any{}
	users := map[string]any{}
	var ids []string
	sources := map[string]bool{}
	for i, title := range []string{"EmptyTask", "ReadyTask", "DoneTask"} {
		id := fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		ids = append(ids, id)
		value := map[string]any{"type": kind}
		props := map[string]any{"title": [][]string{{title}}}
		if kind == "checkbox" && i == 0 {
			continue
		}
		key := "uncategorized"
		if i != 0 {
			key = labels[i]
			value["value"] = key
			props["field"] = [][]string{{key}}
			switch kind {
			case "status":
				value["value"] = map[string]any{"type": "by_option", "option": key}
				key = "by_option-" + key
			case "person":
				key = fmt.Sprintf("10000000-0000-4000-8000-%012d", i)
				labels[i] = []string{"", "Ada Lovelace", "Alan Turing"}[i]
				users[key] = boxed(map[string]any{"id": key, "name": labels[i]})
				value["value"] = map[string]any{"id": key, "table": "notion_user"}
				props["field"] = []any{[]any{"‣", []any{[]any{"u", key}}}}
			case "checkbox":
				key = "uncategorized"
				if i == 1 {
					key = "true"
				}
				labels[i] = []string{"", "Yes", "No"}[i]
				value["value"] = i == 1
				props["field"] = [][]string{{labels[i]}}
			case "date":
				key = fmt.Sprintf("2026-06-0%d", i)
				labels[i] = fmt.Sprintf("Jun %d, 2026", i)
				value["value"] = map[string]any{"type": "day", "range": map[string]any{"start_date": key, "end_date": key}}
				props["field"] = []any{[]any{"‣", []any{[]any{"d", map[string]any{"start_date": key}}}}}
			}
		}
		groups = append(groups, map[string]any{"property": "field", "value": value, "hidden": hidden == i})
		if i != hidden {
			reported = append(reported, map[string]any{"value": value, "visible": true})
			buckets[kind+":"+key] = map[string]any{"blockIds": []string{id}, "hasMore": false}
		}
		asset := func(role string) string {
			source := "attachment:" + id + ":" + title + "-" + role + ".png"
			sources[source] = i != hidden && (role != "cover" || view == "board" || view == "gallery")
			return source
		}
		props["file"] = []any{[]any{title + ".png", []any{[]any{"a", asset("file")}}}}
		row := boxedBlock(id, "page", map[string]any{"parent_table": "collection", "parent_id": databaseID, "properties": props, "format": map[string]any{"page_icon": asset("icon"), "page_cover": asset("cover")}})
		if i != hidden {
			rows[id] = row
		}
	}
	by, listed, reply := "collection_group_by", "collection_groups", view+"_groups"
	if view == "board" {
		by, listed, reply = "board_columns_by", "board_columns", "board_columns"
	}
	format := map[string]any{by: map[string]any{"property": "field", "type": kind}, listed: groups, view + "_properties": []any{map[string]any{"property": "title"}, map[string]any{"property": "file"}, map[string]any{"property": "field", "visible": false}}}
	if kind == "status" {
		format[by] = map[string]any{"property": "field", "type": "select"}
	}
	if kind == "select" && view == "board" {
		delete(format, by)
	}
	results := map[string]any{reply: map[string]any{"type": "groups", "results": reported, "blockResults": buckets}}
	rm := databaseChunk()
	flat := map[string]any{"blockIds": ids}
	rm["collection_query"] = map[string]any{databaseID: map[string]any{databaseViewID: map[string]any{"collection_group_results": flat}}}
	results["collection_group_results"] = flat
	v := databaseView(view, format)
	v["space_id"] = "space"
	rm["collection_view"] = map[string]any{databaseViewID: boxed(v)}
	rm["collection"] = map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "schema": map[string]any{"title": map[string]any{"type": "title"}, "field": map[string]any{"type": kind, "name": "Field"}, "file": map[string]any{"type": "file", "name": "File"}}})}
	api.page(notionrecordmap.AsMap(rm["block"]), rm)
	api.handlers["queryCollection"] = func(body map[string]any) any {
		reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
		red := notionrecordmap.AsMap(reducers[reply])
		if len(reducers) != 1 || red["blockResults"] == nil {
			t.Errorf("unexpected reducers %v", reducers)
		}
		if by := notionrecordmap.AsMap(red["groupBy"]); by["type"] != kind || by["property"] != "field" {
			t.Errorf("wrong grouping %v", by)
		}
		prefs := notionrecordmap.AsSlice(red["groupSortPreference"])
		if len(prefs) != len(groups) {
			t.Errorf("wrong number of preferences %v", prefs)
		}
		for i, pref := range prefs[:min(len(prefs), len(groups))] {
			if (notionrecordmap.AsMap(pref)["hidden"] == true) != (notionrecordmap.AsMap(groups[i])["hidden"] == true) {
				t.Errorf("wrong preference %v", pref)
			}
		}
		return map[string]any{"result": map[string]any{"reducerResults": results}, "recordMap": map[string]any{"block": map[string]any{ids[1]: rows[ids[1]]}}}
	}
	api.handlers["syncRecordValuesMain"] = func(body map[string]any) any {
		out, blocks := map[string]any{}, map[string]any{}
		for _, req := range notionrecordmap.AsSlice(body["requests"]) {
			id := notionrecordmap.IDValue(notionrecordmap.AsMap(notionrecordmap.AsMap(req)["pointer"])["id"])
			if rows[id] != nil {
				blocks[id] = rows[id]
			} else if hidden >= 0 && id == ids[hidden] {
				t.Error("requested hidden row")
			}
			if users[id] != nil {
				out[id] = users[id]
			}
		}
		return map[string]any{"recordMap": map[string]any{"notion_user": out, "block": blocks}}
	}
	signed := map[string]bool{}
	api.handlers["getSignedFileUrls"] = func(body map[string]any) any {
		urls := notionrecordmap.AsSlice(body["urls"])
		for _, entry := range urls {
			signed[notionrecordmap.StringValue(notionrecordmap.AsMap(entry)["url"])] = true
		}
		return map[string]any{"signedUrls": make([]string, len(urls))}
	}
	snap, err := api.fetch(testLimits())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Truncated.Collections || len(snap.Errors) != 0 {
		t.Errorf("complete grouped answer reported as partial: %v", snap.Errors)
	}
	if hidden >= 0 && snap.Page.RecordMap.Block[ids[hidden]] != nil {
		t.Error("hidden row in record map")
	}
	query := notionrecordmap.AsMap(notionrecordmap.AsMap(notionrecordmap.AsMap(snap.Page.RecordMap.CollectionQuery)[databaseID])[databaseViewID])
	if query["collection_group_results"] != nil {
		t.Error("fresh grouped query kept the flat list")
	}
	rs, err := snap.RenderSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	input := notion.InputForSnapshot(rs)
	input.AssetURLs = map[string]string{}
	for _, a := range snap.Assets {
		input.AssetURLs[a.Source] = "/" + a.Filename
	}
	html, err := notion.RenderPage(input)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range sources {
		if (input.AssetURLs[k] != "") != want || signed[k] != want {
			t.Errorf("%s signed=%t listed=%t want %t", k, signed[k], input.AssetURLs[k] != "", want)
		}
	}
	for i, title := range []string{"EmptyTask", "ReadyTask", "DoneTask"} {
		if kind == "checkbox" && i == 0 {
			continue
		}
		for _, s := range []string{">" + labels[i] + "<", title, "/" + title + "-file.png", "/" + title + "-icon.png", "/" + title + "-cover.png"} {
			want := i != hidden && (view == "board" || view == "gallery" || !strings.HasSuffix(s, "-cover.png"))
			if strings.Contains(html, s) != want {
				t.Errorf("presence of %q, want %t", s, want)
			}
		}
	}
	if strings.Contains(html, ">Other<") {
		t.Error("fresh grouped answer added Other")
	}
	if strings.Contains(html, "not fully shown") {
		t.Error("incorrect partial notice")
	}
}

func TestComputedGroupFallback(t *testing.T) {
	for _, kind := range []string{"created_by", "rollup", "date", "created_time"} {
		for _, hide := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/hidden=%t", kind, hide), func(t *testing.T) {
				api := newFakeNotion(t)
				rm := databaseChunk()
				by := map[string]any{"property": "field", "type": kind}
				value := map[string]any{"id": "person"}
				if kind == "date" || kind == "created_time" {
					by["groupBy"] = "relative"
					value = map[string]any{"type": "today"}
				}
				visible := map[string]any{"property": "field", "value": map[string]any{"type": kind, "value": value}}
				groups := []any{visible}
				if hide {
					groups = append(groups, map[string]any{"property": "field", "value": map[string]any{"type": kind}, "hidden": true})
				}
				v := databaseView("table", map[string]any{"collection_group_by": by, "collection_groups": groups})
				v["space_id"] = "space"
				rm["collection_view"] = map[string]any{databaseViewID: boxed(v)}
				rm["collection"] = map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "schema": map[string]any{"title": map[string]any{"type": "title"}, "field": map[string]any{"type": kind}}})}
				api.page(notionrecordmap.AsMap(rm["block"]), rm)
				calls := 0
				api.handlers["queryCollection"] = func(body map[string]any) any {
					calls++
					reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
					results := map[string]any{}
					rows := map[string]any{}
					if reducers["collection_group_results"] != nil {
						if hide || calls != 2 {
							t.Error("unexpected flat request")
						}
						results["collection_group_results"] = map[string]any{"blockIds": []string{databaseBlockID}}
						rows[databaseBlockID] = boxedBlock(databaseBlockID, "page", map[string]any{"properties": map[string]any{"title": [][]string{{"Task"}}}})
					} else {
						if calls == 1 && notionrecordmap.AsMap(reducers["table_groups"])["blockResults"] == nil {
							t.Error("missing server grouping")
						}
						results["table_groups"] = map[string]any{"results": []any{visible}}
					}
					return map[string]any{"result": map[string]any{"reducerResults": results}, "recordMap": map[string]any{"block": rows}}
				}
				snap, err := api.fetch(testLimits())
				if err != nil {
					t.Fatal(err)
				}
				if calls < 2 || !hide && calls != 2 || snap.Truncated.Collections != hide || (len(snap.Errors) > 0) != hide {
					t.Errorf("calls=%d warnings=%v", calls, snap.Errors)
				}
				rs, err := snap.RenderSnapshot()
				if err != nil {
					t.Fatal(err)
				}
				got, err := notion.RenderPage(notion.InputForSnapshot(rs))
				if err != nil || strings.Contains(got, "Task") == hide || strings.Contains(got, "No rows") || strings.Contains(got, "Collection data is incomplete") != hide {
					t.Fatalf("render %s, %v", got, err)
				}
			})
		}
	}
}

func TestRefusedBoardUsesOriginalView(t *testing.T) {
	for _, repair := range []bool{false, true} {
		t.Run(fmt.Sprintf("repair=%t", repair), func(t *testing.T) {
			api := newFakeNotion(t)
			rm := databaseChunk()
			v := databaseView("board", map[string]any{"board_groups2": []any{statusGroup("Old")}})
			v["query2"] = map[string]any{"group_by": "computed"}
			v["space_id"] = "space"
			rm["collection_view"] = map[string]any{databaseViewID: boxed(v)}
			rm["collection"] = map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "schema": map[string]any{"title": map[string]any{"type": "title"}, "computed": map[string]any{"type": "formula"}}})}
			api.page(notionrecordmap.AsMap(rm["block"]), rm)
			calls := 0
			api.handlers["queryCollection"] = func(body map[string]any) any {
				calls++
				reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
				if calls%2 == 1 {
					column := notionrecordmap.AsMap(reducers["board_columns"])
					if column["blockResults"] == nil || calls == 1 && notionrecordmap.AsMap(column["groupBy"])["type"] != "formula" {
						t.Errorf("first request %v", reducers)
					}
					return map[string]any{"result": map[string]any{"reducerResults": map[string]any{"board_columns": map[string]any{"results": []any{statusGroup("Missing")}}}}}
				}
				if reducers["collection_group_results"] == nil || len(reducers) != 1 {
					t.Errorf("fallback %v", reducers)
				}
				if repair && calls == 2 {
					return map[string]any{}
				}
				blocks := map[string]any{}
				var ids []string
				for i := range 12 {
					id := fmt.Sprintf("%08d-0000-4000-8000-000000000000", i+1)
					ids = append(ids, id)
					blocks[id] = pageBlock(id, "Card", nil)[1]
				}
				return map[string]any{"result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": ids}}}, "recordMap": map[string]any{"block": blocks}}
			}
			snap, err := api.fetch(testLimits())
			if err != nil {
				t.Fatal(err)
			}
			if snap.Truncated.Collections || len(snap.Errors) != 0 || repair && calls != 4 || !repair && calls != 2 {
				t.Errorf("calls=%d warnings=%v", calls, snap.Errors)
			}
			rs, err := snap.RenderSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			got, err := notion.RenderPage(notion.InputForSnapshot(rs))
			if err != nil || strings.Count(got, "<article") != 12 || strings.Contains(got, "No rows") {
				t.Fatalf("cards=%d, %v", strings.Count(got, "<article"), err)
			}
		})
	}
}

func TestMixedGroupRowReferences(t *testing.T) {
	const visible = "00000001-0000-4000-8000-000000000001"
	const hidden = "00000002-0000-4000-8000-000000000002"
	const extra = "00000003-0000-4000-8000-000000000003"
	api := newFakeNotion(t)
	client := notionapi.New(notionapi.WithAPIBaseURL(api.server.URL))
	rm := databaseChunk()
	closed := statusGroup("Closed")
	closed["hidden"] = true
	view := databaseView("board", map[string]any{"board_columns_by": "status", "board_columns": []any{statusGroup("Open"), closed}})
	rm["collection_view"] = map[string]any{databaseViewID: boxed(view)}
	rm["collection_query"] = map[string]any{databaseID: map[string]any{databaseViewID: map[string]any{
		"collection_group_results": map[string]any{"blockIds": []any{visible, hidden, extra}},
		"results:status:Open":      map[string]any{"blockIds": []any{visible}},
		"results:status:Closed":    map[string]any{"blockIds": []any{strings.ReplaceAll(hidden, "-", ""), visible}},
	}}}
	icon := func(id string) string { return "attachment:" + id + ":icon.png" }
	row := func(id string) any {
		return boxedBlock(id, "page", map[string]any{"format": map[string]any{"page_icon": icon(id)}})
	}
	api.handlers["syncRecordValuesMain"] = func(body map[string]any) any {
		blocks := map[string]any{}
		for _, req := range notionrecordmap.AsSlice(body["requests"]) {
			id := notionrecordmap.StringValue(notionrecordmap.AsMap(notionrecordmap.AsMap(req)["pointer"])["id"])
			blocks[id] = row(id)
		}
		return map[string]any{"recordMap": map[string]any{"block": blocks}}
	}
	t.Run("hydration", func(t *testing.T) {
		if err := client.LoadReferencedRecords(t.Context(), rm, notionapi.PageOptions{ReferenceRootID: limitsPageID}); err != nil {
			t.Fatal(err)
		}
		blocks := notionrecordmap.AsMap(rm["block"])
		if len(blocks) != 3 || blocks[visible] == nil || blocks[extra] == nil {
			t.Errorf("hydrated %v", notionrecordmap.MapKeys(blocks))
		}
	})
	blocks := notionrecordmap.AsMap(rm["block"])
	blocks[hidden], blocks[extra], blocks[visible] = row(hidden), row(extra), row(visible)
	t.Run("signing", func(t *testing.T) {
		var signed []string
		api.handlers["getSignedFileUrls"] = func(body map[string]any) any {
			for _, req := range notionrecordmap.AsSlice(body["urls"]) {
				signed = append(signed, notionrecordmap.StringValue(notionrecordmap.AsMap(req)["url"]))
			}
			return map[string]any{"signedUrls": make([]string, len(signed))}
		}
		scoped, ids := notionrecordmap.PageAssets(rm, limitsPageID)
		if err := client.AddSignedURLs(t.Context(), scoped, ids); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(signed, []string{icon(visible), icon(extra)}) {
			t.Errorf("signed %v", signed)
		}
	})
	t.Run("asset list", func(t *testing.T) {
		assets := CollectAssets(NormalizeRecordMap(rm), limitsPageID)
		if len(assets) != 2 || assets[0].Source != icon(visible) || assets[1].Source != icon(extra) {
			t.Errorf("assets %v", assets)
		}
	})
}

func TestPreloadedRowsKeptOnlyWhenReferenced(t *testing.T) {
	for _, use := range []string{"hidden", "second view", "relation", "mention", "content", "group heading"} {
		t.Run(use, func(t *testing.T) {
			const visible = "33333333-3333-4333-8333-333333333333"
			const extra = "44444444-4444-4444-8444-444444444444"
			rm := databaseChunk()
			blocks := notionrecordmap.AsMap(rm["block"])
			root := notionrecordmap.GetBlockValue(blocks[limitsPageID])
			blocks[extra] = boxedBlock(extra, "page", map[string]any{"parent_table": "collection", "parent_id": databaseID})
			closed := statusGroup("Closed")
			closed["hidden"] = true
			view := databaseView("board", map[string]any{"board_columns_by": "status", "board_columns": []any{closed, statusGroup("Open")}})
			view["space_id"] = "space"
			views := map[string]any{databaseViewID: boxed(view)}
			rm["collection_view"] = views
			link := []any{[]any{"‣", []any{[]any{"p", extra}}}}
			fields := map[string]any{}
			switch use {
			case "second view", "group heading":
				root["view_ids"] = []any{databaseViewID, databaseBlockID}
				views[databaseBlockID] = boxed(map[string]any{"id": databaseBlockID, "type": "list"})
			case "relation":
				fields["rel"] = link
			case "mention":
				root["properties"] = map[string]any{"title": link}
			case "content":
				root["content"] = []any{extra}
			}
			api := newFakeNotion(t)
			api.page(blocks, rm)
			api.handlers["queryCollection"] = func(body map[string]any) any {
				results := map[string]any{"board_columns": map[string]any{"results": []any{statusGroup("Open")}, "blockResults": map[string]any{"status:by_option-Open": map[string]any{"blockIds": []string{visible}}}}}
				if notionrecordmap.AsMap(body["collectionView"])["id"] == databaseBlockID {
					results = map[string]any{"collection_group_results": map[string]any{"blockIds": []any{extra}}}
					if use == "group heading" {
						results = map[string]any{"results:relation:" + extra: map[string]any{"blockIds": []any{visible}}}
					}
				}
				return map[string]any{"result": map[string]any{"reducerResults": results}, "recordMap": map[string]any{"block": map[string]any{visible: boxedBlock(visible, "page", map[string]any{"parent_table": "collection", "parent_id": databaseID, "properties": fields})}}}
			}
			t.Run("GetPage", func(t *testing.T) {
				client := notionapi.New(notionapi.WithAPIBaseURL(api.server.URL))
				page, err := client.GetPage(t.Context(), limitsPageID, notionapi.PageOptions{FetchCollections: true})
				if err != nil {
					t.Fatal(err)
				}
				rows := notionrecordmap.AsMap(page["block"])
				if (rows[extra] != nil) != (use != "hidden") || rows[visible] == nil {
					t.Errorf("unexpected records for %s", use)
				}
			})
			snap, err := api.fetch(testLimits())
			if err != nil {
				t.Fatal(err)
			}
			if (snap.Page.RecordMap.Block[extra] != nil) != (use != "hidden") || snap.Page.RecordMap.Block[visible] == nil {
				t.Errorf("unexpected records for %s", use)
			}
		})
	}
}
