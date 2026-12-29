package notion

import (
	"strings"
	"testing"
)

func TestRelativeOutline(t *testing.T) {
	blocks := map[string]any{}
	var ids []string
	for i, kind := range []string{"table_of_contents", "sub_header", "sub_sub_header", "sub_header", "header", "sub_sub_header", "header_4"} {
		id := hardeningID('b', i)
		ids = append(ids, id)
		blocks[id] = map[string]any{"id": id, "type": kind, "format": map[string]any{"block_color": "blue"}, "properties": map[string]any{"title": [][]string{{"Title"}}}}
	}
	blocks[databasePageID] = map[string]any{"type": "page", "content": ids}
	got := renderXSSPage(t, RenderInput{RecordMap: marshalRecordMap(t, blocks), PageID: databasePageID})
	assertContains(t, got, `<h5`)
	for _, want := range []string{`<nav class="notion-toc notion-color--blue" aria-label="Table of contents"`, `level-2`, `level-3`, `level-2`, `level-2`, `level-3`, `level-4`} {

		_, rest, ok := strings.Cut(got, want)
		if !ok {
			t.Fatalf("missing %s in %s", want, got)
		}
		got = rest
	}
}

func TestCodeWrapAndLanguages(t *testing.T) {
	for label, token := range map[string]string{"C#": "csharp", "C++": "cpp", "F#": "fsharp", "Plain Text": "plaintext", "Objective-C": "objectivec", "Visual Basic": "visual-basic", "VB.Net": "vbnet", "Go": "go", "Java/C/C++/C#": "clike", "JavaScript": "javascript", "Shell": "bash", "TypeScript": "typescript"} {
		for _, wrap := range []bool{true, false} {
			got := renderMediaBlock(t, map[string]any{"type": "code", "format": map[string]any{"code_language": label, "code_wrap": wrap}}, nil)
			for _, want := range []string{`<pre tabindex="0" role="region" aria-label="Code"`, `language-` + token + `"`} {
				if !strings.Contains(got, want) {
					t.Errorf("%s missing %s", label, want)
				}
			}
			if strings.Contains(got, "notion-code--wrap") != wrap {
				t.Errorf("%s wrap=%v", label, wrap)
			}
		}
	}
}

func TestBodyDirectionSpacingAndDisclosure(t *testing.T) {
	for kind, want := range map[string]string{"text": "  مرحبا  \t123", "toggle": `aria-label="Details"`, "quote": "notion-quote--large", "callout": "<details", "table": `tabindex="0" role="region" aria-label="Table"`, "header": `aria-label="Details"`, "unsupported": "notion-color--red"} {
		t.Run(kind, func(t *testing.T) {
			label := "  مرحبا  \t123"
			if kind == "header" || kind == "toggle" {
				label = ""
			}
			got := renderMediaBlock(t, map[string]any{"type": kind, "format": map[string]any{"quote_size": "large", "block_color": "red", "toggleable": true}, "properties": map[string]any{"title": [][]string{{label}}}}, nil)
			assertContains(t, got, want)
			if kind != "table" {
				assertContains(t, got, `dir="auto"`)
			}
			assertNotContains(t, got, ">Details<")
		})
	}
	for _, style := range []string{".notion-code--wrap pre", "white-space: pre-wrap", ".notion-body h5", ".notion-quote--large"} {
		assertContains(t, StyleCSS(), style)
	}
}

func TestOldUserDecorationAndAuthorDate(t *testing.T) {
	rm := findingText([]any{"‣", []any{"u", databaseRowID}}, []any{"‣", []any{[]any{"d", map[string]any{"start_date": "2026-11-30", "start_time": "14:30", "date_format": "YYYY-MM-DD", "time_format": "HH:mm"}}}})
	rm["notion_user"] = map[string]any{databaseRowID: map[string]any{"name": "Author"}}
	got := renderFinding(t, rm, databasePageID)
	assertContains(t, got, "@Author")
	assertContains(t, got, `datetime="2026-11-30T14:30">2026-11-30 14:30`)
	assertNotContains(t, got, databaseRowID)
}

func TestTemplateAndTranscriptChildrenAreNotBodyText(t *testing.T) {
	for _, kind := range []string{"factory", "transcription"} {
		raw := marshalRecordMap(t, map[string]any{
			"root":      map[string]any{"type": "page", "content": []string{"toc", "container"}},
			"toc":       map[string]any{"type": "table_of_contents"},
			"container": map[string]any{"type": kind, "properties": map[string]any{"title": [][]string{{"Label"}}}, "content": []string{"hidden"}},
			"hidden":    map[string]any{"id": "hidden", "type": "header", "properties": map[string]any{"title": [][]string{{"Internal notes"}}}},
		})
		in := RenderInput{PageID: "root", RecordMap: raw}
		assertContains(t, renderXSSPage(t, in), "Internal notes")
		in.HideTemplateAndTranscriptChildren = true
		got := renderXSSPage(t, in)
		assertContains(t, got, "Label")
		assertNotContains(t, got, "Internal notes")
	}
}
