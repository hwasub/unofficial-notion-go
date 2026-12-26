package notion

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// renderSecurityBlock renders one block on a page with a small output limit.
func renderSecurityBlock(t *testing.T, blk map[string]any, extra map[string]any) string {
	t.Helper()
	html, err := renderSecurityPage(t, blk, extra, 0)
	if err != nil {
		t.Fatal(err)
	}
	return html
}

func renderSecurityPage(t *testing.T, blk map[string]any, extra map[string]any, maxOutput int) (string, error) {
	t.Helper()
	pageID, blockID := hardeningID('a', 1), hardeningID('b', 1)
	blk["id"] = blockID
	blocks := map[string]any{
		pageID:  map[string]any{"id": pageID, "type": "page", "content": []any{blockID}},
		blockID: blk,
	}
	for id, value := range extra {
		blocks[id] = value
	}
	return RenderPage(RenderInput{RecordMap: marshalRecordMap(t, blocks), PageID: pageID, MaxOutputBytes: maxOutput})
}

// within fails the test when run takes longer than limit.
func within(t *testing.T, limit time.Duration, run func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("still running after %s", limit)
	}
}

func TestSafeEmbedURLRejectsPathAndAuthorityTricks(t *testing.T) {
	for _, raw := range []string{
		"https://www.google.com/maps/embed/../../url?q=https://evil.example",
		"https://www.google.com/maps/embed/%2e%2e/%2E%2e/url?q=https://evil.example",
		"https://www.google.com/maps/embed/..%2f..%2furl?q=https://evil.example",
		"https://www.google.com/maps/embedded?pb=1",
		"https://player.vimeo.com/video/../anything",
		"https://www.figma.com/embed/../community",
		"https://miro.com/app/live-embed/../../login/x",
		"https://airtable.com/embed/../login",
		"https://codepen.io/user/embed/../../login",
		"https://drive.google.com/embeddedfolderview/../uc?export=download",
		"https://youtu.be/..",
		"https://www.youtube.com/watch?v=..",
		"https://open.spotify.com/track/..",
		"https://user:pass@player.vimeo.com/video/123",
		"https://player.vimeo.com:8443/video/123",
		"https://maps.google.com/url?q2=https://evil.example",
		"https://replit.com/login?goto=https://evil.example",
	} {
		if got := safeEmbedURL("embed", raw); got != "" {
			t.Errorf("safeEmbedURL(%q) = %q, want no frame", raw, got)
		}
	}
	for raw, want := range map[string]string{
		"https://www.google.com/maps/embed?pb=1":               "https://www.google.com/maps/embed?pb=1",
		"https://www.google.com/maps/embed/v1/place?q=x&key=k": "https://www.google.com/maps/embed/v1/place?q=x&key=k",
		"https://player.vimeo.com:443/video/123?h=ab":          "https://player.vimeo.com/video/123?h=ab",
		"http://player.vimeo.com/video/123":                    "https://player.vimeo.com/video/123",
		"https://replit.com/@user/demo":                        "https://replit.com/@user/demo?embed=true",
	} {
		if got := safeEmbedURL("embed", raw); got != want {
			t.Errorf("safeEmbedURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestRenderPageNeverPointsAuthorURLsAtTheHostSite(t *testing.T) {
	const path = "/logout"
	source := map[string]any{"source": []any{[]any{path}}, "title": []any{[]any{"label"}}}
	cases := map[string]map[string]any{
		"image":    {"type": "image", "properties": source},
		"video":    {"type": "video", "properties": source},
		"audio":    {"type": "audio", "properties": source},
		"file":     {"type": "file", "properties": source},
		"pdf":      {"type": "pdf", "properties": map[string]any{"source": []any{[]any{path + ".pdf"}}}},
		"bookmark": {"type": "bookmark", "properties": map[string]any{"link": []any{[]any{path}}}, "format": map[string]any{"bookmark_icon": path, "bookmark_cover": path}},
		"drive":    {"type": "drive", "format": map[string]any{"drive_properties": map[string]any{"url": path, "title": "x", "icon": path, "thumbnail": path}}},
		"object":   {"type": "external_object_instance", "format": map[string]any{"original_url": path}},
		"callout":  {"type": "callout", "properties": source, "format": map[string]any{"page_icon": path}},
		"unknown":  {"type": "unknown", "properties": source},
	}
	for name, blk := range cases {
		t.Run(name, func(t *testing.T) {
			html := renderSecurityBlock(t, blk, nil)
			for _, bad := range []string{`src="/`, `href="/`} {
				if strings.Contains(html, bad) {
					t.Errorf("author path became a same-site address: %s", html)
				}
			}
		})
	}
	if got := renderCollectionURL(path); strings.Contains(got, `href="/`) {
		t.Errorf("url property: %s", got)
	}
	if got := renderCollectionFiles([]any{[]any{"x", []any{[]any{"a", path}}}}, recordMap{}, RenderInput{}); strings.Contains(got, `href="/`) {
		t.Errorf("files property: %s", got)
	}
	if got := safeButtonURL(path); strings.HasPrefix(got, "/") {
		t.Errorf("button: %s", got)
	}
}

func TestRenderPageLoadsNoInsecureImages(t *testing.T) {
	const insecure = "http://tracker.example/pixel.png"
	for name, blk := range map[string]map[string]any{
		"icon":     {"type": "callout", "properties": map[string]any{"title": []any{[]any{"x"}}}, "format": map[string]any{"page_icon": insecure}},
		"bookmark": {"type": "bookmark", "properties": map[string]any{"link": []any{[]any{"https://example.com"}}}, "format": map[string]any{"bookmark_icon": insecure, "bookmark_cover": insecure}},
	} {
		if html := renderSecurityBlock(t, blk, nil); strings.Contains(html, `src="http:`) {
			t.Errorf("%s: %s", name, html)
		}
	}
}

func TestRenderPageBoundsRepeatedLargeText(t *testing.T) {
	const maxOutput = 256 << 10
	big := strings.Repeat("x", 100<<10)
	target, row := hardeningID('c', 1), hardeningID('e', 1)
	repeated := func(value any) []any {
		out := make([]any, 5000)
		for i := range out {
			out[i] = value
		}
		return out
	}
	page := map[string]any{target: map[string]any{"id": target, "type": "page", "properties": map[string]any{"title": []any{[]any{big}}}}}
	cases := map[string]struct{ blk, extra map[string]any }{
		"page mentions": {map[string]any{"type": "text", "properties": map[string]any{"title": repeated([]any{"‣", []any{[]any{"p", target}}})}}, page},
		"tabs":          {map[string]any{"type": "tab", "content": repeated(target)}, page},
		"table rows": {map[string]any{"type": "table", "content": repeated(row), "format": map[string]any{"table_block_column_order": []any{"a"}}},
			map[string]any{row: map[string]any{"id": row, "type": "table_row", "properties": map[string]any{"a": []any{[]any{big}}}}}},
		"table columns": {map[string]any{"type": "table", "content": []any{row}, "format": map[string]any{"table_block_column_order": repeated("a")}},
			map[string]any{row: map[string]any{"id": row, "type": "table_row", "properties": map[string]any{"a": []any{[]any{big}}}}}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var html string
			var err error
			bytes := allocatedBytes(func() { html, err = renderSecurityPage(t, tc.blk, tc.extra, maxOutput) })
			if err == nil && len(html) > maxOutput || err != nil && !errors.Is(err, ErrOutputTooLarge) {
				t.Fatalf("len = %d, err = %v", len(html), err)
			}
			if bytes > 64<<20 {
				t.Errorf("rendering allocated %d MiB for a %d KiB limit", bytes>>20, maxOutput>>10)
			}
		})
	}
}

func TestRichTextBoundsRepeatedDecorations(t *testing.T) {
	decorations := make([]any, 200_000)
	for i := range decorations {
		decorations[i] = []any{"u"}
	}
	value := []any{[]any{strings.Repeat("&", 200_000), decorations}}
	within(t, 5*time.Second, func() { richText(value) })
}

func TestComputedPlainTextVisitsNestedValuesOnce(t *testing.T) {
	var value any
	for range 60 {
		value = map[string]any{"type": "title", "title": value}
	}
	within(t, 5*time.Second, func() { computedPlainText(value) })
}

func TestCleanEquationTextIsLinear(t *testing.T) {
	within(t, 5*time.Second, func() { cleanEquationText(strings.Repeat(")(", 1<<20) + `\`) })
}

func formulaCall(name string, args ...any) map[string]any {
	return map[string]any{"type": "function", "name": name, "args": args}
}

func formulaText(value string) map[string]any {
	return map[string]any{"type": "constant", "value_type": "string", "value": value}
}

func TestFormulaWorkIsBounded(t *testing.T) {
	grow := any(formulaText("aaaaaaaaaa"))
	for range 12 {
		grow = formulaCall("replaceAll", grow, formulaText(".*"), formulaText("$0$0$0$0$0$0$0$0$0$0"))
	}
	wide := formulaCall("concat")
	args := make([]any, 200_000)
	for i := range args {
		args[i] = formulaText("a")
	}
	wide["args"] = args
	slowPattern := formulaCall("replaceAll", formulaText(strings.Repeat("a", 60_000)), formulaText(strings.Repeat("(a?){1000}", 50)+"b"), formulaText(""))
	for name, node := range map[string]map[string]any{"growth": grow.(map[string]any), "nodes": wide, "pattern": slowPattern} {
		t.Run(name, func(t *testing.T) {
			within(t, 30*time.Second, func() {
				scratch := &renderScratch{}
				for range 1000 {
					if value, ok := evalCollectionFormula(node, block{}, collection{}, scratch); ok && len(formulaString(value)) > 1<<20 {
						t.Errorf("formula returned %d bytes", len(formulaString(value)))
						return
					}
				}
			})
		})
	}
}

func TestCollectionCoverSearchIsBounded(t *testing.T) {
	rm := recordMap{Block: map[string]block{}}
	children := make([]string, 0, 200_000)
	for i := range 128 {
		children = append(children, hardeningID('c', i))
	}
	for len(children) < 200_000 {
		children = append(children, children[len(children)%128])
	}
	for i := range 128 {
		id := hardeningID('c', i)
		rm.Block[id] = block{ID: id, Type: "column", Content: children}
	}
	row := block{ID: hardeningID('a', 1), Content: children}
	within(t, 5*time.Second, func() {
		for range 20 {
			collectionCoverHTML(rm, row, RenderInput{}, map[string]any{"type": "page_content"})
		}
	})
}

func TestHiddenPropertiesStayHidden(t *testing.T) {
	coll := collection{Schema: map[string]collectionProperty{"title": {Type: "title"}, "pay": {Name: "Salary", Type: "number"}, "new": {Name: "Unlisted", Type: "text"}}}
	for _, viewType := range []string{"table", "list", "gallery", "board"} {
		view := collectionView{Type: viewType, Format: map[string]any{viewType + "_properties": []any{map[string]any{"property": "pay", "visible": false}}}}
		if got := fmt.Sprint(visibleCollectionProperties(view, coll)); got != "[title]" {
			t.Errorf("%s: visible properties = %s, want the title alone", viewType, got)
		}
	}
	if got := visibleCollectionProperties(collectionView{Type: "table"}, coll); len(got) != 3 {
		t.Errorf("view without a property list: %v", got)
	}
}

func allocatedBytes(run func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	run()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func TestComputedPlainTextAcceptsAnEmptyDate(t *testing.T) {
	for _, value := range []any{
		map[string]any{"type": "date", "start_date": ""},
		map[string]any{"type": "formula", "formula": map[string]any{"type": "date", "start": nil}},
	} {
		if got := computedPlainText(value); got != "" {
			t.Errorf("computedPlainText(%v) = %q", value, got)
		}
	}
}
