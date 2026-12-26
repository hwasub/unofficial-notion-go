package notion

import (
	"errors"
	"strings"
	"testing"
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
