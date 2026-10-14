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
