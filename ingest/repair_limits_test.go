package ingest

import (
	"fmt"
	"strings"
	"testing"
)

// Repair looks at every database block of the record map, also at those the
// page does not show, and at each of their views. Text of any length in the
// place of the collection ID must not be copied for every view.
func TestFetchSnapshotDoesNotCopyALongCollectionIDForEveryView(t *testing.T) {
	const idLen, views = 512 << 10, 100000
	const strayKey = "44444444-4444-4444-4444-444444444444"
	viewIDs := make([]any, views)
	for i := range viewIDs {
		viewIDs[i] = fmt.Sprintf("%x", i)
	}
	notion := newFakeNotion(t)
	notion.page(map[string]any{
		limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"properties": map[string]any{"title": []any{[]any{"Page"}}}}),
		strayKey:     boxedBlock(strayKey, "collection_view", map[string]any{"collection_id": strings.Repeat("c", idLen), "view_ids": viewIDs}),
	}, nil)
	var err error
	allocated := allocatedBytes(func() { _, err = notion.fetch(RequestLimits{}) })
	if err != nil {
		t.Fatal(err)
	}
	if allocated > 256<<20 {
		t.Errorf("a page of %d KiB made the fetch allocate %d MiB", notion.responseBytes.Load()>>10, allocated>>20)
	}
}

// For a database that the page shows, every view is queried and every failed
// view is reported. Neither the requests nor the reports may repeat text of
// any length that stands in the place of the collection ID.
func TestFetchSnapshotDoesNotSendALongCollectionIDForEveryView(t *testing.T) {
	const idLen, views = 1 << 20, 100
	const databaseKey = "55555555-5555-5555-5555-555555555555"
	collectionID := strings.Repeat("c", idLen)
	viewIDs, viewRecords := manyViews(views)
	notion := newFakeNotion(t)
	notion.page(map[string]any{
		limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"content": []any{databaseKey}}),
		databaseKey:  boxedBlock(databaseKey, "collection_view", map[string]any{"collection_id": collectionID, "view_ids": viewIDs}),
	}, map[string]any{
		"collection":      map[string]any{collectionID: map[string]any{"value": map[string]any{"id": collectionID}}},
		"collection_view": viewRecords,
	})
	// A query that fails costs its view an error message.
	notion.handlers["queryCollection"] = func(map[string]any) any { return `[]` }
	snapshot, err := notion.fetch(RequestLimits{})
	if err != nil {
		t.Fatal(err)
	}
	messages := 0
	for _, item := range snapshot.Errors {
		messages += len(item.Message)
	}
	if received, sent := notion.requestBytes.Load(), notion.responseBytes.Load(); received > sent || int64(messages) > sent {
		t.Errorf("a page of %d KiB made the fetch send %d KiB of requests and return %d KiB of error messages", sent>>10, received>>10, messages>>10)
	}
}
