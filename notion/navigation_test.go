package notion

import (
	"strings"
	"testing"
)

func TestChildDatabaseDestinations(t *testing.T) {
	db := map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}, "properties": map[string]any{"title": [][]string{{"Old title"}}}}
	rm := databaseRecordMap(map[string]any{databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}}, databaseBlockID: db})
	raw := marshalRecordMapObject(t, rm)
	paths, err := BuildPagePaths(raw, databasePageID)
	if err != nil || paths[databaseBlockID] != databaseBlockID {
		t.Error(paths, err)
	}
	links, err := DirectSubpageLinks(raw, databasePageID)
	if err != nil || len(links) != 1 || links[0] != (SubpageLink{databaseBlockID, "Reading list"}) {
		t.Error(links, err)
	}
	in := RenderInput{PageID: databasePageID, RecordMap: raw, PagePaths: paths}
	assertContains(t, renderXSSPage(t, in), "First book")
	in.ResourceSlug = "site"
	got := renderXSSPage(t, in)
	assertContains(t, got, `href="/site/`+databaseBlockID+`">Reading <strong>list</strong></a>`)
	assertNotContains(t, got, "First book")
	in.PageID = databaseBlockID
	assertContains(t, renderXSSPage(t, in), "First book")
	db["type"] = "collection_view"
	in.RecordMap = marshalRecordMapObject(t, rm)
	in.PageID = databasePageID
	assertContains(t, renderXSSPage(t, in), "First book")
}

func TestDanglingAliasAndAirtable(t *testing.T) {
	rm := findingText()
	rm["block"].(map[string]any)[findingTextID] = map[string]any{"id": findingTextID, "type": "alias", "format": map[string]any{"alias_pointer": databaseRowID}}
	assertNotContains(t, renderFinding(t, rm, databasePageID), "Untitled")
	if got := safeEmbedURL("embed", "https://airtable.com/shr123/tblABC"); !strings.Contains(got, "/embed/shr123/tblABC") {
		t.Error(got)
	}
}

func TestRequestedAnchorAndMissingRelations(t *testing.T) {
	in := RenderInput{PageID: databasePageID, RecordMap: marshalRecordMapObject(t, findingText([]any{"Target"}))}
	key := RenderCacheKey(in, "en")
	in.AnchorBlockIDs = []string{findingTextID}
	if key == RenderCacheKey(in, "en") {
		t.Error("anchors not in key")
	}
	assertContains(t, renderXSSPage(t, in), `id="`+headingAnchor(findingTextID)+`"`)
	var parts []any
	for i, id := range []string{databaseRowID, databaseBlockID, databaseCollectionID} {
		if i != 0 {
			parts = append(parts, []any{", "})
		}
		parts = append(parts, []any{"‣", []any{[]any{"p", id}}})
	}
	got := renderCollectionRelation(parts, recordMap{}, RenderInput{})
	assertContains(t, got, "3 linked pages")
	assertNotContains(t, got, ">Page<")
}
