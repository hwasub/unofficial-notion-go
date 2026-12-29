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

func TestDirectSubpageLinksSkipDeniedAliasesAndSuggestedMentions(t *testing.T) {
	const (
		root   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		denied = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		child  = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	)
	raw := marshalRecordMap(t, map[string]any{
		root:    map[string]any{"id": root, "type": "page", "content": []string{"alias", "text"}},
		"alias": map[string]any{"id": "alias", "type": "alias", "format": map[string]any{"alias_pointer": map[string]any{"id": strings.ReplaceAll(denied, "-", "")}}},
		denied:  map[string]any{"id": denied, "role": "none"},
		"text": map[string]any{"id": "text", "type": "text", "properties": map[string]any{
			"title": [][]any{{"‣", [][]any{{"p", child}, {"si", "draft"}}}},
		}},
		child: map[string]any{"id": child, "type": "page", "parent_id": root},
	})
	if links, err := DirectSubpageLinks(raw, root); err != nil || len(links) != 0 {
		t.Errorf("expected no direct links, got %v, %v", links, err)
	}
}

func TestDirectSubpageLinksFollowSyncedContentOnce(t *testing.T) {
	const child = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	ref := func(id string) map[string]any {
		return map[string]any{"id": id, "type": "transclusion_reference", "format": map[string]any{"transclusion_reference_pointer": map[string]any{"id": "source"}}}
	}
	raw := marshalRecordMap(t, map[string]any{
		"root":  map[string]any{"id": "root", "type": "page", "content": []string{"first", "second"}},
		"first": ref("first"), "second": ref("second"),
		"source": map[string]any{"id": "source", "type": "transclusion_container", "content": []string{"first", child}},
		child:    map[string]any{"id": child, "type": "page", "properties": map[string]any{"title": [][]string{{"Synced child"}}}},
	})
	links, err := DirectSubpageLinks(raw, "root")
	if err != nil || len(links) != 1 || links[0] != (SubpageLink{child, "Synced child"}) {
		t.Errorf("expected the synced child once, got %v, %v", links, err)
	}
}
