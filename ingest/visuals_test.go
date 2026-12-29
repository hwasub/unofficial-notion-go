package ingest

import (
	"strings"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func TestFetchDatabaseAndDriveVisuals(t *testing.T) {
	api := newFakeNotion(t)
	api.page(map[string]any{
		limitsPageID: boxedBlock(limitsPageID, "collection_view_page", map[string]any{"collection_id": databaseID, "content": []any{"drive"}}),
		"drive":      boxedBlock("drive", "drive", map[string]any{"format": map[string]any{"drive_properties": map[string]any{"thumbnail": "attachment:thumb:file.jpg", "icon": "attachment:logo:file.jpg"}}}),
	}, map[string]any{"collection": map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "cover": "attachment:cover:f.jpg", "icon": "https://secure.notion-static.com/my/icon.png"})}})
	api.handlers["getSignedFileUrls"] = func(body map[string]any) any {
		var signed []string
		for _, item := range notionrecordmap.AsSlice(body["urls"]) {
			file := notionrecordmap.AsMap(item)
			auth := notionrecordmap.AsMap(file["permissionRecord"])
			if auth["id"] == "drive" && auth["table"] == "block" || auth["id"] == databaseID && auth["table"] == "collection" {
				signed = append(signed, "https://file.notion.com/file?expirationTimestamp=4102444800000&signature=signed")
			} else {
				t.Error("wrong permission record")
			}
		}
		return map[string]any{"signedUrls": signed}
	}
	snap, err := api.fetch(testLimits())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, asset := range snap.Assets {
		got[asset.BlockID] = asset.SignedURL
	}
	for _, key := range []string{limitsPageID, limitsPageID + ":icon", "drive:drive-thumbnail", "drive:drive-icon"} {
		if !strings.HasSuffix(got[key], "signature=signed") {
			t.Errorf("missing signed %s", key)
		}
	}
}

func TestFetchCustomEmojiRecords(t *testing.T) {
	api := newFakeNotion(t)
	emoji := func(id string) map[string]any {
		return boxed(map[string]any{"id": id, "url": "https://s3-us-west-2.amazonaws.com/public.notion-static.com/" + id + ".png"})
	}
	api.page(map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{
		"space_id": "space", "format": map[string]any{"page_icon": "notion://custom_emoji/space/icon"},
		"properties": map[string]any{"title": []any{[]any{"x", []any{[]any{"ce", "inline"}, []any{"ce", "known"}}}}},
	})}, map[string]any{"custom_emoji": map[string]any{"known": emoji("known"), "unused": emoji("unused")}})
	api.handlers["syncRecordValuesMain"] = func(body map[string]any) any {
		records := map[string]any{}
		for _, raw := range notionrecordmap.AsSlice(body["requests"]) {
			p := notionrecordmap.AsMap(notionrecordmap.AsMap(raw)["pointer"])
			id := notionrecordmap.IDValue(p["id"])
			if p["table"] != "custom_emoji" || p["spaceId"] != "space" || id == "known" {
				t.Errorf("bad emoji pointer %v", p)
			}
			records[id] = emoji(id)
		}
		return map[string]any{"recordMap": map[string]any{"custom_emoji": records}}
	}
	snap, err := api.fetch(testLimits())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"known", "inline", "icon"} {
		if snap.Page.RecordMap.CustomEmojis[id] == "" {
			t.Errorf("missing emoji %s", id)
		}
	}
	if len(snap.Assets) != 3 || api.requests.Load() != 2 {
		t.Errorf("assets %d requests %d", len(snap.Assets), api.requests.Load())
	}
}

func TestPageContentCoverUsesNestedImage(t *testing.T) {
	raw := databaseChunk()
	blocks := notionrecordmap.AsMap(raw["block"])
	blocks["row"] = pageBlock("row", "Row", []string{"column"})[1]
	blocks["photo"] = imageBlock("photo", "attachment:photo:image.png")[1]
	raw["collection_view"] = map[string]any{databaseViewID: boxed(databaseView("gallery", map[string]any{"gallery_cover": map[string]any{"type": "page_content"}}))}
	raw["collection_query"] = map[string]any{databaseID: map[string]any{databaseViewID: map[string]any{"collection_group_results": map[string]any{"blockIds": []any{"row"}}}}}
	blocks["column"] = boxedBlock("column", "column", map[string]any{"content": []any{"row", "photo"}})
	got := CollectAssets(NormalizeRecordMap(raw), limitsPageID)
	if len(got) != 1 || got[0].BlockID != "photo" {
		t.Errorf("nested card cover = %v", got)
	}
}

func TestLinkedTitleKeepsEmojiWithoutOtherFiles(t *testing.T) {
	rm := NormalizeRecordMap(map[string]any{
		"block": map[string]any{
			limitsPageID: pageBlock(limitsPageID, "Root", []string{"linked"})[1],
			"linked":     boxedBlock("linked", "page", map[string]any{"properties": map[string]any{"title": []any{[]any{"star", []any{[]any{"ce", "star"}}}}, "file": []any{[]any{"attachment:file:invisible"}}}}),
		},
		"custom_emojis": map[string]any{"star": "https://secure.notion-static.com/star.png"},
	})
	got := CollectAssets(rm, limitsPageID)
	if len(got) != 1 || got[0].BlockID != "custom_emoji:star" {
		t.Errorf("linked title assets = %v", got)
	}
}

func TestUnsignedCollectionArtworkUsesCollectionProxy(t *testing.T) {
	rm := databaseChunk()
	rm["collection"] = map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "icon": "https://secure.notion-static.com/icons/star.png"})}
	assets := CollectAssets(NormalizeRecordMap(rm), limitsPageID)
	if len(assets) != 1 || !strings.Contains(assets[0].SignedURL, "table=collection&id="+databaseID) {
		t.Error("expected the image proxy to use the owning collection")
	}
}
