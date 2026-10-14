package notion

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func hardeningID(prefix byte, n int) string {
	return fmt.Sprintf("%c%07x-0000-4000-8000-%012x", prefix, n, n)
}

func TestRenderPageBoundsRowsOfRepeatedlyEmbeddedViews(t *testing.T) {
	const (
		rootID       = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		collectionID = "dddddddd-dddd-dddd-dddd-dddddddddddd"
		viewID       = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
		embeds       = 300
		rows         = 200
	)
	blocks := map[string]any{}
	content := []string{}
	for i := 0; i < embeds; i++ {
		id := hardeningID('b', i)
		content = append(content, id)
		blocks[id] = map[string]any{"id": id, "type": "collection_view", "collection_id": collectionID, "view_ids": []string{viewID}}
	}
	rowIDs := []string{}
	for i := 0; i < rows; i++ {
		id := hardeningID('c', i)
		rowIDs = append(rowIDs, id)
		blocks[id] = map[string]any{"id": id, "type": "page", "properties": map[string]any{"title": [][]any{{"Row"}}}}
	}
	blocks[rootID] = map[string]any{"id": rootID, "type": "page", "content": content}
	recordMap := marshalRecordMapObject(t, map[string]any{
		"block":           blocks,
		"collection":      map[string]any{collectionID: map[string]any{"id": collectionID, "schema": map[string]any{"title": map[string]any{"name": "Name", "type": "title"}}}},
		"collection_view": map[string]any{viewID: map[string]any{"id": viewID, "type": "table"}},
		"collection_query": map[string]any{collectionID: map[string]any{viewID: map[string]any{
			"collection_group_results": map[string]any{"blockIds": rowIDs},
		}}},
	})

	html, err := RenderPage(RenderInput{RecordMap: recordMap, PageID: rootID, MaxOutputBytes: -1})
	if err != nil {
		t.Fatal(err)
	}
	budget := 8*rows + 1024
	if got := strings.Count(html, "<tr>") - strings.Count(html, "<thead><tr>"); got > budget {
		t.Fatalf("rendered rows = %d, want at most the row budget %d (unbounded would be %d)", got, budget, embeds*rows)
	}
	if got := strings.Count(html, "<tr>"); got < rows {
		t.Fatalf("rendered rows = %d, want at least one full view of %d", got, rows)
	}
}

func TestRenderPageStopsAtMaxOutputBytesWhileRendering(t *testing.T) {
	const rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	blocks := map[string]any{}
	content := []string{}
	for i := 0; i < 2000; i++ {
		id := hardeningID('b', i)
		content = append(content, id)
		blocks[id] = map[string]any{"id": id, "type": "text", "properties": map[string]any{"title": [][]any{{strings.Repeat("x", 1000)}}}}
	}
	blocks[rootID] = map[string]any{"id": rootID, "type": "page", "content": content}
	recordMap := marshalRecordMapObject(t, map[string]any{"block": blocks})

	if _, err := RenderPage(RenderInput{RecordMap: recordMap, PageID: rootID, MaxOutputBytes: 10_000}); !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("err = %v, want ErrOutputTooLarge", err)
	}

	var out strings.Builder
	state := &renderState{blocks: 1 << 20, rows: 1 << 20, out: &out, maxOutput: 10_000}
	visited := 0
	for state.withinOutput() && state.blocks > 0 {
		out.WriteString(strings.Repeat("x", 1000))
		visited++
	}
	if visited > 11 || !state.overflow {
		t.Fatalf("rendering continued for %d blocks past a 10 kB cap (overflow=%v)", visited, state.overflow)
	}
}

func TestRenderPageBuildsTableOfContentsOnceWithinTheDepthCap(t *testing.T) {
	const rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	blocks := map[string]any{}
	content := []string{}
	for i := 0; i < 3; i++ {
		id := hardeningID('t', i)
		content = append(content, id)
		blocks[id] = map[string]any{"id": id, "type": "table_of_contents"}
	}
	shallowID := hardeningID('h', 0)
	content = append(content, shallowID)
	blocks[shallowID] = map[string]any{"id": shallowID, "type": "header", "properties": map[string]any{"title": [][]any{{"Shallow"}}}}

	parent := ""
	for depth := 0; depth <= maxRenderDepth+1; depth++ {
		id := hardeningID('n', depth)
		blocks[id] = map[string]any{"id": id, "type": "toggle", "properties": map[string]any{"title": [][]any{{"Toggle"}}}}
		if parent == "" {
			content = append(content, id)
		} else {
			blocks[parent].(map[string]any)["content"] = []string{id}
		}
		parent = id
	}
	deepID := hardeningID('h', 1)
	blocks[deepID] = map[string]any{"id": deepID, "type": "header", "properties": map[string]any{"title": [][]any{{"Too deep"}}}}
	blocks[parent].(map[string]any)["content"] = []string{deepID}
	blocks[rootID] = map[string]any{"id": rootID, "type": "page", "content": content}

	html, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, map[string]any{"block": blocks}), PageID: rootID})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(html, `<nav class="notion-toc">`); got != 3 {
		t.Fatalf("table of contents blocks = %d, want 3", got)
	}
	if got := strings.Count(html, ">Shallow</a>"); got != 3 {
		t.Fatalf("shallow heading entries = %d, want one per table of contents", got)
	}
	if strings.Contains(html, "Too deep") {
		t.Fatal("heading beyond the render depth cap appears in the output")
	}
}

func TestCollectionQueryPrefersNestedGroupResults(t *testing.T) {
	data := []byte(`{"blockIds":["legacy"],"aggregationResults":[{"type":"number","value":1}],"collection_group_results":{"blockIds":["nested"]},"results:status:Done":{"blockIds":["done"]}}`)
	for i := 0; i < 50; i++ {
		var q collectionQuery
		if err := q.UnmarshalJSON(data); err != nil {
			t.Fatal(err)
		}
		if len(q.CollectionGroupResults.BlockIDs) != 1 || q.CollectionGroupResults.BlockIDs[0] != "nested" {
			t.Fatalf("block IDs = %v, want the nested collection_group_results", q.CollectionGroupResults.BlockIDs)
		}
		if len(q.CollectionGroupResults.AggregationResults) != 1 || len(q.Results["results:status:Done"].BlockIDs) != 1 {
			t.Fatalf("query = %+v, want the legacy aggregation to fill the empty field and grouped results kept", q)
		}
	}
	var legacy collectionQuery
	if err := legacy.UnmarshalJSON([]byte(`{"blockIds":["legacy"]}`)); err != nil || len(legacy.CollectionGroupResults.BlockIDs) != 1 {
		t.Fatalf("legacy-only query = %+v (%v), want its blockIds", legacy, err)
	}
}
