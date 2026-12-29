package ingest

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notion"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

func TestFetchSnapshotWarnsAboutPrivateDatabase(t *testing.T) {
	for _, entry := range []map[string]any{{"role": "none"}, {"value": map[string]any{"role": "none"}}} {
		recordMap := map[string]any{
			"block":      map[string]any{databasePageID: boxed(map[string]any{"id": databasePageID, "type": "collection_view_page", "collection_id": databaseID})},
			"collection": map[string]any{databaseID: entry},
		}
		page, err := FetchSnapshot(context.Background(), FetchRequest{PageID: databasePageID}, testLimits(), FetchOptions{Client: &fakePageClient{getPageRecordMap: recordMap}, Now: fixedNow})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Errors) != 1 || !strings.Contains(page.Errors[0].Message, "not public") {
			t.Fatalf("errors = %v", page.Errors)
		}
	}
}

func TestDenialOverridesRetainedRecords(t *testing.T) {
	for _, which := range []string{"collection", "view", "blank", "nested", "damaged-role"} {
		t.Run(which, func(t *testing.T) {
			api := newFakeNotion(t)
			rm := databaseChunk()
			coll := map[string]any{"id": databaseID, "name": [][]string{{"Database"}}, "schema": map[string]any{"title": map[string]any{"type": "title"}}}
			entry := map[string]any{"value": coll}
			view := map[string]any{"value": map[string]any{"id": databaseViewID, "type": "table", "name": "Private view"}}
			switch which {
			case "damaged-role":
				entry["role"] = []string{"bad"}
			case "collection":
				entry["role"] = "none"
			case "view":
				view["role"] = "none"
			case "blank":
				view = map[string]any{"role": "none"}
			case "nested":
				view = map[string]any{"value": map[string]any{"role": "none", "value": view}}
			}
			rm["collection"] = map[string]any{databaseID: entry}
			rm["collection_view"] = map[string]any{databaseViewID: view}
			api.page(rm["block"].(map[string]any), rm)
			api.handlers["queryCollection"] = func(map[string]any) any { t.Error("queried a denied view"); return map[string]any{} }
			snap, err := api.fetch(testLimits())
			if err != nil {
				t.Fatal(err)
			}
			if len(snap.Errors) == 0 {
				t.Error("missing warning")
			}
			privateDatabase := which == "collection" || which == "damaged-role"
			if privateDatabase && snap.Page.RecordMap.CollectionView[databaseViewID]["name"] != nil {
				t.Error("stored the name of a denied database view")
			}
			if privateDatabase && snap.Page.RecordMap.Collection[databaseID]["schema"] != nil || !privateDatabase && snap.Page.RecordMap.CollectionView[databaseViewID]["type"] != nil {
				t.Error("retained denied data")
			}
			s, err := snap.RenderSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			got, err := notion.RenderPage(notion.InputForSnapshot(s))
			if err != nil || strings.Contains(got, "No rows") || !strings.Contains(got, "not public") {
				t.Error(got, err)
			}
		})
	}
}

func TestDeniedViewWithoutPointerWarns(t *testing.T) {
	api := newFakeNotion(t)
	api.page(map[string]any{limitsPageID: boxedBlock(limitsPageID, "collection_view_page", map[string]any{"view_ids": []any{"v"}})}, map[string]any{"collection_view": map[string]any{"v": map[string]any{"role": "none"}}})
	snap, err := api.fetch(testLimits())
	if err != nil || len(snap.Errors) == 0 || api.requests.Load() != 1 {
		t.Fatalf("expected only a page load and access warning, got %d requests, err %v", api.requests.Load(), err)
	}
	s, err := snap.RenderSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	got, err := notion.RenderPage(notion.InputForSnapshot(s))
	if err != nil || !strings.Contains(got, "not public") {
		t.Error(got, err)
	}
}

func TestFinalDenialsDoNotTriggerRequestsOrTruncation(t *testing.T) {
	const child = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const user = "99999999-9999-4999-8999-999999999999"
	const row = "22222222-2222-4222-8222-222222222222"
	denied := func(id string) map[string]any {
		return map[string]any{"role": "none", "value": map[string]any{"id": id, "name": "private-marker", "type": "page", "properties": map[string]any{"title": [][]string{{"private-marker"}}}}}
	}
	for _, scenario := range []string{"chunk", "lookup", "row", "row-no-value", "direct"} {
		t.Run(scenario, func(t *testing.T) {
			api := newFakeNotion(t)
			rm := databaseChunk()
			rm["collection_view"] = map[string]any{databaseViewID: boxed(databaseView("table", nil))}
			rm["notion_user"] = map[string]any{user: denied(user)}
			blocks := notionrecordmap.AsMap(rm["block"])
			root := notionrecordmap.GetBlockValue(blocks[limitsPageID])
			root["properties"] = map[string]any{"title": []any{[]any{"Public "}, []any{"‣", []any{[]any{"u", user}}}}}
			if !strings.HasPrefix(scenario, "row") {
				root["content"] = []string{child}
				if scenario != "lookup" {
					blocks[child] = denied(child)
				}
			}
			api.page(blocks, rm)
			var syncs, queries atomic.Int32
			api.handlers["syncRecordValuesMain"] = func(body map[string]any) any {
				for _, raw := range notionrecordmap.AsSlice(body["requests"]) {
					req := notionrecordmap.AsMap(raw)
					id := firstValue(notionrecordmap.AsMap(req["pointer"])["id"], req["id"])
					if syncs.Add(1) > 1 || scenario != "lookup" || id != child {
						t.Errorf("unexpected lookup of %v", id)
					}
				}
				return map[string]any{"recordMap": map[string]any{"block": map[string]any{child: denied(child)}}}
			}
			api.handlers["queryCollection"] = func(map[string]any) any {
				queries.Add(1)
				record := denied(row)
				if scenario == "row-no-value" {
					delete(record, "value")
				}
				return map[string]any{"result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []string{row}}}}, "recordMap": map[string]any{"block": map[string]any{row: record}}}
			}
			if scenario == "direct" {
				client := notionapi.New(notionapi.WithAPIBaseURL(api.server.URL))
				opts := notionapi.PageOptions{FetchMissingBlocks: true, FetchCollections: true, ReferenceRootID: limitsPageID, MaxMissingBlocks: 20}
				out, err := client.GetPage(t.Context(), limitsPageID, opts)
				if err != nil {
					t.Fatal(err)
				}
				if err := client.LoadReferencedRecords(t.Context(), out, opts); err != nil {
					t.Fatal(err)
				}
				b, _ := json.Marshal(out)
				if strings.Contains(string(b), "private-marker") {
					t.Error("denied value in GetPage")
				}
			} else {
				snap, err := api.fetch(testLimits())
				if err != nil {
					t.Fatal(err)
				}
				if snap.Truncated.Collections || len(snap.Errors) != 0 {
					t.Errorf("treated denial as missing: %+v", snap.Errors)
				}
				if strings.Contains(snap.Page.Title, "private-marker") {
					t.Error("denied name in title")
				}
			}
			if queries.Load() != 1 || scenario == "lookup" && syncs.Load() != 1 {
				t.Errorf("queries=%d lookups=%d", queries.Load(), syncs.Load())
			}
		})
	}
}

func TestDeniedUserAndButtonValuesAreNotPublished(t *testing.T) {
	const user, button, action = "99999999-9999-4999-8999-999999999999", "77777777-7777-4777-8777-777777777777", "88888888-8888-4888-8888-888888888888"
	f := newFakeNotion(t)
	denied := func(id string, value map[string]any) map[string]any {
		value["id"] = id
		return map[string]any{id: boxed(map[string]any{"role": "none", "value": value})}
	}
	f.page(map[string]any{
		limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"content": []string{button}, "properties": map[string]any{"title": []any{[]any{"Public "}, []any{"‣", []any{[]any{"u", user}}}}}}),
		button:       boxedBlock(button, "button", map[string]any{"format": map[string]any{"automation_id": button}, "properties": map[string]any{"title": [][]string{{"Go"}}}}),
	}, map[string]any{
		"notion_user":       denied(user, map[string]any{"name": "private-user"}),
		"automation":        denied(button, map[string]any{"action_ids": []string{action}, "properties": map[string]any{"name": "private-button"}}),
		"automation_action": denied(action, map[string]any{"type": "open_page", "config": map[string]any{"target": map[string]any{"type": "url", "url": "https://example.org/private-action"}}}),
	})
	snap, err := f.fetch(testLimits())
	if err != nil {
		t.Fatal(err)
	}
	s, err := snap.RenderSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	got, err := notion.RenderPage(notion.InputForSnapshot(s))
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(s)
	for _, marker := range []string{"private-user", "private-button", "private-action"} {
		if strings.Contains(snap.Page.Title+got+string(encoded), marker) {
			t.Errorf("published %s", marker)
		}
	}
}

func TestNormalizedDenialSurvivesPagePathDiscovery(t *testing.T) {
	const child = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	rm := NormalizeRecordMap(map[string]any{"block": map[string]any{
		limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"properties": map[string]any{"title": []any{[]any{"‣", []any{[]any{"p", child}}}}}}),
		child:        map[string]any{"role": "none"},
	}})
	data, err := json.Marshal(rm)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := notion.BuildPagePaths(data, limitsPageID)
	if err != nil || paths[child] != "" {
		t.Errorf("denied page in paths: %v %v", paths, err)
	}
}

func TestDeniedContentCountExcludesMentionsAndDuplicates(t *testing.T) {
	const child = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const mention = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	denied := boxed(map[string]any{"role": "none"})
	for _, lookup := range []bool{false, true} {
		api := newFakeNotion(t)
		blocks := map[string]any{
			limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"content": []string{child, child}, "properties": map[string]any{"title": richDeniedMention(mention)}}),
			mention:      denied,
		}
		if !lookup {
			blocks[child] = denied
		}
		api.page(blocks, nil)
		api.handlers["syncRecordValuesMain"] = func(map[string]any) any {
			return map[string]any{"recordMap": map[string]any{"block": map[string]any{child: denied}}}
		}
		for _, budget := range []int{0, 10} {
			limits := testLimits()
			limits.MaxMissingBlocks = budget
			snap, err := api.fetch(limits)
			if err != nil {
				t.Fatal(err)
			}
			render, err := snap.RenderSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			for _, value := range []any{snap, render} {
				raw, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				var counts struct {
					Denied int `json:"denied_content_blocks"`
				}
				if err := json.Unmarshal(raw, &counts); err != nil {
					t.Fatal(err)
				}
				if counts.Denied != 1 || snap.MissingBlocks != 0 || len(snap.Errors) != 0 || snap.Truncated.Blocks {
					t.Errorf("%T lookup=%t budget=%d denied=%d missing=%d errors=%v", value, lookup, budget, counts.Denied, snap.MissingBlocks, snap.Errors)
				}
			}
		}
	}
}

func richDeniedMention(id string) []any {
	return []any{[]any{"Root "}, []any{"‣", []any{[]any{"p", id}}}}
}
