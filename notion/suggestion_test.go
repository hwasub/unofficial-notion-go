package notion

import (
	"strings"
	"testing"
)

func TestSuggestedTextForDisplay(t *testing.T) {
	draft := []any{"SECRETDRAFT", []any{[]any{"si", "x"}}}
	title := []any{[]any{"Visible "}, draft}
	image := []any{[]any{"https://example.com/photo.png"}}
	math := []any{title[0], []any{"‣", []any{[]any{"e", "SECRETDRAFT"}, []any{"si", "x"}}}}
	for _, tc := range []struct {
		kind, field, want string
		value             any
	}{
		{"code", "title", "<code>Visible </code>", title},
		{"equation", "title", `data-tex="Visible "`, title},
		{"equation", "equation", `data-tex="Visible "`, math},
		{"image", "caption", `<figcaption>Visible</figcaption>`, title},
		{"image", "alt_text", `alt="Visible"`, title},
		{"header", "title", ">Visible </h2>", title},
	} {
		t.Run(tc.kind+"/"+tc.field, func(t *testing.T) {
			props := map[string]any{tc.field: tc.value}
			if tc.kind == "image" {
				props["source"] = image
			}
			got := renderMediaBlock(t, map[string]any{"type": tc.kind, "properties": props}, nil)
			assertContains(t, got, tc.want)
			assertNotContains(t, got, "SECRETDRAFT")
		})
	}

	row := block{ID: databaseRowID, Type: "page", Properties: map[string]any{"title": title, "long": []any{[]any{strings.Repeat("Visible ", 6)}, draft}}}
	rm := recordMap{Block: map[string]block{databaseRowID: row}}
	coll := collection{Schema: map[string]collectionProperty{"long": {Type: "text"}}}
	for name, got := range map[string]string{
		"relation":         renderCollectionRelation(richMentions("p", databaseRowID), rm, RenderInput{}),
		"relation heading": collectionGroupHeading(rm, collectionGroup{ValueType: "relation", Label: databaseRowID}, RenderInput{}),
		"tooltip":          collectionCellTooltip(row, coll, "long", false),
		"formula":          computedPlainText(title),
		"select":           renderCollectionPills(collectionPlainValues(title)),
		"title":            richText(pageTitleValue(rm, row)),
	} {
		t.Run(name, func(t *testing.T) {
			assertContains(t, got, "Visible")
			assertNotContains(t, got, "SECRETDRAFT")
		})
	}
}

func TestSuggestionDoesNotChangeRawValues(t *testing.T) {
	const address = "https://example.com/image.png"
	value := []any{[]any{"https://example.com/"}, []any{"image.png", []any{[]any{"si", "x"}}}}
	b := block{Properties: map[string]any{"source": value, "field": value}}
	if got := blockSource(b); got != address {
		t.Error(got)
	}
	for _, kind := range []string{"text", "select", "url"} {
		if labels := collectionGroupRowLabels(value, collectionProperty{Type: kind}); len(labels) != 1 || labels[0] != address {
			t.Error(kind, labels)
		}
	}
	got := collectionPropertyHTML(recordMap{}, b, collection{Schema: map[string]collectionProperty{"field": {Type: "unique_id"}}}, "field", RenderInput{})
	assertContains(t, got, address)
	got = renderCollectionComputedSingleValue(value, "unique_id", collectionProperty{}, recordMap{}, RenderInput{})
	assertContains(t, got, address)
}

func TestSuggestedPropertyLinks(t *testing.T) {
	for _, tc := range []struct{ kind, before, after, label, href string }{
		{"url", "https://example.com/", "report", "example.com/report", "https://example.com/report"},
		{"email", "ada", "@example.org", "ada@example.org", "mailto:ada@example.org"},
		{"phone_number", "+1 202 ", "555 0123", "+1 202 555 0123", "tel:+12025550123"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			value := []any{[]any{tc.before}, []any{"999999999999999999999999999999999", []any{[]any{"si", "x"}}}, []any{tc.after}}
			row := block{Properties: map[string]any{"field": value}}
			coll := collection{Schema: map[string]collectionProperty{"field": {Type: tc.kind}}}
			for _, got := range []string{
				collectionPropertyHTML(recordMap{}, row, coll, "field", RenderInput{}),
				renderCollectionComputedProperty(value, collectionProperty{ResultType: tc.kind}, recordMap{}, RenderInput{}),
				renderCollectionComputedSingleValue(value, tc.kind, collectionProperty{}, recordMap{}, RenderInput{}),
			} {
				assertContains(t, got, `href="`+tc.href+`"`)
				assertContains(t, got, ">"+tc.label+"</a>")
				assertNotContains(t, got, "9999")
			}
			assertNotContains(t, collectionCellTooltip(row, coll, "field", false), "9999")
		})
	}
}

func TestSuggestedFilesAreOmitted(t *testing.T) {
	draft := []any{"draft.pdf", []any{[]any{"a", "https://example.com/draft.pdf"}, []any{"si", "x"}}}
	accepted := []any{"report.pdf", []any{[]any{"a", "https://example.com/report.pdf"}}}
	input := RenderInput{AssetURLs: map[string]string{"draft.pdf": "/draft.pdf", "report.pdf": "/report.pdf"}}
	if got := renderCollectionFiles([]any{draft}, recordMap{}, input); got != "" {
		t.Errorf("suggested file: %s", got)
	}
	got := renderCollectionFiles([]any{draft, []any{","}, accepted}, recordMap{}, input)
	assertContains(t, got, `href="/report.pdf"`)
	assertNotContains(t, got, "draft")
}
