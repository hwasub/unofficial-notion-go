package notion

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// The sweep fills every field the block renderer reads with hostile text, for
// every block type, and reads the whole output with a strict grammar. No markup
// may come from the record map, no link or image may leave http(s), and no
// frame may point outside the hosts that may be embedded.

var (
	strictOpenTag  = regexp.MustCompile(`^<([a-z][a-z0-9]*)((?: [a-zA-Z][a-zA-Z0-9-]*(?:="[^"<>]*")?)*)>`)
	strictCloseTag = regexp.MustCompile(`^</([a-z][a-z0-9]*)>`)
	strictAttr     = regexp.MustCompile(` ([a-zA-Z][a-zA-Z0-9-]*)(?:="([^"<>]*)")?`)
	strictStyle    = regexp.MustCompile(`^(?:(?:--notion-[a-z-]+|width):[0-9.]+(?:px|%)?;?)+$`)
)

var strictHTMLTags = wordSet("div p span a img figure figcaption iframe video audio h1 h2 h3 h4 h5 ul ol li details summary blockquote hr br pre code strong em s mark table colgroup col tbody thead tr td th nav button section input time article header")

var strictFrameHosts = wordSet("www.youtube-nocookie.com player.vimeo.com www.figma.com figma.com www.google.com google.com maps.google.com open.spotify.com www.loom.com fast.wistia.net www.tella.tv drive.google.com docs.google.com w.soundcloud.com airtable.com www.airtable.com form.typeform.com codepen.io replit.com www.replit.com miro.com www.miro.com excalidraw.com gist.github.com")

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

// strictHTMLProblem reads out with the strict grammar and returns the first
// thing that breaks it, or "".
func strictHTMLProblem(out string) string {
	passed := map[string]bool{} // tags repeat, and each is read once
	rest := out
	for rest != "" {
		next := strings.IndexAny(rest, "<>")
		if next < 0 {
			break
		}
		if rest[next] == '>' {
			return "raw '>' in text near " + htmlNear(rest, next)
		}
		rest = rest[next:]
		// No tag of the grammar holds a '>' before the one that ends it.
		end := strings.IndexByte(rest, '>')
		if end < 0 {
			return "malformed tag near " + htmlNear(rest, 0)
		}
		tag := rest[:end+1]
		if !passed[tag] {
			problem, ok := strictTagProblem(tag)
			if !ok {
				return "malformed tag near " + htmlNear(rest, 0)
			}
			if problem != "" {
				return problem
			}
			passed[tag] = true
		}
		rest = rest[end+1:]
	}
	return ""
}

// strictTagProblem returns what is wrong with one tag, or "". It reports false
// for text that is no tag of the grammar.
func strictTagProblem(text string) (problem string, ok bool) {
	if m := strictCloseTag.FindStringSubmatch(text); m != nil {
		if !strictHTMLTags[m[1]] {
			return "unexpected closing tag " + m[0], true
		}
		return "", true
	}
	m := strictOpenTag.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	tag := m[1]
	if !strictHTMLTags[tag] {
		return "unexpected tag " + m[0], true
	}
	for _, a := range strictAttr.FindAllStringSubmatch(m[2], -1) {
		name, value := strings.ToLower(a[1]), html.UnescapeString(a[2])
		switch {
		case strings.HasPrefix(name, "on"), name == "srcdoc", name == "formaction", name == "action":
			return "attribute " + name + " in " + m[0], true
		case name == "style":
			if !strictStyle.MatchString(value) {
				return "style " + value, true
			}
		case name == "href", name == "src", name == "data-full-src":
			if problem := strictURLProblem(tag, name, value); problem != "" {
				return problem + " in " + m[0], true
			}
		case name == "id", name == "aria-labelledby", name == "aria-controls", name == "data-notion-tab-target":
			if !strings.HasPrefix(value, "notion-") {
				return name + " without the notion- prefix: " + value, true
			}
		}
	}
	return "", true
}

func htmlNear(s string, at int) string {
	return strings.ToValidUTF8(s[at:min(len(s), at+120)], "?")
}

func strictURLProblem(tag, name, value string) string {
	if strings.HasPrefix(value, "#") {
		// A fragment stays on the page whatever follows it.
		if tag != "a" || !strings.HasPrefix(value, "#notion-") {
			return name + " fragment " + value + " on " + tag
		}
		return ""
	}
	if strings.ContainsAny(value, "\\\t\r\n") {
		return name + " with a backslash or control character: " + value
	}
	if strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//") {
		// Only the caller's own paths ("/site/...") may be root-relative.
		if !strings.HasPrefix(value, "/site") && !strings.HasPrefix(value, "/assets/") {
			return name + " is a root-relative path from the page: " + value
		}
		return ""
	}
	if tag == "a" && name == "href" && (strings.HasPrefix(value, "mailto:") || strings.HasPrefix(value, "tel:")) && safeRichTextLinkURL(value) == value {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return name + " is not an http(s) address: " + value
	}
	if tag == "iframe" {
		if parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" || !strictFrameHosts[parsed.Host] {
			return "frame outside the allowed hosts: " + value
		}
		for _, segment := range strings.Split(parsed.Path, "/") {
			if segment == "." || segment == ".." {
				return "frame path with dot segments: " + value
			}
		}
	}
	if (tag == "img" || tag == "video" || tag == "audio") && parsed.Scheme != "https" {
		return tag + " over plain http: " + value
	}
	return ""
}

const hostileMarker = `zq"zq'zq<zq>zq&zq` + "`" + `zq onerror=alert(1) `

var hostileValues = []string{
	hostileMarker,
	`"><script>alert(1)</script>`,
	`</p></div><svg onload=alert(1)>`,
	`javascript:alert(1)//` + hostileMarker,
	`JaVaScRiPt:alert(1)`,
	" \t\njavascript:alert(1)",
	"java\tscript:alert(1)",
	`data:text/html,<script>alert(1)</script>`,
	`vbscript:msgbox(1)`,
	`//zqhost.example/x`,
	`/\zqhost.example/x`,
	`\\zqhost.example/x`,
	`/zqrootrelative/admin?do=logout`,
	`https://zqhost.example/p?` + hostileMarker,
	`http://zqhost.example/p.png`,
	`https://zqhost.example/x.pdf`,
	`https:zqhost.example`,
	`https:///zqhost.example`,
	`https://www.youtube.com/embed/` + hostileMarker + `?t=` + hostileMarker,
	`https://www.youtube.com/watch?v=` + hostileMarker,
	`https://youtu.be/` + url.PathEscape(hostileMarker),
	`https://www.youtube.com.zqhost.example/embed/x`,
	`https://www.youtube.com@zqhost.example/embed/x`,
	`https://user:pw@www.youtube.com/embed/x`,
	`https://www.youtube.com:8443/embed/x`,
	`https://player.vimeo.com/video/1/../../zq?` + hostileMarker,
	`https://player.vimeo.com/video/%2e%2e/%2e%2e/zq`,
	`https://player.vimeo.com/video/1?h=` + hostileMarker,
	`https://vimeo.com/123/` + hostileMarker,
	`https://www.figma.com/file/x?` + hostileMarker,
	`https://www.google.com/maps/embed?pb=` + hostileMarker,
	`https://www.google.com/maps/place/` + url.PathEscape(hostileMarker),
	`https://www.google.com/url?q=https://zqhost.example`,
	`https://maps.google.com/maps?q=` + hostileMarker,
	`https://docs.google.com/document/d/e/` + url.PathEscape(hostileMarker) + `/pub`,
	`https://docs.google.com/spreadsheets/d/e/x/pubhtml?gid=` + hostileMarker,
	`https://drive.google.com/open?id=` + hostileMarker,
	`https://drive.google.com/embeddedfolderview?id=x#` + hostileMarker,
	`https://codepen.io/a/embed/b?` + hostileMarker,
	`https://codepen.io/a%2Fembed%2Fb/pen/c`,
	`https://airtable.com/embed/shr` + url.PathEscape(hostileMarker),
	`https://replit.com/@a/b?` + hostileMarker + `#` + hostileMarker,
	`https://miro.com/app/live-embed/x/?` + hostileMarker,
	`https://excalidraw.com/#json=` + hostileMarker,
	`https://gist.github.com/a/` + url.PathEscape(hostileMarker),
	`https://w.soundcloud.com/player?url=` + hostileMarker,
	`https://soundcloud.com/a/` + url.PathEscape(hostileMarker),
	`https://open.spotify.com/track/` + url.PathEscape(hostileMarker),
	`https://x.wistia.com/medias/` + url.PathEscape(hostileMarker),
	`https://form.typeform.com/to/` + url.PathEscape(hostileMarker),
	`https://twitter.com/` + url.PathEscape(hostileMarker) + `/status/123`,
	`https://www.notion.so/` + hostileMarker + `-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa#bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb`,
	`attachment:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa:` + hostileMarker + `.pdf`,
	`https://file.notion.so/f/f/a/b/` + url.PathEscape(hostileMarker),
	`red` + hostileMarker,
	"\x00\xff\xfe" + hostileMarker,
}

var hostileBlockTypes = strings.Fields("text header sub_header sub_sub_header header_4 bulleted_list numbered_list code equation table_of_contents column_list column synced_block transclusion_container transclusion_reference button tab breadcrumb to_do quote callout toggle divider image video audio file pdf bookmark tweet drive external_object_instance embed gist figma typeform replit codepen excalidraw maps miro page alias table table_row unknown_type " + hostileMarker)

// IDs of the blocks that a hostile block refers to.
const (
	sweepRootID   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	sweepTargetID = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	sweepObjectID = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
	sweepSyncedID = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	sweepChildID  = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	sweepRowID    = "99999999-9999-9999-9999-999999999999"
)

// hostileBlock fills every field the renderer reads with value.
func hostileBlock(id, blockType, value string, content []string) map[string]any {
	rich := func(text string) [][]any {
		return [][]any{
			{text},
			{text, [][]any{{"b"}, {"i"}, {"s"}, {"c"}, {"_"}, {"h", value}, {"h", "red"}, {"a", value}}},
			{text, [][]any{{"a", "#" + value}}},
			{text, [][]any{{"p", value}}},
			{text, [][]any{{"p", sweepTargetID}}},
			{text, [][]any{{"u", value}}},
			{text, [][]any{{"u"}}},
			{text, [][]any{{"lm", value}}},
			{text, [][]any{{"lm", map[string]any{"href": value, "title": value, "icon_url": value, "link_provider": value, "description": value, "thumbnail_url": value}}}},
			{text, [][]any{{"lm", map[string]any{"href": "https://zqhost.example/ok", "title": value, "icon_url": value, "link_provider": value}}}},
			{text, [][]any{{"‣", []any{value, value}}}},
			{text, [][]any{{"‣", value}}},
			{text, [][]any{{"eoi", sweepObjectID}}},
			{text, [][]any{{"eoi", value}}},
			{text, [][]any{{"ce", "emoji1"}}},
			{text, [][]any{{"ce", value}}},
			{text, [][]any{{"d", map[string]any{"type": value, "start_date": value, "start_time": value, "end_date": value, "time_zone": value, "date_format": value, "time_format": value}}}},
			{text, [][]any{{"d", map[string]any{"type": "datetime", "start_date": "2026-01-02", "start_time": "10:00", "time_zone": value, "date_format": value}}}},
			{text, [][]any{{"e", value}}},
			{text, [][]any{{"e"}}},
			{text, [][]any{{value, value}}},
			{text, [][]any{{"a", value}, {"p", value}}},
		}
	}
	return map[string]any{
		"id":        id,
		"type":      blockType,
		"parent_id": value,
		"content":   content,
		"properties": map[string]any{
			"title": rich(value), "caption": rich(value), "description": rich(value), "alt_text": rich(value),
			"source": [][]any{{value}}, "link": [][]any{{value}}, "language": [][]any{{value}},
			"checked": [][]any{{value}}, "equation": [][]any{{value}}, "size": [][]any{{value}},
			"c1": rich(value), value: rich(value),
		},
		"format": map[string]any{
			"page_icon": value, "page_cover": value, "page_cover_position": 0.5, "block_color": value, "page_font": value,
			"source": value, "display_source": value, "original_url": value, "uri": value, "domain": value,
			"drive_properties": map[string]any{"url": value, "title": value, "thumbnail": value, "icon": value},
			"bookmark_icon":    value, "bookmark_cover": value, "image_hyperlink": value, "code_language": value,
			"block_width": 300, "block_height": 200, "block_aspect_ratio": 0.5, "block_alignment": value, "column_ratio": 0.5,
			"toggleable": blockType == "header_4", "list_start_index": 3,
			"automation_id":                  "auto1",
			"alias_pointer":                  map[string]any{"id": sweepTargetID},
			"transclusion_reference_pointer": map[string]any{"id": sweepSyncedID},
			"table_block_column_order":       []any{"c1", value},
			"table_block_column_format":      map[string]any{"c1": map[string]any{"width": 120, "color": value}, value: map[string]any{"width": value, "color": "red"}},
			"table_block_column_header":      true,
			"attributes": []any{
				map[string]any{"id": "title", "values": []any{value}},
				map[string]any{"id": "owner", "values": []any{value}},
				map[string]any{"id": "updated_at", "values": []any{value}},
				map[string]any{"id": "avatar_url", "values": []any{value}},
			},
		},
	}
}

// hostilePageProblems renders one page that holds a hostile block of each of
// blockTypes, twice each, with and without signed URLs, and returns what the
// output breaks. Every block also has a hostile ID, which is what element IDs
// and anchors are built from.
func hostilePageProblems(t *testing.T, value string, blockTypes []string) []string {
	t.Helper()
	content := []string{}
	blocks := map[string]any{
		sweepTargetID: hostileBlock(sweepTargetID, "page", value, nil),
		sweepObjectID: hostileBlock(sweepObjectID, "external_object_instance", value, nil),
		sweepSyncedID: map[string]any{"id": sweepSyncedID, "type": "transclusion_container", "content": []string{sweepChildID}},
		sweepChildID:  hostileBlock(sweepChildID, "header", value, nil),
		sweepRowID:    hostileBlock(sweepRowID, "table_row", value, nil),
		"tab1":        hostileBlock("tab1", "tab", value, []string{sweepChildID}),
		"toc":         map[string]any{"id": "toc", "type": "table_of_contents"},
		"crumb":       map[string]any{"id": "crumb", "type": "breadcrumb"},
	}
	for i, blockType := range blockTypes {
		key := fmt.Sprintf("b%d", i+1)
		blocks[key] = hostileBlock("b1"+value, blockType, value, []string{sweepChildID, sweepRowID, "tab1"})
		content = append(content, key, key)
	}
	blocks[sweepRootID] = hostileBlock(sweepRootID, "page", value, append(content, "toc", "crumb"))
	recordMap := marshalRecordMapObject(t, map[string]any{
		"block":             blocks,
		"custom_emojis":     map[string]any{"emoji1": value, value: value},
		"notion_user":       map[string]any{value: map[string]any{"id": value, "name": value}},
		"signed_urls":       map[string]any{"b1": value, value: value},
		"automation":        map[string]any{"auto1": map[string]any{"id": "auto1", "action_ids": []string{"act1"}, "properties": map[string]any{"name": value, "icon": value}}},
		"automation_action": map[string]any{"act1": map[string]any{"id": "act1", "type": "open_page", "config": map[string]any{"target": map[string]any{"type": "url", "url": value, "pageId": value}}}},
	})
	var problems []string
	for _, signed := range []bool{false, true} {
		out, err := RenderPage(RenderInput{
			RecordMap:                    recordMap,
			PageID:                       sweepRootID,
			ResourceSlug:                 "site",
			PagePaths:                    map[string]string{sweepRootID: "", sweepTargetID: sweepTargetID},
			AssetURLs:                    map[string]string{sweepTargetID + ":icon": "/assets/icon.png"},
			UnsafeRenderNotionSignedURLs: signed,
		})
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if problem := strictHTMLProblem(out); problem != "" {
			problems = append(problems, fmt.Sprintf("signed URLs %v: %s", signed, problem))
		}
		// The foreign host may be the target of an https link or image, or text.
		for _, bad := range []string{`src="//zq`, `href="//zq`, `src="http://zq`, `<iframe title="zqhost`} {
			if strings.Contains(out, bad) {
				problems = append(problems, "output contains "+bad)
			}
		}
		if chrome := SplitReaderChrome(out); len(chrome.Body)+len(chrome.Cover)+len(chrome.Icon) != len(out) {
			problems = append(problems, "SplitReaderChrome changed the amount of HTML")
		}
	}
	return problems
}

func TestRenderPageKeepsHostileValuesOutOfTheMarkup(t *testing.T) {
	for i, value := range hostileValues {
		t.Run(fmt.Sprintf("value %d", i), func(t *testing.T) {
			t.Parallel()
			problems := hostilePageProblems(t, value, hostileBlockTypes)
			if len(problems) == 0 {
				return
			}
			// Render the block types one by one to name those at fault.
			named := false
			for _, blockType := range hostileBlockTypes {
				for _, problem := range hostilePageProblems(t, value, []string{blockType}) {
					named = true
					t.Errorf("type %q value %q: %s", blockType, value, problem)
				}
			}
			if !named {
				t.Errorf("value %q, all block types on one page: %s", value, strings.Join(problems, "; "))
			}
		})
	}
}

func TestStrictHTMLGrammarRejectsUnsafeMarkup(t *testing.T) {
	for _, bad := range []string{
		`<p>x</p><img src=x onerror=alert(1)>`,
		`<p onclick="x">x</p>`,
		`<script>alert(1)</script>`,
		`<a href="javascript:alert(1)">x</a>`,
		`<a href="//evil.example/">x</a>`,
		`<a href="/logout">x</a>`,
		`<img src="http://evil.example/a.png">`,
		`<iframe src="https://evil.example/"></iframe>`,
		`<iframe src="https://www.youtube-nocookie.com/embed/../x"></iframe>`,
		`<p style="background:url(https://evil.example)">x</p>`,
		`<p id="login">x</p>`,
		`<p>a > b</p>`,
		`<p>a < b</p>`,
	} {
		if strictHTMLProblem(bad) == "" {
			t.Errorf("the grammar accepted %s", bad)
		}
	}
	good := `<div class="notion-body"><p style="--notion-media-width:300px">a &lt; b</p><a href="#notion-abc">x</a><a href="/site/x">y</a><img src="https://ok.example/a.png" alt=""><iframe src="https://www.youtube-nocookie.com/embed/x" allowfullscreen></iframe></div>`
	if problem := strictHTMLProblem(good); problem != "" {
		t.Errorf("the grammar refused good HTML: %s", problem)
	}
}

// Block IDs are not always UUIDs. One with spaces would be read as several IDs
// by aria-labelledby and aria-controls, which could then name any element of
// the host page.
func TestElementIDsHoldOneToken(t *testing.T) {
	const rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	hostile := "x site-header csrf-token"
	recordMap := marshalRecordMap(t, map[string]any{
		rootID: map[string]any{"id": rootID, "type": "page", "content": []string{"todo", "head", "tabs", "toc"}},
		"todo": map[string]any{"id": hostile, "type": "to_do", "properties": map[string]any{"title": [][]any{{"Task"}}}},
		"head": map[string]any{"id": hostile, "type": "header", "properties": map[string]any{"title": [][]any{{"Heading"}}}},
		"tabs": map[string]any{"id": hostile, "type": "tab", "content": []string{"tab1"}},
		"tab1": map[string]any{"id": "tab1", "type": "tab", "properties": map[string]any{"title": [][]any{{"One"}}}},
		"toc":  map[string]any{"id": "toc", "type": "table_of_contents"},
	})
	out, err := RenderPage(RenderInput{RecordMap: recordMap, PageID: rootID})
	if err != nil {
		t.Fatal(err)
	}
	found := strictAttr.FindAllStringSubmatch(out, -1)
	checked := 0
	for _, m := range found {
		switch m[1] {
		case "id", "aria-labelledby", "aria-controls", "data-notion-tab-target":
			checked++
			if value := html.UnescapeString(m[2]); strings.ContainsAny(value, " \t\r\n") {
				t.Errorf(`%s="%s" holds more than one token`, m[1], value)
			}
		}
	}
	if checked == 0 {
		t.Fatalf("the page has no element IDs to check: %s", out)
	}
}
