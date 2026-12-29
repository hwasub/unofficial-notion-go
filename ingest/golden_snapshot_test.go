package ingest_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hwasub/unofficial-notion-go/ingest"
	"github.com/hwasub/unofficial-notion-go/notion"
)

func TestReferencePagesWithoutCRDT(t *testing.T) {
	files, err := filepath.Glob("../notion/testdata/reference/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden pages: %v", err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var fixture struct {
				PageID    string          `json:"page_id"`
				RecordMap json.RawMessage `json:"record_map"`
			}
			if err := json.Unmarshal(raw, &fixture); err != nil {
				t.Fatal(err)
			}
			var records map[string]any
			decoder := json.NewDecoder(bytes.NewReader(fixture.RecordMap))
			decoder.UseNumber()
			if err := decoder.Decode(&records); err != nil {
				t.Fatal(err)
			}
			// Keep the metadata removal check independent of the public fixtures.
			for _, entry := range records["block"].(map[string]any) {
				b := entry.(map[string]any)
				b["crdt_data"] = "synthetic"
				b["crdt_format_version"] = 1
			}
			normalized, err := json.Marshal(ingest.NormalizeRecordMap(records))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(normalized, []byte(`"crdt_data":`)) || bytes.Contains(normalized, []byte(`"crdt_format_version":`)) {
				t.Error("snapshot still contains CRDT metadata")
			}
			render := func(data json.RawMessage) string {
				html, err := notion.RenderPage(notion.RenderInput{RecordMap: data, PageID: fixture.PageID})
				if err != nil {
					t.Fatal(err)
				}
				return html
			}
			if render(fixture.RecordMap) != render(normalized) {
				t.Error("normalization changed rendered HTML")
			}
		})
	}
}
