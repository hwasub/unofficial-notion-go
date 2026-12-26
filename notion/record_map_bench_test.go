package notion

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func BenchmarkPageSnapshot(b *testing.B) {
	const rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	content := make([]string, 1024)
	blocks := make(map[string]any, len(content)+1)
	title := []any{[]any{strings.Repeat("A line of text. ", 16)}}
	props := map[string]any{"title": title}
	for i := range content {
		id := fmt.Sprintf("bbbbbbbb-bbbb-bbbb-bbbb-%012x", i)
		content[i] = id
		blocks[id] = map[string]any{"type": "text", "id": id, "properties": props, "parent_id": rootID}
	}
	blocks[rootID] = map[string]any{"type": "page", "id": rootID, "content": content, "properties": props}
	raw, err := json.Marshal(map[string]any{"block": blocks})
	if err != nil {
		b.Fatal(err)
	}
	snapshot := &Snapshot{SchemaVersion: SnapshotSchemaVersion, RootPageID: rootID, Page: PageSnapshot{PageID: rootID, RecordMap: raw}}
	b.Run("validate", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if err := ValidateSnapshot(snapshot, rootID); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("scrub", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ScrubSnapshotForStorage(snapshot); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("render", func(b *testing.B) {
		b.ReportAllocs()
		input := RenderInput{RecordMap: raw, PageID: rootID}
		for b.Loop() {
			if _, err := RenderPage(input); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("plain_segment", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if richText(title) == "" {
				b.Fatal("empty text")
			}
		}
	})
}
