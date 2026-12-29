package notion

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A block can be listed again and again, and what is read of it is not always
// written, so neither the number of blocks nor the output bounds the reading.
// Each case is a page of three blocks: the root lists the middle block many
// times, and the middle block lists the leaf many times.
func TestRenderPageStopsOnceItsWorkBudgetIsSpent(t *testing.T) {
	const rootID, middleID, leafID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "cccccccc-cccc-cccc-cccc-cccccccccccc", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	repeat := func(id string, n int) []string {
		ids := make([]string, n)
		for i := range ids {
			ids[i] = id
		}
		return ids
	}
	// A link that names no page and that no href may hold.
	link := func(size int) string { return "/" + strings.Repeat("G", size) + `\` }
	mentions := make([][]any, maxDecorations)
	for i := range mentions {
		mentions[i] = []any{"u"}
	}
	for _, tc := range []struct {
		name   string
		k      int
		middle map[string]any
		leaf   map[string]any
	}{
		// A bookmark without a source reads its title and shows nothing.
		{"linked title that is not shown", 31, map[string]any{"type": "column_list"}, map[string]any{"type": "bookmark", "properties": map[string]any{
			"title": [][]any{{"x", [][]any{{"a", link(20_000)}}}},
		}}},
		{"decorated title that is not shown", 31, map[string]any{"type": "column_list"}, map[string]any{"type": "bookmark", "properties": map[string]any{
			"title": [][]any{{strings.Repeat("'", 40_000), mentions}},
		}}},
		{"content that is not there", 31, map[string]any{"type": "column_list"}, map[string]any{"type": "bookmark", "content": repeat("m", 100_000)}},
		{"table rows with empty cells", 100, map[string]any{"type": "table", "format": map[string]any{"table_block_column_order": []string{"c"}}}, map[string]any{"type": "table_row", "properties": map[string]any{
			"c": [][]any{{"", [][]any{{"a", link(4_000)}}}},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.middle["id"], tc.middle["content"] = middleID, repeat(leafID, tc.k)
			tc.leaf["id"] = leafID
			recordMap := marshalRecordMap(t, map[string]any{
				rootID:   map[string]any{"id": rootID, "type": "page", "content": repeat(middleID, tc.k)},
				middleID: tc.middle,
				leafID:   tc.leaf,
			})
			var err error
			allocated := allocatedBytes(func() { _, err = RenderPage(RenderInput{RecordMap: recordMap, PageID: rootID}) })
			if !errors.Is(err, ErrOutputTooLarge) {
				t.Fatalf("err = %v, want ErrOutputTooLarge for %d readings of the leaf", err, tc.k*tc.k)
			}
			if allocated > 256<<20 {
				t.Errorf("rendering a record map of %d KiB allocated %d MiB", len(recordMap)>>10, allocated>>20)
			}
		})
	}
}

// A table may list one row any number of times. The rows are looked up as they
// are written, so that a copy of each is not made before any limit is looked at.
func TestTableRowsAreNotCopiedBeforeTheBudget(t *testing.T) {
	const maxOutput = 64 << 10
	row := block{ID: hardeningID('d', 1), Type: "table_row"}
	table := block{ID: hardeningID('b', 1), Type: "table", Content: make([]string, 1<<20)}
	for i := range table.Content {
		table.Content[i] = row.ID
	}
	var out strings.Builder
	rm := recordMap{
		Block:   map[string]block{row.ID: row, table.ID: table},
		state:   &renderState{blocks: 1 << 20, out: &out, maxOutput: maxOutput, work: 1 << 30},
		scratch: &renderScratch{},
	}
	allocated := allocatedBytes(func() { renderTable(&out, rm, table, RenderInput{}) })
	if out.Len() > 2*maxOutput {
		t.Errorf("the table wrote %d bytes with an output limit of %d", out.Len(), maxOutput)
	}
	if allocated > 4<<20 {
		t.Errorf("a table of %d references to one row allocated %d MiB", len(table.Content), allocated>>20)
	}
}

// Searching a link for the ID of a page takes time for every byte of it, and
// links to pages are short.
func TestPageLinksOverTheLengthLimitAreNotSearched(t *testing.T) {
	const pageID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	link := func(size int) string {
		prefix := "https://www.notion.so/"
		return prefix + strings.Repeat("G", size-len(prefix)-len(pageID)-1) + "-" + pageID
	}
	if _, ok := notionPageIDFromLink(link(maxPageLinkBytes)); !ok {
		t.Errorf("a link of %d bytes was not searched", maxPageLinkBytes)
	}
	if id, ok := notionPageIDFromLink(link(maxPageLinkBytes + 1)); ok {
		t.Errorf("a link of %d bytes was searched and gave %q", maxPageLinkBytes+1, id)
	}
}

func TestRepeatedMetadataAndReferencesStopAtWorkLimit(t *testing.T) {
	const root = malformedRootID
	const leaf = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	const target = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	space := strings.Repeat(" ", 128<<10)
	title := func(text string) map[string]any { return map[string]any{"title": [][]string{{text}}} }
	mention := func(kind string) map[string]any {
		return map[string]any{"title": [][]any{{"‣", [][]string{{kind, target}}}}}
	}
	for _, tc := range []struct {
		kind          string
		format, props map[string]any
		targetType    string
	}{
		{"callout", map[string]any{"page_icon": "https://example.org/" + space + "%"}, nil, ""},
		{"code", map[string]any{"code_language": space}, nil, ""},
		{"alias", map[string]any{"alias_pointer": target}, nil, "page"},
		{"breadcrumb", nil, nil, "page"},
		{"text", nil, mention("p"), "page"},
		{"text", nil, mention("eoi"), "external_object_instance"},
		{"numbered_list", nil, title(space), "page"},
	} {
		t.Run(tc.kind+tc.targetType, func(t *testing.T) {
			ids := make([]string, 512)
			for i := range ids {
				ids[i] = leaf
			}
			data := marshalRecordMap(t, map[string]any{
				root:   map[string]any{"id": root, "type": "page", "parent_id": target, "content": ids},
				leaf:   map[string]any{"id": leaf, "type": tc.kind, "format": tc.format, "properties": tc.props},
				target: map[string]any{"id": target, "type": tc.targetType, "properties": title(space), "format": map[string]any{"original_url": space}},
			})
			var err error
			within(t, 5*time.Second, func() { _, err = RenderPage(RenderInput{PageID: root, RecordMap: data}) })
			if !errors.Is(err, ErrOutputTooLarge) {
				t.Fatalf("work limit: %v", err)
			}
		})
	}
}

func TestMalformedBlockLeavesNeighbours(t *testing.T) {
	for _, bad := range []string{`"content":{}`, `"content":[1]`, `"format":[]`, `"properties":[]`, `"parent_id":5`, `"type":7`} {
		data := `{"block":{"root":{"id":"root","type":"page","content":["bad","good"]},"bad":{` + bad + `},"good":{"type":"text","properties":{"title":[["Neighbour"]]}}}}`
		got, err := RenderPage(RenderInput{PageID: "root", RecordMap: []byte(data)})
		if err != nil || !strings.Contains(got, "Neighbour") || !strings.Contains(got, "1 malformed") {
			t.Errorf("%s: %q %v", bad, got, err)
		}
	}
}

func TestRenderPageContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	in := RenderInput{PageID: "root", RecordMap: []byte(`{"block":{"root":{"type":"page","content":["button","button"]},"button":{"type":"button"}}}`)}
	calls := 0
	in.T = func(_, fallback string) string { calls++; cancel(); return fallback }
	for range 2 {
		if got, err := RenderPageContext(ctx, in); got != "" || !errors.Is(err, context.Canceled) {
			t.Fatalf("got %q, %v", got, err)
		}
	}
	if calls != 1 {
		t.Fatalf("localizer called %d times", calls)
	}
}

func TestRepeatedCollectionNamesCountAsWork(t *testing.T) {
	db := map[string]any{"id": databaseBlockID, "type": "collection_view", "collection_id": databaseCollectionID}
	ids := make([]string, 100)
	for i := range ids {
		ids[i] = databaseBlockID
	}
	rm := databaseRecordMap(map[string]any{databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": ids}, databaseBlockID: db})
	rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["name"] = [][]string{{strings.Repeat(" ", 128<<10)}}
	_, err := RenderPage(RenderInput{PageID: databasePageID, RecordMap: marshalRecordMapObject(t, rm)})
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("got %v", err)
	}
}

func TestRepeatedMentionsDoNotChargeUnrelatedContent(t *testing.T) {
	var parts []any
	for range 128 {
		parts = append(parts, []any{"‣", [][]string{{"p", databaseRowID}}})
	}
	rm := findingText(parts...)
	rm["block"].(map[string]any)[databaseRowID] = map[string]any{"id": databaseRowID, "type": "page", "properties": map[string]any{"title": [][]string{{"Visible"}}, "other": [][]string{{strings.Repeat("x", 128<<10)}}}}
	got := renderFinding(t, rm, databasePageID)
	if strings.Count(got, "Visible") != len(parts) {
		t.Error("incomplete mentions")
	}
}

func TestTitleWorkMatchesSeparateCount(t *testing.T) {
	for _, title := range []any{nil, []any{}, []any{[]any{"Visible"}, []any{"draft", []any{[]any{"si", "x"}}}}} {
		properties := map[string]any{"caption": []any{[]any{"Other"}}}
		want := textWork(properties["caption"])
		if title != nil {
			properties["title"] = title
			want += textWork(title)
		}
		total, titleWork := propertiesWork(properties)
		if total != want || titleWork != textWork(title) {
			t.Errorf("work = (%d, %d), want (%d, %d)", total, titleWork, want, textWork(title))
		}
	}
}
