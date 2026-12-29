package notion

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const (
	collectionPageRootID       = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	collectionPageCollectionID = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	collectionPageViewID       = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
)

// collectionPage describes a page that shows one view of a database.
type collectionPage struct {
	embeds     int              // blocks on the page that show the view; at least one
	schema     map[string]any   // properties besides the title
	view       map[string]any   // the view record
	query      map[string]any   // nil lists every row ungrouped
	rows       []map[string]any // properties of each row
	rowContent []string         // content of every row
	blocks     map[string]any   // further blocks
}

func (p collectionPage) marshal(t *testing.T) json.RawMessage {
	t.Helper()
	blocks := map[string]any{}
	content := []string{}
	for i := 0; i < max(p.embeds, 1); i++ {
		id := hardeningID('b', i)
		content = append(content, id)
		blocks[id] = map[string]any{"id": id, "type": "collection_view", "collection_id": collectionPageCollectionID, "view_ids": []string{collectionPageViewID}}
	}
	for i, properties := range p.rows {
		id := hardeningID('c', i)
		blocks[id] = map[string]any{"id": id, "type": "page", "properties": properties, "content": p.rowContent}
	}
	for id, blk := range p.blocks {
		blocks[id] = blk
	}
	blocks[collectionPageRootID] = map[string]any{"id": collectionPageRootID, "type": "page", "content": content}
	schema := map[string]any{"title": map[string]any{"name": "Name", "type": "title"}}
	for key, value := range p.schema {
		schema[key] = value
	}
	view := map[string]any{"id": collectionPageViewID}
	for key, value := range p.view {
		view[key] = value
	}
	query := p.query
	if query == nil {
		query = map[string]any{"collection_group_results": map[string]any{"blockIds": collectionPageRowIDs(len(p.rows))}}
	}
	return marshalRecordMapObject(t, map[string]any{
		"block":            blocks,
		"collection":       map[string]any{collectionPageCollectionID: map[string]any{"id": collectionPageCollectionID, "schema": schema}},
		"collection_view":  map[string]any{collectionPageViewID: view},
		"collection_query": map[string]any{collectionPageCollectionID: map[string]any{collectionPageViewID: query}},
	})
}

// collectionPageRowIDs returns the IDs of the first n rows of a collectionPage.
func collectionPageRowIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = hardeningID('c', i)
	}
	return ids
}

// largeEmptyNumber is the value of a number cell that takes size bytes to
// read and shows nothing.
func largeEmptyNumber(size int) []any {
	parts := make([]any, 0, size/64)
	for range size / 64 {
		parts = append(parts, []any{strings.Repeat(" ", 64)})
	}
	return parts
}

// A cell of "a,a,a,…" names a value every two bytes, and each value becomes a
// pill or a file label of some hundred bytes. A cell shows a bounded number of
// them. Other cells show their text as it is.
func TestCollectionCellsShowABoundedNumberOfValues(t *testing.T) {
	const values = 200_000
	text := strings.Repeat("a,", values)
	numbers := make([]any, values)
	for i := range numbers {
		numbers[i] = 1
	}
	for _, tc := range []struct {
		name   string
		schema map[string]any
		value  any
		list   bool // the cell shows one element for each value
	}{
		{"multi_select", map[string]any{"name": "P", "type": "multi_select"}, [][]any{{text}}, true},
		{"file", map[string]any{"name": "P", "type": "file"}, [][]any{{text}}, true},
		{"rollup", map[string]any{"name": "P", "type": "rollup", "result_type": "number"}, numbers, true},
		{"person", map[string]any{"name": "P", "type": "person"}, [][]any{{text}}, false},
		{"relation", map[string]any{"name": "P", "type": "relation"}, [][]any{{text}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := collectionPage{
				schema: map[string]any{"p": tc.schema},
				view:   map[string]any{"type": "table", "format": map[string]any{"table_properties": []any{map[string]any{"property": "p", "visible": true}}}},
				rows:   []map[string]any{{"title": [][]any{{"Row"}}, "p": tc.value}},
			}.marshal(t)
			out, err := RenderPage(RenderInput{RecordMap: data, PageID: collectionPageRootID, MaxOutputBytes: -1})
			if err != nil {
				t.Fatal(err)
			}
			limit := 4 * len(data)
			if tc.list {
				limit = 512 * maxCollectionCellValues
			}
			if len(out) > limit {
				t.Errorf("a cell of %d values rendered to %d bytes, want at most %d", values, len(out), limit)
			}
		})
	}
}

// Rows grouped by a multi_select property form a group for each of their
// labels, so the labels of one cell bound the groups it can make.
func TestDerivedGroupsAreBoundedByTheValuesOfACell(t *testing.T) {
	const labels = 100_000
	var tags strings.Builder
	for i := range labels {
		fmt.Fprintf(&tags, "%x,", i)
	}
	data := collectionPage{
		schema: map[string]any{"tags": map[string]any{"name": "Tags", "type": "multi_select"}},
		view: map[string]any{"type": "list", "format": map[string]any{
			"collection_group_by": map[string]any{"property": "tags", "type": "multi_select"},
			"list_properties":     []any{map[string]any{"property": "title", "visible": true}},
		}},
		rows: []map[string]any{{"title": [][]any{{"Row"}}, "tags": [][]any{{tags.String()}}}},
	}.marshal(t)
	out, err := RenderPage(RenderInput{RecordMap: data, PageID: collectionPageRootID, MaxOutputBytes: -1})
	if err != nil {
		t.Fatal(err)
	}
	groups := strings.Count(out, `<span class="notion-collection-group__label">`)
	if groups == 0 || groups > maxCollectionCellValues {
		t.Errorf("one row with %d labels made %d groups, want between 1 and %d", labels, groups, maxCollectionCellValues)
	}
}

// A card whose cover is the first image of its page searches the content of
// the page. Cards that share a long list of content would each search it again.
func TestCollectionCoverSearchIsBoundedAcrossCards(t *testing.T) {
	const cards = 1000
	shared := block{ID: hardeningID('f', 1), Type: "text"}
	for i := range maxCoverSearchChildren {
		shared.Content = append(shared.Content, hardeningID('9', i))
	}
	rm := recordMap{Block: map[string]block{shared.ID: shared}, scratch: &renderScratch{}}
	for i := range cards {
		row := block{ID: hardeningID('c', i), Type: "page", Content: []string{shared.ID}}
		collectionCoverHTML(rm, row, RenderInput{}, map[string]any{"type": "page_content"})
	}
	// Each card past the limit still counts the one block it stops at.
	if got, limit := rm.scratch.coverSearch, maxCoverSearchPerPage+cards; got > limit {
		t.Errorf("%d cards looked at %d blocks, want at most %d", cards, got, limit)
	}
}

// The row budget counts a row once for each block that shows its view, so a
// board must not show the cards of a column again when the view lists the
// column again.
func TestBoardShowsARepeatedColumnOnce(t *testing.T) {
	const rows = 4
	column := map[string]any{"value": map[string]any{"type": "select", "value": "A"}}
	columns := make([]any, 2000)
	for i := range columns {
		columns[i] = column
	}
	page := collectionPage{
		schema: map[string]any{"status": map[string]any{"name": "Status", "type": "select"}},
		view: map[string]any{"type": "board", "format": map[string]any{
			"board_columns_by": map[string]any{"property": "status", "type": "select"},
		}},
		query: map[string]any{
			"board_columns":            map[string]any{"results": columns},
			"results:select:A":         map[string]any{"blockIds": collectionPageRowIDs(rows)},
			"collection_group_results": map[string]any{"blockIds": collectionPageRowIDs(rows)},
		},
	}
	for range rows {
		page.rows = append(page.rows, map[string]any{"title": [][]any{{"Row"}}, "status": [][]any{{"A"}}})
	}
	out, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID})
	if err != nil {
		t.Fatal(err)
	}
	if cards := strings.Count(out, `<article class="notion-collection-card`); cards != rows {
		t.Errorf("the board shows %d cards for %d rows", cards, rows)
	}
}

// Likewise for a group that the view lists again when the groups are derived
// from the rows.
func TestDerivedGroupsShowARepeatedGroupOnce(t *testing.T) {
	const rows = 4
	group := map[string]any{"property": "status", "value": map[string]any{"type": "select", "value": "A"}}
	groups := make([]any, 1000)
	for i := range groups {
		groups[i] = group
	}
	page := collectionPage{
		schema: map[string]any{"status": map[string]any{"name": "Status", "type": "select"}},
		view: map[string]any{"type": "list", "format": map[string]any{
			"collection_group_by": map[string]any{"property": "status", "type": "select"},
			"collection_groups":   groups,
		}},
	}
	for range rows {
		page.rows = append(page.rows, map[string]any{"title": [][]any{{"Row"}}, "status": [][]any{{"A"}}})
	}
	out, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID})
	if err != nil {
		t.Fatal(err)
	}
	if shown := strings.Count(out, `<article class="notion-collection-list__item">`); shown != rows {
		t.Errorf("the list shows %d items for %d rows", shown, rows)
	}
}

// A row with several labels is shown in the group of each label, so the row
// budget has to count it once for each.
func TestRowsInSeveralGroupsAreChargedToTheRowBudget(t *testing.T) {
	const rows, labels = 8, 1000
	var tags strings.Builder
	for i := range labels {
		fmt.Fprintf(&tags, "%x,", i)
	}
	page := collectionPage{
		schema: map[string]any{"tags": map[string]any{"name": "Tags", "type": "multi_select"}},
		view: map[string]any{"type": "list", "format": map[string]any{
			"collection_group_by": map[string]any{"property": "tags", "type": "multi_select"},
			"list_properties":     []any{map[string]any{"property": "tags", "visible": false}},
		}},
	}
	for range rows {
		page.rows = append(page.rows, map[string]any{"title": [][]any{{"Row"}}, "tags": [][]any{{tags.String()}}})
	}
	data := page.marshal(t)
	out, err := RenderPage(RenderInput{RecordMap: data, PageID: collectionPageRootID})
	if err != nil {
		t.Fatal(err)
	}
	var rm recordMap
	if err := json.Unmarshal(data, &rm); err != nil {
		t.Fatal(err)
	}
	shown, budget := strings.Count(out, `<article class="notion-collection-list__item">`), collectionRowRenderBudget(rm)
	if shown == 0 || shown > budget {
		t.Errorf("%d rows are shown %d times, want between 1 and the row budget of %d", rows, shown, budget)
	}
}

// A cell that shows nothing still takes its length to read, each time its row
// is shown. The work budget stops a page that shows such a row again and again.
func TestCollectionCellsAreChargedToTheWorkBudget(t *testing.T) {
	data := collectionPage{
		embeds: 1200,
		schema: map[string]any{"large": map[string]any{"name": "Large", "type": "number"}},
		view:   map[string]any{"type": "list", "format": map[string]any{"list_properties": []any{map[string]any{"property": "large", "visible": true}}}},
		rows:   []map[string]any{{"title": [][]any{{"Row"}}, "large": largeEmptyNumber(64 << 10)}},
	}.marshal(t)
	var err error
	allocated := allocatedBytes(func() {
		_, err = RenderPage(RenderInput{RecordMap: data, PageID: collectionPageRootID})
	})
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("err = %v, want ErrOutputTooLarge once the row was read more often than the work budget allows", err)
	}
	if allocated > 256<<20 {
		t.Errorf("rendering allocated %d MiB for a record map of %d KiB", allocated>>20, len(data)>>10)
	}
}

// Many old keys of the form "results:<type>:map[…]" stand for one current key.
// Their rows are joined once, not once more for every key.
func TestCollectionQueryJoinsLegacyKeysOnce(t *testing.T) {
	const keys = 10_000
	var b strings.Builder
	b.WriteString(`{`)
	for i := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"results:person:map[%x]":{"blockIds":["%x"]}`, i, i)
	}
	b.WriteString(`}`)
	var query collectionQuery
	var err error
	allocated := allocatedBytes(func() { err = json.Unmarshal([]byte(b.String()), &query) })
	if err != nil {
		t.Fatal(err)
	}
	if got := len(query.Results["results:person:uncategorized"].BlockIDs); got != keys {
		t.Errorf("joined rows = %d, want %d", got, keys)
	}
	if allocated > 64<<20 {
		t.Errorf("parsing %d keys allocated %d MiB", keys, allocated>>20)
	}
}

// Dates at the edges of what the parsers accept must not stretch a view: the
// timeline shows at most 120 days and the calendar one bucket for each row.
func TestDateViewsBoundTheirOutputForExtremeDates(t *testing.T) {
	dateRange := func(start, end string) [][]any {
		return [][]any{{"‣", [][]any{{"d", map[string]any{"type": "daterange", "start_date": start, "end_date": end}}}}}
	}
	for _, viewType := range []string{"timeline", "calendar"} {
		page := collectionPage{
			schema: map[string]any{"when": map[string]any{"name": "When", "type": "date"}},
			view:   map[string]any{"type": viewType, "format": map[string]any{viewType + "_by": "when"}},
		}
		dates := [][2]string{{"0000-01-01", "9999-12-31"}, {"9999-12-31", "0000-01-01"}, {"2026-01-01", "2026-04-30"}, {"2026-01-01", "2026-05-01"}, {"2026-02-30", "2026-02-31"}, {"0000-00-00", ""}}
		for i := range 600 {
			pair := dates[i%len(dates)]
			page.rows = append(page.rows, map[string]any{"title": [][]any{{"Row"}}, "when": dateRange(pair[0], pair[1])})
		}
		data := page.marshal(t)
		out, err := RenderPage(RenderInput{RecordMap: data, PageID: collectionPageRootID})
		if err != nil {
			t.Fatalf("%s: %v", viewType, err)
		}
		if len(out) > 8*len(data) {
			t.Errorf("%s: %d bytes of output from %d bytes of record map", viewType, len(out), len(data))
		}
	}
	axisDays := func(end string) int {
		out, err := RenderPage(RenderInput{PageID: collectionPageRootID, RecordMap: collectionPage{
			schema: map[string]any{"when": map[string]any{"name": "When", "type": "date"}},
			view:   map[string]any{"type": "timeline", "format": map[string]any{"timeline_by": "when"}},
			rows:   []map[string]any{{"title": [][]any{{"Row"}}, "when": dateRange("2026-01-01", end)}},
		}.marshal(t)})
		if err != nil {
			t.Fatal(err)
		}
		_, axis, _ := strings.Cut(out, `<div class="notion-collection-timeline__axis"`)
		axis, _, _ = strings.Cut(axis, `</div>`)
		return strings.Count(axis, "<span>")
	}
	if days := axisDays("2026-04-30"); days != 120 {
		t.Errorf("the axis of a timeline of 120 days has %d days", days)
	}
	if days := axisDays("2026-05-01"); days != 0 {
		t.Errorf("the axis of a timeline of 121 days has %d days, want no axis", days)
	}
}

func TestRepeatedViewAndSchemaWorkIsBounded(t *testing.T) {
	for _, which := range []string{"view", "schema", "query"} {
		t.Run(which, func(t *testing.T) {
			page := collectionPage{embeds: 200, view: map[string]any{"type": "table"}, schema: map[string]any{}}
			switch which {
			case "view":
				specs := make([]any, 4000)
				for i := range specs {
					specs[i] = map[string]any{"visible": false, "property": "title"}
				}
				page.view["format"] = map[string]any{"table_properties": specs}
			case "schema":
				page.schema["long"] = map[string]any{"type": "text", "name": strings.Repeat(" ", 100000)}
			case "query":
				page.view["type"] = "board"
				page.query = map[string]any{"board_columns": map[string]any{"results": []any{groupOf("select", strings.Repeat("x", 100000))}}}
			}
			_, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID, MaxOutputBytes: -1})
			if !errors.Is(err, ErrOutputTooLarge) {
				t.Error(err)
			}
		})
	}
}

func TestRepeatedHiddenGroupingValueIsCharged(t *testing.T) {
	page := collectionPage{embeds: 100, schema: map[string]any{"tags": map[string]any{"type": "select"}}, view: map[string]any{"type": "list", "format": map[string]any{"collection_group_by": map[string]any{"property": "tags"}, "list_properties": []any{map[string]any{"property": "title"}}}}, rows: []map[string]any{{"tags": largeEmptyNumber(128 << 10)}}}
	_, err := RenderPage(RenderInput{PageID: collectionPageRootID, RecordMap: page.marshal(t)})
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Error(err)
	}
}
