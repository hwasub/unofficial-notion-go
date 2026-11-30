package notion

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStorageScrubsEmbeddedNotionCredentialsWithoutChangingExternalLinks(t *testing.T) {
	const signed = "https://file.notion.com/f/f/space/file/image.png?signature=secret"
	const external = "https://example.com/resource?token=keep"
	raw, _ := json.Marshal(map[string]any{"block": map[string]any{"page": map[string]any{"format": map[string]any{"page_cover": signed}, "properties": map[string]any{"source": [][]string{{signed}}, "title": [][]string{{external}}}}}})
	snapshot := &Snapshot{Page: PageSnapshot{RecordMap: raw}, Assets: []AssetSnapshot{{Source: signed, SignedURL: signed}}}
	clean, err := ScrubSnapshotForStorage(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(clean)
	if strings.Contains(string(encoded), "secret") || clean.Assets[0].Source != "attachment:file:image.png" || !strings.Contains(string(clean.Page.RecordMap), external) {
		t.Fatalf("invalid scrub: %s", encoded)
	}
	if !strings.Contains(string(snapshot.Page.RecordMap), "secret") {
		t.Fatal("mutated input")
	}
	if got := safeExternalImageURL(signed); got != "" {
		t.Fatalf("signed Notion URL treated as external: %q", got)
	}
	if got := assetAliasURL(RenderInput{AssetURLs: map[string]string{"attachment:file:image.png": "https://cdn.example/image.png"}}, signed); got != "https://cdn.example/image.png" {
		t.Fatalf("stable mapping lost: %q", got)
	}
}

func TestCollectionExplicitCoverAndOptionContracts(t *testing.T) {
	const root = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const imageID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	row := block{ID: root, Content: []string{imageID}}
	rm := recordMap{Block: map[string]block{imageID: {ID: imageID, Type: "image"}}}
	input := RenderInput{AssetURLs: map[string]string{imageID: "https://cdn.example/image.png"}}
	for _, kind := range []string{"page_content", "page_content_first"} {
		if got := collectionCoverHTML(rm, row, input, map[string]any{"type": kind}); !strings.Contains(got, "https://cdn.example/image.png") {
			t.Fatalf("missing %s cover: %s", kind, got)
		}
	}
	if got := collectionCoverHTML(rm, row, input, map[string]any{"type": "none"}); got != "" {
		t.Fatal("none cover rendered")
	}
	for _, fixture := range []struct {
		options string
		ghost   bool
	}{{``, true}, {`,"options":[]`, false}, {`,"options":[{"value":"Valid"}]`, false}} {
		var schema collectionProperty
		if err := json.Unmarshal([]byte(`{"type":"multi_select"`+fixture.options+`}`), &schema); err != nil {
			t.Fatal(err)
		}
		got := renderCollectionPills([]string{"Valid", "Ghost"}, schema)
		if strings.Contains(got, "Ghost") != fixture.ghost {
			t.Fatalf("options %s: %s", fixture.options, got)
		}
	}
}

func TestCollectionHiddenTitlesForSingleAndMultipleViews(t *testing.T) {
	const root = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	for _, multiple := range []bool{false, true} {
		views := []string{"v1"}
		if multiple {
			views = append(views, "v2")
		}
		raw := marshalRecordMapObject(t, map[string]any{
			"block":           map[string]any{root: map[string]any{"id": root, "type": "collection_view", "collection_id": "c", "view_ids": views, "format": map[string]any{"hide_inline_collection_name": true}}},
			"collection":      map[string]any{"c": map[string]any{"id": "c", "name": [][]string{{"Hidden title"}}}},
			"collection_view": map[string]any{"v1": map[string]any{"id": "v1", "type": "gallery"}, "v2": map[string]any{"id": "v2", "type": "table"}},
		})
		html, err := RenderPage(RenderInput{RecordMap: raw, PageID: root})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(html, "Hidden title") {
			t.Fatalf("hidden title rendered: %s", html)
		}
	}
}

func TestRenderImageAuthorAltText(t *testing.T) {
	const rootID = "11111111-1111-4111-8111-111111111111"
	const imageID = "22222222-2222-4222-8222-222222222222"
	for _, tc := range []struct{ name, source, alt, caption, want string }{
		{"local", "attachment:image-id:image.png", "Notion image", "Separate caption", "Notion image"},
		{"external", "https://images.unsplash.com/photo-1500530855697-b586d89ba3ee", "External image", "", "External image"},
		{"caption fallback", "https://example.com/picture.png", "", "Caption", "Caption"},
		{"filename fallback", "https://example.com/picture.png", "", "", "picture.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recordMap := marshalRecordMap(t, map[string]any{
				rootID:  map[string]any{"id": rootID, "type": "page", "content": []string{imageID}},
				imageID: map[string]any{"id": imageID, "type": "image", "properties": map[string]any{"source": [][]string{{tc.source}}, "alt_text": [][]string{{tc.alt}}, "caption": [][]string{{tc.caption}}}},
			})
			input := RenderInput{RecordMap: recordMap, PageID: rootID}
			if tc.name == "local" {
				input.AssetURLs = map[string]string{imageID: "/local.png"}
			}
			html, err := RenderPage(input)
			if err != nil {
				t.Fatal(err)
			}
			assertContains(t, html, `alt="`+tc.want+`"`)
			if tc.caption != "" {
				assertContains(t, html, "<figcaption>"+tc.caption+"</figcaption>")
			}
		})
	}
}
