package ingest

import (
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func mention(id string) []any {
	return []any{[]any{"‣", []any{[]any{"p", id}}}}
}

func TestFetchStopsAtFirstRelation(t *testing.T) {
	api := newFakeNotion(t)
	api.page(map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"properties": map[string]any{"rel": mention("row")}})}, nil)
	api.handlers["syncRecordValuesMain"] = func(body map[string]any) any {
		id := notionrecordmap.AsMap(notionrecordmap.AsSlice(body["requests"])[0])["id"]
		if id != "row" {
			t.Errorf("followed relation to %v", id)
		}
		return map[string]any{"recordMap": map[string]any{"block": map[string]any{"row": boxedBlock("row", "page", map[string]any{"properties": map[string]any{"rel": mention("private")}})}}}
	}
	snap, err := api.fetch(testLimits())
	if err != nil || api.requests.Load() != 2 || len(snap.Page.RecordMap.Block) != 2 {
		t.Fatalf("requests %d, err %v", api.requests.Load(), err)
	}
}

func TestFetchSkipsParentAndMentionedDatabases(t *testing.T) {
	for _, kind := range []string{"parent", "mention", "synced", "alias", "both"} {
		t.Run(kind, func(t *testing.T) {
			api := newFakeNotion(t)
			root := map[string]any{"properties": map[string]any{"title": []any{[]any{"Row"}}, "rel": mention(databaseBlockID)}}
			blocks := map[string]any{
				databaseBlockID: boxedBlock(databaseBlockID, "collection_view_page", map[string]any{"collection_id": databaseID, "view_ids": []any{databaseViewID}, "format": map[string]any{"page_cover": "attachment:db:cover"}}),
				"unrelated":     imageBlock("unrelated", "attachment:other:unused")[1],
			}
			switch kind {
			case "parent":
				root["parent_table"] = "collection"
				root["parent_id"] = databaseID
				delete(root["properties"].(map[string]any), "rel")
			case "synced", "alias":
				key := "transclusion_reference_pointer"
				if kind == "alias" {
					key = "alias_pointer"
				}
				root["content"] = []any{"pointer"}
				blocks["pointer"] = boxedBlock("pointer", kind, map[string]any{"format": map[string]any{key: map[string]any{"id": databaseBlockID}}})
			case "both":
				root["content"] = []any{databaseBlockID}
			}
			blocks[limitsPageID] = boxedBlock(limitsPageID, "page", root)
			api.page(blocks, map[string]any{"collection": map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "schema": map[string]any{"title": "name"}})}, "collection_view": map[string]any{databaseViewID: boxed(databaseView("table", nil))}})
			api.handlers["queryCollection"] = func(map[string]any) any {
				return map[string]any{"recordMap": map[string]any{"block": map[string]any{"row": boxedBlock("row", "page", map[string]any{"format": map[string]any{"page_icon": "/icons/blue.svg"}})}}, "result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []any{"row"}}}}}
			}
			snap, err := api.fetch(testLimits())
			if err != nil {
				t.Fatal(err)
			}
			rm := snap.Page.RecordMap
			if kind == "parent" || kind == "mention" {
				if api.requests.Load() != 1 || snap.Page.AssetCount != 0 || rm.Block["row"] != nil || snap.Truncated.Collections {
					t.Errorf("requests %d assets %d row %t", api.requests.Load(), snap.Page.AssetCount, rm.Block["row"] != nil)
				}
				if kind == "parent" && (rm.Collection[databaseID]["schema"] == nil || snap.Page.Title != "Row" || len(rm.CollectionView) > 0) {
					t.Error("row should keep its schema and values only")
				}
			} else if rm.Block["row"] == nil || len(snap.Assets) != 1 || snap.Assets[0].BlockID != "row:icon" {
				t.Errorf("visible row or icon missing, asset count %d", len(snap.Assets))
			}
		})
	}
}
