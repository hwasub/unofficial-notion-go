package notion

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCardCovers(t *testing.T) {
	const external = "https://images.example.com/cover.png"
	row := block{ID: hardeningID('a', 1), Type: "page", Content: []string{hardeningID('b', 1)}, Properties: map[string]any{
		"files": []any{[]any{"notes.pdf", []any{[]any{"a", "https://example.com/notes.pdf"}}}, []any{","}, []any{"cover.png", []any{[]any{"a", external}}}},
	}}
	rm := recordMap{Block: map[string]block{row.ID: row, hardeningID('b', 1): {ID: hardeningID('b', 1), Type: "image", Properties: map[string]any{"source": []any{[]any{external}}}}}}
	withCover := row
	withCover.Format = map[string]any{"page_cover": external}
	for name, tc := range map[string]struct {
		row   block
		cover map[string]any
	}{
		"file property": {row, map[string]any{"type": "property", "property": "files"}},
		"page content":  {row, map[string]any{"type": "page_content"}},
		"page cover":    {withCover, map[string]any{"type": "page_cover"}},
	} {
		if got := collectionCoverHTML(rm, tc.row, RenderInput{}, tc.cover); !strings.Contains(got, `<img src="`+external+`"`) {
			t.Errorf("%s: cover = %q", name, got)
		}
	}
	board := collectionView{Type: "board", Format: map[string]any{"board_cover": map[string]any{"type": "none"}, "gallery_cover": map[string]any{"type": "page_cover"}}}
	if got := stringValue(collectionCoverConfig(board)["type"]); got != "none" {
		t.Errorf("board cover = %q", got)
	}
}

func TestCalendarPlacesRowsByCreatedTime(t *testing.T) {
	seoul := time.FixedZone("KST", 9*60*60)
	coll := collection{Schema: map[string]collectionProperty{"made": {Type: "created_time"}}}
	row := block{ID: hardeningID('a', 1), CreatedTime: float64(time.Date(2026, 3, 4, 20, 0, 0, 0, time.UTC).UnixMilli())}
	rm := recordMap{Block: map[string]block{row.ID: row}}
	input := RenderInput{Location: seoul}
	buckets, unscheduled := collectionDateBuckets(rm, coll, []string{row.ID}, "made", input)
	if len(unscheduled) != 0 || len(buckets) != 1 || buckets[0].Key != "2026-03-05" {
		t.Errorf("calendar: %+v, unscheduled %v", buckets, unscheduled)
	}
	entries, unscheduled := collectionTimelineEntries(rm, coll, []string{row.ID}, "made", "", input)
	if len(unscheduled) != 0 || len(entries) != 1 || entries[0].StartKey != "2026-03-05" {
		t.Errorf("timeline: %+v, unscheduled %v", entries, unscheduled)
	}
}

func TestImagesThatCannotBeShownLeaveATrace(t *testing.T) {
	image := func(source string) map[string]any {
		return map[string]any{"type": "image", "properties": map[string]any{"source": []any{[]any{source}}, "caption": []any{[]any{"The caption"}}}}
	}
	hosted := renderSecurityBlock(t, image("attachment:"+hardeningID('c', 1)+":photo.png"), nil)
	assertContains(t, hosted, `notion-file--unavailable`)
	assertContains(t, hosted, `photo.png`)
	assertContains(t, hosted, `The caption`)
	signed := renderSecurityBlock(t, image("https://file.notion.so/f/f/a/b/photo.png?signature=secret"), nil)
	assertContains(t, signed, `notion-file--unavailable`)
	assertNotContains(t, signed, `secret`)
	insecure := renderSecurityBlock(t, image("http://images.example.com/photo.png"), nil)
	assertContains(t, insecure, `href="http://images.example.com/photo.png"`)
	assertContains(t, insecure, `The caption`)
	if html := renderSecurityBlock(t, map[string]any{"type": "image"}, nil); strings.Contains(html, "figure") {
		t.Errorf("image without a source: %s", html)
	}
}

func TestLinksToBlocksHaveATarget(t *testing.T) {
	target, item, heading, other := hardeningID('c', 1), hardeningID('c', 2), hardeningID('c', 3), hardeningID('c', 4)
	link := func(id string) []any {
		return []any{"go", []any{[]any{"a", "/" + strings.ReplaceAll(hardeningID('a', 1), "-", "") + "#" + strings.ReplaceAll(id, "-", "")}}}
	}
	text := []any{[]any{"text"}}
	html := renderSecurityBlock(t, map[string]any{
		"type": "text", "content": []any{target, item, heading, other, target},
		"properties": map[string]any{"title": []any{link(target), link(item), link(heading)}},
	}, map[string]any{
		target:  map[string]any{"id": target, "type": "text", "properties": map[string]any{"title": text}},
		item:    map[string]any{"id": item, "type": "bulleted_list", "properties": map[string]any{"title": text}},
		heading: map[string]any{"id": heading, "type": "header", "properties": map[string]any{"title": text}},
		other:   map[string]any{"id": other, "type": "text", "properties": map[string]any{"title": text}},
	})
	for _, id := range []string{target, item, heading} {
		if got := strings.Count(html, `id="`+headingAnchor(id)+`"`); got != 1 {
			t.Errorf("%s has %d targets: %s", id, got, html)
		}
	}
	assertContains(t, html, `<li dir="auto"><span class="notion-anchor" id="`+headingAnchor(item)+`"></span>text`)
	assertNotContains(t, html, headingAnchor(other))
}

func TestRepeatedBlocksKeepElementIDsUnique(t *testing.T) {
	tabs, tab, heading := hardeningID('c', 1), hardeningID('c', 2), hardeningID('c', 3)
	html := renderSecurityBlock(t, map[string]any{"type": "synced_block", "content": []any{tabs, heading, tabs, heading}}, map[string]any{
		tabs:    map[string]any{"id": tabs, "type": "tab", "content": []any{tab}},
		tab:     map[string]any{"id": tab, "type": "text", "properties": map[string]any{"title": []any{[]any{"Tab"}}}},
		heading: map[string]any{"id": heading, "type": "header", "properties": map[string]any{"title": []any{[]any{"Heading"}}}},
	})
	seen := map[string]bool{}
	for _, part := range strings.Split(html, ` id="`)[1:] {
		id, _, _ := strings.Cut(part, `"`)
		if seen[id] {
			t.Errorf("element ID %q is used twice", id)
		}
		seen[id] = true
	}
	if len(seen) != 6 {
		t.Errorf("element IDs = %v", seen)
	}
}

func TestMissingListItemDoesNotRestartNumbering(t *testing.T) {
	first, missing, second := hardeningID('c', 1), hardeningID('c', 2), hardeningID('c', 3)
	item := func(id string) map[string]any {
		return map[string]any{"id": id, "type": "numbered_list", "properties": map[string]any{"title": []any{[]any{"item"}}}}
	}
	html := renderSecurityBlock(t, map[string]any{"type": "text", "content": []any{first, missing, second}}, map[string]any{first: item(first), second: item(second)})
	if got := strings.Count(html, "<ol>"); got != 1 {
		t.Errorf("rendered %d lists: %s", got, html)
	}
}

func TestFormulaFunctions(t *testing.T) {
	number := func(value string) any {
		return map[string]any{"type": "constant", "value_type": "number", "value": value}
	}
	property := func(id string) any { return map[string]any{"type": "property", "id": id} }
	unit := formulaText
	date := func(start, end string) any {
		value := map[string]any{"type": "date", "start_date": start}
		if end != "" {
			value["end_date"] = end
		}
		return []any{[]any{"‣", []any{[]any{"d", value}}}}
	}
	row := block{Properties: map[string]any{
		"jan31": date("2026-01-31", ""), "mar30": date("2026-03-30", ""), "trip": date("2026-01-31", "2026-04-02"),
		"code": []any{[]any{"2"}}, "count": []any{[]any{"3"}},
	}}
	coll := collection{Schema: map[string]collectionProperty{
		"jan31": {Type: "date"}, "mar30": {Type: "date"}, "trip": {Type: "date"}, "code": {Type: "text"}, "count": {Type: "number"}, "none": {Type: "number"},
	}}
	day := func(node any) any { return formulaCall("formatDate", node, unit("YYYY-MM-DD")) }
	for _, tc := range []struct {
		node any
		want string
	}{
		{formulaCall("add", property("code"), property("count")), "23"},
		{formulaCall("add", property("count"), number("4")), "7"},
		{formulaCall("dateBetween", property("mar30"), property("jan31"), unit("months")), "1"},
		{formulaCall("dateBetween", property("jan31"), property("mar30"), unit("months")), "-1"},
		{formulaCall("dateBetween", property("mar30"), property("jan31"), unit("years")), "0"},
		{formulaCall("dateBetween", property("mar30"), property("jan31"), unit("weeks")), "8"},
		{day(formulaCall("dateAdd", property("jan31"), number("1"), unit("months"))), "2026-02-28"},
		{day(formulaCall("dateAdd", property("jan31"), number("1"), unit("quarters"))), "2026-04-30"},
		{day(formulaCall("dateSubtract", property("jan31"), number("2"), unit("weeks"))), "2026-01-17"},
		{formulaCall("hour", formulaCall("dateAdd", property("jan31"), number("1.5"), unit("hours"))), "1"},
		{formulaCall("minute", formulaCall("dateAdd", property("jan31"), number("1.5"), unit("hours"))), "30"},
		{formulaCall("dateAdd", property("jan31"), number("1e300"), unit("years")), ""},
		{formulaCall("larger", property("mar30"), property("jan31")), "true"},
		{day(formulaCall("start", property("trip"))), "2026-01-31"},
		{day(formulaCall("end", property("trip"))), "2026-04-02"},
		{day(formulaCall("fromTimestamp", formulaCall("timestamp", property("jan31")))), "2026-01-31"},
		{formulaCall("year", property("jan31")), "2026"},
		{formulaCall("date", property("jan31")), "31"},
		{formulaCall("empty", property("none")), "true"},
		{formulaCall("empty", property("count")), "false"},
		{formulaCall("contains", unit("seoul"), unit("eou")), "true"},
		{formulaCall("test", unit("a1"), unit("[0-9]")), "true"},
		{formulaCall("slice", unit("한국어입니다"), number("-3")), "입니다"},
		{formulaCall("slice", unit("abcdef"), number("1"), number("-1")), "bcde"},
		{formulaCall("slice", unit("abc"), number("2"), number("1")), ""},
		{formulaCall("join", unit("-"), unit("a"), unit("b")), "a-b"},
		{formulaCall("sign", number("-3")), "-1"},
		{formulaCall("log10", number("1000")), "3"},
		{formulaCall("ln", number("0")), ""},
		{formulaCall("cbrt", number("27")), "3"},
		{formulaCall("replaceAll", unit("a1b2"), unit("([0-9])"), unit("<$1>")), "a<1>b<2>"},
		{formulaCall("replace", unit("a1b2"), unit("[0-9]"), unit("")), "ab2"},
	} {
		value, _ := evalCollectionFormula(tc.node.(map[string]any), row, coll, &renderScratch{})
		if got := formulaString(value); got != tc.want {
			t.Errorf("%v = %q, want %q", tc.node, got, tc.want)
		}
	}
}

func TestRenderCacheRefusesADirectoryItDoesNotOwn(t *testing.T) {
	t.Cleanup(func() { initRenderCache(0, "") })
	root := t.TempDir()
	open := filepath.Join(root, "open")
	if err := os.Mkdir(open, 0o777); err != nil {
		t.Fatal(err)
	}
	initRenderCache(1<<20, open)
	if info, err := os.Stat(open); err != nil || currentRenderCache() == nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("own directory: mode %v, err %v", info.Mode(), err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(open, link); err != nil {
		t.Skip(err)
	}
	initRenderCache(1<<20, link)
	if currentRenderCache() != nil {
		t.Error("the cache followed a link")
	}
	if os.Getuid() != 0 {
		initRenderCache(1<<20, "/")
		if currentRenderCache() != nil {
			t.Error("the cache used another user's directory")
		}
	}
}
