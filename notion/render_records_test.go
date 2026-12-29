package notion

import (
	"strings"
	"testing"
)

func TestRenderPageResolvesUserMentionNames(t *testing.T) {
	const (
		rootID  = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		textID  = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		knownID = "11111111-1111-1111-1111-111111111111"
		otherID = "22222222-2222-2222-2222-222222222222"
	)
	recordMap := marshalRecordMapObject(t, map[string]any{
		"block": map[string]any{
			rootID: map[string]any{"id": rootID, "type": "page", "content": []string{textID}},
			textID: map[string]any{"id": textID, "type": "text", "properties": map[string]any{
				"title": []any{
					[]any{"Ask "},
					[]any{"‣", []any{[]any{"u", strings.ReplaceAll(knownID, "-", "")}}},
					[]any{" or "},
					[]any{"‣", []any{[]any{"u", otherID}}},
				},
			}},
		},
		"notion_user": map[string]any{
			knownID: map[string]any{"id": knownID, "name": "Mina <Park>"},
		},
	})

	html, err := RenderPage(RenderInput{RecordMap: recordMap, PageID: rootID})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, html, `<span class="notion-mention">@Mina &lt;Park&gt;</span>`)
	assertContains(t, html, `<span class="notion-mention">@Person</span>`)
}

func TestRenderCollectionPeopleResolvesUserNames(t *testing.T) {
	const userID = "22222222-2222-2222-2222-222222222222"
	rm := recordMap{NotionUser: map[string]notionUser{userID: {ID: userID, Name: "Pat"}}}
	value := []any{[]any{"‣", []any{[]any{"u", userID}}}, []any{","}, []any{"‣", []any{[]any{"u", "33333333-3333-3333-3333-333333333333"}}}}

	html := renderCollectionPeople(value, rm, RenderInput{})
	assertContains(t, html, `@Pat`)
	assertContains(t, html, `@Person`)
}

func TestRenderPageLabelsTodoCheckboxes(t *testing.T) {
	const (
		rootID  = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		todoID  = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		emptyID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	)
	recordMap := marshalRecordMap(t, map[string]any{
		rootID: map[string]any{"id": rootID, "type": "page", "content": []string{todoID, emptyID}},
		todoID: map[string]any{"id": todoID, "type": "to_do", "properties": map[string]any{
			"title": []any{[]any{"Read the "}, []any{"guide", []any{[]any{"a", "https://example.com/guide"}}}},
		}},
		emptyID: map[string]any{"id": emptyID, "type": "to_do"},
	})

	html, err := RenderPage(RenderInput{
		RecordMap: recordMap,
		PageID:    rootID,
		T: func(key, fallback string) string {
			if key == "notion.todo" {
				return "할 일"
			}
			return fallback
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, html, `<input type="checkbox" disabled aria-labelledby="notion-todo-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"> <span class="notion-todo__text" id="notion-todo-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb">Read the <a`)
	assertContains(t, html, `<input type="checkbox" disabled aria-label="할 일"> <span class="notion-todo__text" id="notion-todo-cccccccccccccccccccccccccccccccc"></span>`)
}

func TestRenderPageResolvesMentionsInLinkedTitles(t *testing.T) {
	const (
		rootID   = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		linkedID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		otherID  = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		userID   = "11111111-1111-1111-1111-111111111111"
	)
	recordMap := marshalRecordMapObject(t, map[string]any{
		"block": map[string]any{
			rootID: map[string]any{"id": rootID, "type": "page", "content": []string{linkedID}},
			linkedID: map[string]any{"id": linkedID, "type": "page", "parent_id": rootID, "properties": map[string]any{
				"title": []any{[]any{"Star", []any{[]any{"ce", "star"}}}, []any{"Notes for "}, []any{"‣", []any{[]any{"u", userID}}}, []any{" and "}, []any{"‣", []any{[]any{"p", otherID}}}},
			}},
			otherID: map[string]any{"id": otherID, "type": "page", "properties": map[string]any{"title": []any{[]any{"Other"}}}},
		},
		"custom_emojis": map[string]string{"star": "https://example.com/star.svg"},
		"notion_user":   map[string]any{userID: map[string]any{"id": userID, "name": "Pat"}},
	})
	html, err := RenderPage(RenderInput{RecordMap: recordMap, PageID: rootID, PagePaths: map[string]string{linkedID: "linked", otherID: "other"}, ResourceSlug: "doc"})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, html, "@Pat")
	assertContains(t, html, `<img class="notion-custom-emoji" src="https://example.com/star.svg" loading="lazy" decoding="async" alt="Star">`)
	if strings.Count(html, "<a") != 1 {
		t.Fatalf("linked page title nests links: %s", html)
	}
}

func TestRenderPageKeepsTodoLabelIDsUniqueAcrossTransclusions(t *testing.T) {
	const (
		rootID      = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		containerID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		todoID      = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		referenceID = "dddddddd-dddd-dddd-dddd-dddddddddddd"
	)
	recordMap := marshalRecordMap(t, map[string]any{
		rootID:      map[string]any{"id": rootID, "type": "page", "content": []string{containerID, referenceID}},
		containerID: map[string]any{"id": containerID, "type": "transclusion_container", "content": []string{todoID}},
		todoID:      map[string]any{"id": todoID, "type": "to_do", "properties": map[string]any{"title": []any{[]any{"Ship"}}}},
		referenceID: map[string]any{"id": referenceID, "type": "transclusion_reference", "format": map[string]any{"transclusion_reference_pointer": map[string]any{"id": containerID}}},
	})
	html, err := RenderPage(RenderInput{RecordMap: recordMap, PageID: rootID})
	if err != nil {
		t.Fatal(err)
	}
	const base = "notion-todo-cccccccccccccccccccccccccccccccc"
	assertContains(t, html, `aria-labelledby="`+base+`"`)
	assertContains(t, html, `id="`+base+`"`)
	assertContains(t, html, `aria-labelledby="`+base+`-2"`)
	assertContains(t, html, `id="`+base+`-2"`)
}

func TestRecordDecodeFallback(t *testing.T) {
	const prefix = `{"block":{"root":{"type":"page","content":["first","bad","last"]},"first":{"type":"text","properties":{"title":[["Before"]]}},"bad":{"type":"text","content":[1]},"last":{"type":"text","properties":{"title":[["After"]]}}}}`
	for _, raw := range []string{prefix, prefix + " trailing"} {
		got, err := RenderPage(RenderInput{PageID: "root", RecordMap: []byte(raw)})
		if raw != prefix {
			if err == nil || got != "" {
				t.Fatal("accepted trailing data")
			}
			continue
		}
		if err != nil || strings.Count(got, "Before") != 1 || strings.Count(got, "After") != 1 || !strings.Contains(got, "1 malformed") {
			t.Fatalf("render with damaged child: %q, %v", got, err)
		}
	}
}
