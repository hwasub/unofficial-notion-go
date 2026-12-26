package notion

import (
	"strings"
	"testing"
)

func TestMappedCoverUsesOnlyItsOwnPosition(t *testing.T) {
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	for _, tc := range []struct {
		name     string
		cover    any
		position float64
		style    string
	}{
		{"removed", nil, 0.42, ""},
		{"blank", "  ", 0.42, ""},
		{"malformed", map[string]any{"src": "stale"}, 0.42, ""},
		{"original", "/images/cover.jpg", 0.42, "58.00%"},
		{"top", "https://example.org/cover.jpg", 1, "0.00%"},
		{"bottom", "https://example.org/cover.jpg", 0, "100.00%"},
		{"outside", "https://example.org/cover.jpg", 1.25, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			format := map[string]any{"page_cover_position": tc.position}
			if tc.cover != nil {
				format["page_cover"] = tc.cover
			}
			raw := marshalRecordMap(t, map[string]any{id: map[string]any{"id": id, "type": "page", "format": format}})
			got, err := RenderPage(RenderInput{PageID: id, RecordMap: raw, AssetURLs: map[string]string{id: "/media/fallback.jpg"}})
			if err != nil {
				t.Fatal(err)
			}
			assertContains(t, got, `src="/media/fallback.jpg"`)
			if tc.style != "" {
				assertContains(t, got, "--notion-cover-position-y:"+tc.style)
			} else if strings.Contains(got, "--notion-cover-position-y") {
				t.Fatalf("unexpected cover position %s", got)
			}
		})
	}
}

func TestIgnoreMalformedPageAndTabTitles(t *testing.T) {
	const (
		root  = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		child = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		tabs  = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		bad   = "dddddddd-dddd-dddd-dddd-dddddddddddd"
		good  = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
	)
	for _, title := range []any{"stale", 7, map[string]any{"unexpected": "stale"}, []any{map[string]any{"text": "stale"}}} {
		props := map[string]any{"title": title}
		raw := marshalRecordMap(t, map[string]any{
			root:  map[string]any{"id": root, "type": "page", "properties": props, "content": []string{child, tabs}},
			child: map[string]any{"id": child, "type": "page", "properties": props, "parent_id": root},
			tabs:  map[string]any{"id": tabs, "type": "tab", "content": []string{bad, good}},
			bad:   map[string]any{"id": bad, "type": "tab", "properties": props},
			good:  map[string]any{"id": good, "type": "tab", "properties": map[string]any{"title": [][]any{{"Plan & schedule"}}}},
		})
		got, err := RenderPage(RenderInput{RecordMap: raw, PageID: root, PagePaths: map[string]string{child: child}, ResourceSlug: "guide"})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "stale") || strings.Contains(got, "notion-page-title") {
			t.Fatalf("rendered invalid page title %s", got)
		}
		for _, want := range []string{">Tab 1</span>", ">Plan &amp; schedule</span>", "Untitled"} {
			assertContains(t, got, want)
		}
		links, err := DirectSubpageLinks(raw, root)
		if err != nil || len(links) != 1 || links[0].Title != "Page" {
			t.Fatalf("links=%#v err=%v", links, err)
		}
	}
}

func TestDecoratedParagraphSpacingAndNewlines(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"  Hello & goodbye  ", "Hello &amp; goodbye"},
		{"  A < B\n\n<em>\n", "A &lt; B<br><br>&lt;em&gt;<br>"},
		{"\t\n한글\n", "<br>한글<br>"},
	} {
		got := richText([]any{[]any{tc.text}})
		if got != tc.want {
			t.Errorf("richText(%q)=%q, want %q", tc.text, got, tc.want)
		}
	}
}
