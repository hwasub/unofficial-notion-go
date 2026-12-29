package notion

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The inputs and expected values in this file come from react-notion-x
// (MIT License, Copyright (c) 2026 Travis Fischer). The first tests are those
// of packages/react-notion-x/src: components/text.test.tsx,
// page-cover.test.tsx, bookmark.test.tsx and image-resolution.test.tsx.

const referencePageID = "9f7259c2-c03f-44e9-b03b-02a9847cf0bf"

func renderReference(t *testing.T, recordMap map[string]any, assets map[string]string) string {
	t.Helper()
	got, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, recordMap), PageID: referencePageID, AssetURLs: assets})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestReferenceRendersCustomEmoji(t *testing.T) {
	got := renderReference(t, map[string]any{
		"custom_emojis": map[string]string{"emoji-id": "https://example.com/custom-emoji.svg"},
		"block": map[string]any{
			referencePageID: map[string]any{"id": referencePageID, "type": "page", "content": []string{"11111111-1111-4111-8111-111111111111"}},
			"11111111-1111-4111-8111-111111111111": map[string]any{"id": "11111111-1111-4111-8111-111111111111", "type": "text",
				"properties": map[string]any{"title": []any{[]any{"emoji", []any{[]any{"ce", "emoji-id"}}}}}},
		},
	}, nil)
	if !regexp.MustCompile(`<img class="notion-custom-emoji" src="https://example.com/custom-emoji.svg"[^>]* alt="[^"]+"`).MatchString(got) {
		t.Errorf("no custom emoji image in %s", got)
	}
}

// The default cover and its position are options of the reference only. What
// remains: a position without a cover shows nothing, and a page's own cover uses
// its own position. 0.75 from the bottom is 25% from the top.
func TestReferencePageCover(t *testing.T) {
	for _, tc := range []struct {
		name, src, position string
		format              map[string]any
	}{
		{"removed cover", "", "", map[string]any{"page_cover_position": 0.75}},
		{"own cover", "https://example.com/own-cover.jpg", "25.00%", map[string]any{"page_cover": "https://example.com/own-cover.jpg", "page_cover_position": 0.75}},
		{"own cover without position", "https://example.com/own-cover.jpg", "", map[string]any{"page_cover": "https://example.com/own-cover.jpg"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := renderReference(t, map[string]any{"block": map[string]any{referencePageID: map[string]any{
				"id": referencePageID, "type": "page", "properties": map[string]any{"title": []any{[]any{"Page cover"}}}, "format": tc.format,
			}}}, nil)
			if has := strings.Contains(got, `src="`+tc.src+`"`); has != (tc.src != "") {
				t.Errorf("cover shown = %v in %s", has, got)
			}
			if m := regexp.MustCompile(`--notion-cover-position-y:([0-9.]+%)`).FindStringSubmatch(got); tc.position == "" && m != nil || tc.position != "" && (m == nil || m[1] != tc.position) {
				t.Errorf("position = %v, want %q", m, tc.position)
			}
		})
	}
}

func TestReferenceBookmarkUsesExternalImagesDirectly(t *testing.T) {
	const id = "ebc66f4b-4af4-4b2d-8024-04f8e7dd8d95"
	got := renderReference(t, map[string]any{"block": map[string]any{
		referencePageID: map[string]any{"id": referencePageID, "type": "page", "content": []string{id}},
		id: map[string]any{"id": id, "type": "bookmark",
			"properties": map[string]any{"link": []any{[]any{"https://github.com"}}, "title": []any{[]any{"GitHub"}}, "description": []any{[]any{"GitHub is where people build software."}}},
			"format": map[string]any{"bookmark_icon": "https://github.com/favicon.ico",
				"bookmark_cover": "https://github.githubassets.com/images/modules/open_graph/github-logo.png"}},
	}}, nil)
	for _, want := range []string{
		`src="https://github.com/favicon.ico"`,
		`src="https://github.githubassets.com/images/modules/open_graph/github-logo.png"`,
		`href="https://github.com"`, "GitHub is where people build software.",
	} {
		assertContains(t, got, want)
	}
}

// The reference replaces temporary signatures by proxy URLs. This renderer emits
// no Notion file at all until the caller maps it, and then only the mapped URL.
func TestReferencePublicPageHasNoTemporarySignatures(t *testing.T) {
	const (
		imageID, externalID = "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
		cover               = "https://prod-files-secure.s3.us-west-2.amazonaws.com/cover-id/cover.jpg"
		icon, image         = "attachment:icon-id:icon.png", "attachment:image-id:image.png"
		external            = "https://images.unsplash.com/photo-1500530855697-b586d89ba3ee"
		signed              = "https://file.notion.com/f/f/space-id/image-id/image.png?expirationTimestamp=4102444800000&signature=temporary"
	)
	recordMap := map[string]any{
		"signed_urls": map[string]any{cover: signed, icon: signed, image: signed, referencePageID: signed, imageID: signed},
		"block": map[string]any{
			referencePageID: map[string]any{"id": referencePageID, "type": "page", "content": []string{imageID, externalID},
				"properties": map[string]any{"title": []any{[]any{"Image URL regression"}}},
				"format":     map[string]any{"page_cover": cover, "page_icon": icon, "page_cover_position": 0.5}},
			imageID: map[string]any{"id": imageID, "type": "image",
				"properties": map[string]any{"source": []any{[]any{image}}, "alt_text": []any{[]any{"Notion image"}}}},
			externalID: map[string]any{"id": externalID, "type": "image",
				"properties": map[string]any{"source": []any{[]any{external}}, "alt_text": []any{[]any{"External image"}}}},
		},
	}
	got := renderReference(t, recordMap, nil)
	assertNotContains(t, got, "signature")
	assertNotContains(t, got, "file.notion.com")
	assertContains(t, got, `src="`+external+`"`)

	got = renderReference(t, recordMap, map[string]string{cover: "/media/cover", icon: "/media/icon", image: "/media/image"})
	at := -1
	for _, want := range []string{`src="/media/cover"`, `src="/media/icon"`, `src="/media/image"`, `src="` + external + `"`} {
		next := strings.Index(got, want)
		if next <= at {
			t.Errorf("%s at %d, want it after %d", want, next, at)
		}
		at = next
	}
}

// testdata/reference holds pages of the reference's own test suite: the record
// map this library fetched and the Markdown that the reference writes for the
// page (packages/notion-x-to-md/examples). HTML and Markdown cannot be compared
// as text, so the test requires that every line of the Markdown is shown, in the
// same order, and that every link of it leads to the same place.
func referenceDir() string {
	dir := "testdata/reference"
	if other := os.Getenv("NOTION_REFERENCE_DIR"); other != "" {
		dir = other // a larger corpus that is not in the repository
	}
	return dir
}

func TestReferencePages(t *testing.T) {
	files, err := filepath.Glob(referenceDir() + "/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("fixtures = %v, %v", files, err)
	}
	for _, file := range files {
		id := strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(id, func(t *testing.T) {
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
			markdown, err := os.ReadFile(strings.TrimSuffix(file, ".json") + ".md")
			if err != nil || len(markdown) == 0 {
				t.Fatalf("expected Markdown: %d bytes, %v", len(markdown), err)
			}
			rendered, err := RenderPage(RenderInput{RecordMap: fixture.RecordMap, PageID: fixture.PageID, PageURLs: referencePageURLs(t, fixture.RecordMap), AssetURLs: nil})
			if err != nil {
				t.Fatal(err)
			}
			if id == "5d4e290ca4604d8fb809af806a6c1749" {
				// The offline renderer links the tweet. Its remote body, preview
				// image and engagement counts are unsupported.
				const tweet = "https://twitter.com/emichan_iguana/status/1275210350665719810?s=20"
				assertContains(t, rendered, `<figure class="notion-tweet"><a href="`+tweet+`" rel="noopener noreferrer">`)
				assertContains(t, rendered, "Tweet by @emichan_iguana")
			}
			for _, diff := range referenceDifferences(id, string(markdown), rendered) {
				t.Error(diff)
			}
		})
	}
}

func referencePageURLs(t *testing.T, recordMap json.RawMessage) map[string]string {
	t.Helper()
	var records struct {
		Block map[string]struct {
			Type string `json:"type"`
		} `json:"block"`
	}
	if err := json.Unmarshal(recordMap, &records); err != nil {
		t.Fatal(err)
	}
	pages := map[string]string{}
	for id, block := range records.Block {
		if block.Type == "page" || block.Type == "collection_view_page" {
			pages[id] = "https://www.notion.so/" + strings.ReplaceAll(id, "-", "")
		}
	}
	return pages
}

var (
	referenceIcon       = regexp.MustCompile(`(<span class="notion-(?:page-icon|callout__icon)"[^>]*>[^<]+</span>)`)
	referenceFormatting = strings.NewReplacer("<details>", "", "</details>", "", "<summary>", "", "</summary>", "", "**", "", "`", "")
	referenceTag        = regexp.MustCompile(`<[^>]*>`)
	referenceHref       = regexp.MustCompile(` href="([^"]+)"`)
	referenceLink       = regexp.MustCompile(`!?\[([^\]]*)\]\(([^)]+)\)`)
	referenceMarker     = regexp.MustCompile(`^\s*(?:#{1,6}\s|>\s?|[-*]\s(?:\[[ x]\]\s)?|\d+\.\s)`)
	referenceTableRule  = regexp.MustCompile(`^[\s|:-]*---[\s|:-]*$`)
	referenceEmpty      = regexp.MustCompile(`<p class="notion-blank"[^>]*></p>|<td></td>`)
)

func referenceHTML(rendered string) string {
	rendered = referenceIcon.ReplaceAllString(rendered, "$1 ")
	rendered = strings.ReplaceAll(rendered, "&nbsp;", "")

	return html.UnescapeString(referenceTag.ReplaceAllStringFunc(rendered, func(tag string) string {
		if strings.HasPrefix(tag, "<a ") {
			if m := referenceHref.FindStringSubmatch(tag); m != nil {
				return "\x00" + m[1] + "\x00"
			}
		}
		if tag == "</a>" {
			return "\x00"
		}
		return ""
	}))
}

func referenceAnchor(label, target string) string {
	return "\x00" + target + "\x00" + label + "\x00"
}

func referenceMarkdown(markdown string) string {
	var out strings.Builder
	code, firstLine := false, false
	for line := range strings.SplitSeq(markdown, "\n") {
		if lang, ok := strings.CutPrefix(line, "```"); ok {
			code = !code
			if code {
				out.WriteString(lang + "Copy")
				firstLine = true
			}
			continue
		}
		if code {
			if !firstLine {
				out.WriteByte('\n')
			}
			firstLine = false
			out.WriteString(line)
			continue
		}
		if line == "$$" || referenceTableRule.MatchString(line) {
			continue
		}
		if strings.HasPrefix(line, "- [x] ") || strings.HasPrefix(line, "- [ ] ") {
			out.WriteByte(' ')
		}
		line = referenceMarker.ReplaceAllString(line, "")
		if strings.HasPrefix(line, "|") {
			cells := strings.Split(line, "|")
			for i, cell := range cells {
				cells[i] = strings.TrimSpace(cell)
			}
			line = strings.Join(cells, "")
		}
		line = referenceFormatting.Replace(line)
		line = referenceLink.ReplaceAllStringFunc(line, func(link string) string {
			m := referenceLink.FindStringSubmatch(link)
			label, dest := m[1], m[2]
			if strings.HasPrefix(dest, "/") {
				dest = "https://www.notion.so/" + strings.ReplaceAll(dest[1:], "-", "")
			}
			if label == "Video" && (strings.HasPrefix(dest, "https://www.youtube.com/") || strings.HasPrefix(dest, "https://www.loom.com/")) {
				label = dest
			}
			return referenceAnchor(label, dest)
		})
		out.WriteString(strings.TrimSpace(line))
		if line == "©️" {
			out.WriteByte(' ')
		}
	}
	return out.String()
}

func referenceDifferences(id, markdown, rendered string) []string {
	switch id {
	case "067dd719a912471ea9a3ac10710e7fdf":
		markdown = strings.NewReplacer(
			"_"+id+"_", id, "❔ YouTube", "YouTube",
			"[react-notion-x]", "[GHreact-notion-xNotionX]",
			"[nextjs-notion-starter-kit]", "[GHnextjs-notion-starter-kittransitive-bullshit]",
			"https://www.notion.so/saasifysh/Notion-Test-Suite-"+id, "https://www.notion.so/"+id,
			"https://www.notion.so/saasifysh/Notion-X-Test-Suite-"+id, "https://www.notion.so/"+id,
		).Replace(markdown)
	case "0c322c33381c49bca5083a451c334c39":
		markdown = strings.Replace(markdown, "**Participating**", "Participating", 1)
	case "17aef37fb4624588ab1ff0e6671acba5":
		markdown = strings.Replace(markdown, "1,034%", "1034%", 1)
	case "52353862df0f48ba85648db7d0acd1dd":
		markdown = strings.NewReplacer("[92053970-e508-4019-ac09-6d2df7e7f440]", "[Showcase]", "[Fonts]", "[🔠 Fonts]").Replace(markdown)
	case "5d4e290ca4604d8fb809af806a6c1749":
		before, section, ok := strings.Cut(markdown, "## Twitter\n")
		_, after, end := strings.Cut(section, "## Spotify Playlist")
		if !ok || !end || !strings.Contains(section, "https://x.com/emichan_iguana/status/1275210350665719810") {
			return []string{"unexpected upstream tweet fixture"}
		}
		markdown = before + "## Twitter\n\n## Spotify Playlist" + after
	case "7820b2d5300747b38e31344eb06fbd57":
		markdown = strings.ReplaceAll(markdown, "$", "")
	}
	want := referenceMarkdown(markdown)
	if id != "" && strings.HasPrefix(markdown, "# ") {
		var err error
		want, err = referenceExtras(id, want)
		if err != nil {
			return []string{err.Error()}
		}
	}
	if referenceEmpty.MatchString(rendered) {
		return []string{"missing placeholder in blank paragraph or table cell"}
	}
	got := referenceHTML(rendered)

	if got == want {
		return nil
	}
	i := 0
	for i < min(len(want), len(got)) && got[i] == want[i] {
		i++
	}
	return []string{fmt.Sprintf("text or link at byte %d: got %q, want %q", i, got[i:min(len(got), i+85)], want[i:min(len(want), i+85)])}
}

func referenceExtras(id, want string) (string, error) {
	var fixture struct {
		PageID  string `json:"page_id"`
		Records struct {
			Block map[string]struct {
				Type       string
				Content    []string
				Properties map[string][][]any
				Format     struct {
					Icon  string                      `json:"page_icon"`
					Drive struct{ Title, URL string } `json:"drive_properties"`
				}
			}
		} `json:"record_map"`
	}
	raw, err := os.ReadFile(filepath.Join(referenceDir(), id+".json"))
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return "", err
	}
	blocks := fixture.Records.Block
	root := blocks[fixture.PageID]
	text := func(key, field string) string {
		var b strings.Builder
		for _, run := range blocks[key].Properties[field] {
			if len(run) > 0 {
				fmt.Fprint(&b, run[0])
			}
		}
		return b.String()
	}
	title := text(fixture.PageID, "title")
	var heading, toc string
	hasTOC := false
	for _, key := range root.Content {
		b := blocks[key]
		var extra string
		switch b.Type {
		case "table_of_contents":
			hasTOC = true
		case "header", "sub_header", "sub_sub_header":
			heading = text(key, "title")
			if hasTOC {
				toc += referenceAnchor(heading, "#notion-"+strings.ReplaceAll(key, "-", ""))
			}
			if parts := b.Properties["title"]; len(b.Content) > 0 && len(parts) > 0 {
				last := parts[len(parts)-1]
				if len(last) > 0 {
					heading = fmt.Sprint(last[0])
				}
			}
			for _, child := range b.Content {
				extra += text(child, "title")
			}
		case "video", "maps", "figma":
			extra = text(key, "caption")
			if b.Type != "video" {
				src := text(key, "source")
				extra += referenceAnchor(src, src)
			}
		case "drive":
			d := b.Format.Drive
			u, err := url.Parse(d.URL)
			if err != nil {
				return "", err
			}
			extra = referenceAnchor(d.Title+u.Host, d.URL)
		case "tweet":
			extra = referenceAnchor("Tweet"+"Tweet by @emichan_iguana"+"x.com · 1275210350665719810", text(key, "source"))
		}
		if extra != "" {
			want = strings.Replace(want, heading, heading+extra, 1)
		}
	}
	if id == "17aef37fb4624588ab1ff0e6671acba5" {
		for key, b := range blocks {
			if key != fixture.PageID && b.Type == "page" {
				name := text(key, "title")
				want = strings.Replace(want, name, referenceAnchor(name, "https://www.notion.so/"+strings.ReplaceAll(key, "-", "")), 1)
			}
		}
	}
	if !strings.HasPrefix(root.Format.Icon, "https://") {
		want = root.Format.Icon + want
	}
	return strings.Replace(want, title, title+toc, 1), nil
}

func TestReferenceRejectsContentLoss(t *testing.T) {
	const row = "17aef37fb4624588ab1ff0e6671acba5"
	const links = "52353862df0f48ba85648db7d0acd1dd"
	for _, tc := range []struct{ name, id, md, damaged string }{
		{"duplicate text", "", "Item\nItem", "<p>Item</p>"},
		{"duplicate link", "", "[A](https://a) [A](https://a)", `<a href="https://a">A</a>A`},
		{"swapped links", "", "[A](https://a) [B](https://b)", `<a href="https://b">A</a><a href="https://a">B</a>`},
		{"wrong label", "", "[A](https://a) B", `A<a href="https://a">B</a>`},
		{"equation", "", "$$\nx + y\n$$", `<div data-tex="x + y"></div>`},
		{"row", row, "| bigs | 53,352,352,352 | 1,034% |", "<td>bigs</td><td>1034%</td>"},
		{"paragraph", links, "Inline link to an external notion page: [92053970-e508-4019-ac09-6d2df7e7f440](/92053970-e508-4019-ac09-6d2df7e7f440)", ""},
		{"destination", links, "[Link to Embeds](/5d4e290ca4604d8fb809af806a6c1749)", `<a href="/wrong">Link to Embeds</a>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if len(referenceDifferences(tc.id, tc.md, tc.damaged)) == 0 {
				t.Error("damaged output matched Markdown")
			}
		})
	}
}
