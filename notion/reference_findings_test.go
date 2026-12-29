package notion

import (
	"strings"
	"testing"
)

// Each test states what react-notion-x and Notion show and what this renderer
// does not show yet. The names carry the number of the finding.

const (
	findingTextID = "11111111-1111-4111-8111-111111111111"
)

func renderFinding(t *testing.T, recordMap map[string]any, pageID string) string {
	t.Helper()
	got, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, recordMap), PageID: pageID,
		PageURLs: map[string]string{databaseBlockID: "https://example.com/database", databaseRowID: "https://example.com/row"}})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func findingText(title ...any) map[string]any {
	return map[string]any{"block": map[string]any{
		databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{findingTextID}},
		findingTextID:  map[string]any{"id": findingTextID, "type": "text", "properties": map[string]any{"title": title}},
	}}
}

func TestLGChildDatabasePageIsALink(t *testing.T) {
	got := renderFinding(t, databaseRecordMap(map[string]any{
		databasePageID:  map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}},
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
	}), databasePageID)
	assertContains(t, got, `<p class="notion-subpage"><a href="https://example.com/database">`)
	assertNotContains(t, got, "First book")
}

func TestLGMailAndPhoneLinksStayLinks(t *testing.T) {
	for _, href := range []string{"mailto:hello@example.com", "tel:+15550109999"} {
		got := renderFinding(t, findingText([]any{"Contact us", []any{[]any{"a", href}}}), databasePageID)
		assertContains(t, got, `<a href="`+href+`"`)
	}
}

func TestLGBoardGroupedInTheOldFormatHasLanes(t *testing.T) {
	recordMap := databaseRecordMap(map[string]any{
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
	})
	recordMap["block"].(map[string]any)[databaseRowID].(map[string]any)["properties"] = map[string]any{"title": [][]any{{"First book"}}, "s": [][]any{{"Reading"}}}
	recordMap["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["schema"] = map[string]any{
		"title": map[string]any{"name": "Name", "type": "title"}, "s": map[string]any{"name": "Status", "type": "select"},
	}
	group := func(value string) map[string]any {
		return map[string]any{"property": "s", "hidden": false, "value": map[string]any{"type": "select", "value": value}}
	}
	recordMap["collection_view"].(map[string]any)[databaseTableViewID] = map[string]any{
		"id": databaseTableViewID, "type": "board", "name": "By Status", "query2": map[string]any{"group_by": "s"},
		"format": map[string]any{"board_groups2": []any{group("Reading"), group("Done")}, "board_properties": []any{map[string]any{"property": "title", "visible": true}}},
	}
	recordMap["collection_query"] = map[string]any{databaseCollectionID: map[string]any{databaseTableViewID: map[string]any{"results:select:Reading": map[string]any{"blockIds": []string{databaseRowID}}}}}
	got := renderFinding(t, recordMap, databaseBlockID)
	assertContains(t, got, `<section class="notion-collection-board__lane"><h3>Reading</h3>`)
	assertContains(t, got, "First book")
}

func TestLGCustomEmojiIcons(t *testing.T) {
	const icon = "notion://custom_emoji/44444444-4444-4444-8444-444444444444/55555555-5555-4555-8555-555555555555"
	got := renderFinding(t, map[string]any{
		"custom_emojis": map[string]string{"55555555-5555-4555-8555-555555555555": "https://example.com/logo.png"},
		"block": map[string]any{
			databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{findingTextID}, "format": map[string]any{"page_icon": icon}},
			findingTextID:  map[string]any{"id": findingTextID, "type": "callout", "format": map[string]any{"page_icon": icon}, "properties": map[string]any{"title": [][]any{{"Note"}}}},
		},
	}, databasePageID)
	if n := strings.Count(got, `src="https://example.com/logo.png"`); n != 2 {
		t.Errorf("custom emoji shown %d times, want on the page and on the callout: %s", n, got)
	}
}

func TestLGEquationsKeepTheirContent(t *testing.T) {
	for _, tex := range []string{
		`[x_1, x_2]`, `[a_1] = [b_1]`, `\mathbb{P}(X ≥ 1) = 0.5`, `\frac{1}{2}(a ≤ b) + c`, `f \in L^{2}(Ω), x ≠ 0`,
	} {
		got := renderFinding(t, findingText([]any{"⁍", []any{[]any{"e", tex}}}), databasePageID)
		if want := attr("data-tex", tex); !strings.Contains(got, strings.TrimSpace(want)) {
			t.Errorf("equation %q became %s", tex, got)
		}
	}
}

func TestLGEmptyViewShowsItsColumns(t *testing.T) {
	recordMap := databaseRecordMap(map[string]any{
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
	})
	recordMap["collection_query"] = map[string]any{databaseCollectionID: map[string]any{databaseTableViewID: map[string]any{
		"collection_group_results": map[string]any{"type": "results", "blockIds": []string{}, "hasMore": false},
	}}}
	got := renderFinding(t, recordMap, databaseBlockID)
	assertNotContains(t, got, "Database view")
	assertContains(t, got, `<span class="notion-property-head__label">Name</span>`)
}

func TestLGTableOfContentsWritesOutMentions(t *testing.T) {
	const tocID, headingID = "33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444"
	got := renderFinding(t, map[string]any{"block": map[string]any{
		databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{tocID, headingID}},
		tocID:          map[string]any{"id": tocID, "type": "table_of_contents"},
		headingID:      map[string]any{"id": headingID, "type": "header", "properties": map[string]any{"title": []any{[]any{"‣", []any{[]any{"p", databaseRowID}}}}}},
		databaseRowID:  map[string]any{"id": databaseRowID, "type": "page", "properties": map[string]any{"title": [][]any{{"Roadmap"}}}},
	}}, databasePageID)
	assertNotContains(t, got, "‣")
	if strings.Count(got, "Roadmap") != 2 {
		t.Errorf("heading is not in the table of contents: %s", got)
	}
}

func TestLGDatabaseIconIsShown(t *testing.T) {
	recordMap := databaseRecordMap(map[string]any{
		databasePageID:  map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}},
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
	})
	recordMap["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["icon"] = "📚"
	assertContains(t, renderFinding(t, recordMap, databasePageID), "📚")
	assertContains(t, renderFinding(t, recordMap, databaseBlockID), "📚")
}

func TestLGDatabaseRowShowsItsProperties(t *testing.T) {
	recordMap := databaseRecordMap(map[string]any{})
	recordMap["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["schema"] = map[string]any{
		"title": map[string]any{"name": "Name", "type": "title"}, "a": map[string]any{"name": "Author", "type": "text"},
	}
	row := recordMap["block"].(map[string]any)[databaseRowID].(map[string]any)
	row["parent_id"], row["parent_table"] = databaseCollectionID, "collection"
	row["properties"] = map[string]any{"title": [][]any{{"First book"}}, "a": [][]any{{"Jane Doe"}}}
	assertNotContains(t, renderFinding(t, recordMap, databaseRowID), "Jane Doe")
	got, err := RenderPage(RenderInput{PageID: databaseRowID, RecordMap: marshalRecordMapObject(t, recordMap), ShowRowProperties: true})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, got, "Jane Doe")
}

func TestLGGalleryWithoutPropertyListShowsNames(t *testing.T) {
	recordMap := databaseRecordMap(map[string]any{
		databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}},
	})
	recordMap["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["schema"] = map[string]any{
		"title": map[string]any{"name": "Name", "type": "title"}, "n": map[string]any{"name": "Internal note", "type": "text"},
	}
	recordMap["block"].(map[string]any)[databaseRowID].(map[string]any)["properties"] = map[string]any{"title": [][]any{{"First book"}}, "n": [][]any{{"not on the card"}}}
	recordMap["collection_view"].(map[string]any)[databaseTableViewID] = map[string]any{"id": databaseTableViewID, "type": "gallery", "format": map[string]any{}}
	got := renderFinding(t, recordMap, databaseBlockID)
	assertContains(t, got, "First book")
	assertNotContains(t, got, "not on the card")
}

func TestPendingSuggestionIsHidden(t *testing.T) {
	for _, marks := range []any{
		[]any{[]any{"si"}},
		[]any{[]any{"b"}, []any{"a", "https://example.com/draft"}, []any{"si", "id"}},
		[]any{[]any{"si", "id"}, []any{"e", "draft"}},
	} {
		got := renderFinding(t, findingText([]any{"before "}, []any{"draft", marks}, []any{"after"}), databasePageID)
		assertContains(t, got, "<p dir=\"auto\">before after</p>")
		assertNotContains(t, got, "draft")
	}
}

func TestPendingSuggestionInMentionTitle(t *testing.T) {
	rm := findingText([]any{"‣", []any{[]any{"p", databaseRowID}}})
	rm["block"].(map[string]any)[databaseRowID] = map[string]any{
		"id": databaseRowID, "type": "page",
		"properties": map[string]any{"title": []any{[]any{"Visible"}, []any{"draft", []any{[]any{"si", "id"}}}}},
	}
	got := renderFinding(t, rm, databasePageID)
	assertContains(t, got, ">Visible</a>")
	assertNotContains(t, got, "draft")
}
