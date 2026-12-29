package notion

import "testing"

func TestRootDatabaseCollectionArtwork(t *testing.T) {
	rm := map[string]any{"block": map[string]any{databasePageID: map[string]any{"id": databasePageID, "type": "collection_view_page", "collection_id": databaseCollectionID}},
		"collection": map[string]any{databaseCollectionID: map[string]any{"id": databaseCollectionID, "cover": "https://example.com/cover.jpg", "icon": "attachment:icon:file.jpg"}}}
	got, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, rm), PageID: databasePageID, AssetURLs: map[string]string{databasePageID + ":icon": "/media/icon"}})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, got, `src="https://example.com/cover.jpg"`)
	assertContains(t, got, `src="/media/icon"`)
}

func TestMappedDatabaseLinkUsesCollectionIcon(t *testing.T) {
	rm := databaseRecordMap(map[string]any{databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}}, databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}}})
	rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["icon"] = "/icons/db.png"
	got, err := RenderPage(RenderInput{PageID: databasePageID, RecordMap: marshalRecordMapObject(t, rm), PageURLs: map[string]string{databaseBlockID: "/db"}, AssetURLs: map[string]string{databaseBlockID + ":icon": "/db.png"}})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, got, `src="/db.png"`)
	assertNotContains(t, got, "First book")
}

func TestLinkChildDatabasesLeavesRootIntact(t *testing.T) {
	rm := databaseRecordMap(map[string]any{databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}}, databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}}})
	in := RenderInput{PageID: databasePageID, RecordMap: marshalRecordMapObject(t, rm)}
	key := RenderCacheKey(in, "")
	in.LinkChildDatabases = true
	if key == RenderCacheKey(in, "") {
		t.Error("cache does not distinguish links")
	}
	got, err := RenderPage(in)
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, got, `href="https://www.notion.so/bbbbbbbbbbbb4bbb8bbbbbbbbbbbbbbb"`)
	assertNotContains(t, got, "First book")
	in.PageID = databaseBlockID
	got, err = RenderPage(in)
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, got, "First book")
}
