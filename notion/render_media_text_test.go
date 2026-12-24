package notion

import (
	"strings"
	"testing"
)

const (
	mediaBlockID     = "99999999-9999-4999-8999-999999999999"
	uploadedVideo    = "attachment:59d0c72c-1f2f-4d5a-9a8b-0123456789ab:화면.mov"
	uploadedImage    = "attachment:59d0c72c-1f2f-4d5a-9a8b-0123456789ab:화면.png"
	uploadedDocument = "attachment:59d0c72c-1f2f-4d5a-9a8b-0123456789ab:보고서.xlsx"
)

func renderMediaBlock(t *testing.T, media map[string]any, assetURLs map[string]string) string {
	t.Helper()
	media["id"] = mediaBlockID
	page, err := RenderPage(RenderInput{
		RecordMap: marshalRecordMap(t, map[string]any{
			databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{mediaBlockID}},
			mediaBlockID:   media,
		}),
		PageID:    databasePageID,
		AssetURLs: assetURLs,
	})
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestRenderPageNamesUploads(t *testing.T) {
	stored := map[string]string{mediaBlockID: "/assets/1"}
	for _, tc := range []struct {
		name       string
		blockType  string
		properties map[string]any
		assetURLs  map[string]string
		want       string
	}{
		{"image", "image", map[string]any{"source": uploadedImage}, stored, `alt="화면.png"`},
		{"image with a title", "image", map[string]any{"source": uploadedImage, "title": "월간 매출.png"}, stored, `alt="월간 매출.png"`},
		{"image with a caption", "image", map[string]any{"source": uploadedImage, "title": "image.png", "caption": "월간 매출"}, stored, `alt="월간 매출"`},
		{"image found by its source", "image", map[string]any{"source": uploadedImage}, map[string]string{uploadedImage: "/assets/2"}, `src="/assets/2"`},
		{"video", "video", map[string]any{"source": uploadedVideo}, stored, `<video controls preload="metadata" src="/assets/1" aria-label="화면.mov"></video><figcaption>화면.mov</figcaption>`},
		{"video with a caption", "video", map[string]any{"source": uploadedVideo, "caption": "시연"}, stored, `aria-label="시연"></video><figcaption>시연</figcaption>`},
		{"audio", "audio", map[string]any{"source": uploadedVideo}, stored, `<audio controls preload="metadata" src="/assets/1" aria-label="화면.mov"></audio>`},
		{"file", "file", map[string]any{"source": uploadedDocument}, stored, `<span class="notion-file__name">보고서.xlsx</span>`},
		{"PDF", "pdf", map[string]any{"source": strings.Replace(uploadedDocument, ".xlsx", ".pdf", 1)}, map[string]string{mediaBlockID: "/assets/3f2a.pdf"}, `<figcaption><a href="/assets/3f2a.pdf">보고서.pdf</a></figcaption>`},
		{"video that is not stored", "video", map[string]any{"source": uploadedVideo}, nil, `<span class="notion-file__placeholder"><span class="notion-file__icon" aria-hidden="true"></span><span class="notion-file__name">화면.mov</span></span>`},
		{"audio that is not stored", "audio", map[string]any{"source": uploadedVideo}, nil, `<span class="notion-file__name">화면.mov</span></span>`},
		{"file that is not stored", "file", map[string]any{"source": uploadedDocument, "title": "보고서"}, nil, `<p class="notion-file notion-file--unavailable"><span class="notion-file__placeholder"><span class="notion-file__icon" aria-hidden="true"></span><span class="notion-file__name">보고서</span></span></p>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			properties := map[string]any{}
			for key, value := range tc.properties {
				properties[key] = [][]any{{value}}
			}
			html := renderMediaBlock(t, map[string]any{"type": tc.blockType, "properties": properties}, tc.assetURLs)
			assertContains(t, html, tc.want)
			assertNotContains(t, html, "59d0c72c")
		})
	}
}

func TestFileLabelDropsAttachmentID(t *testing.T) {
	for raw, want := range map[string]string{
		uploadedImage: "화면.png",
		"attachment:59d0c72c1f2f4d5a9a8b0123456789ab:a.png":          "a.png",
		"attachment:59d0c72c-1f2f-4d5a-9a8b-0123456789ab:Q1: 매출.png": "Q1: 매출.png",
		"attachment:59d0c72c-1f2f-4d5a-9a8b-0123456789ab:100%25.png": "100%.png",
		"attachment:59d0c72c-1f2f-4d5a-9a8b-0123456789ab:100%.png":   "100%.png",
		"attachment:hero.png":        "hero.png",
		"attachment:notes: June.txt": "notes: June.txt",
	} {
		if got := fileLabel(raw); got != want {
			t.Errorf("fileLabel(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestRenderPageNamesCardCovers(t *testing.T) {
	const coverURL = "https://www.notion.so/images/page-cover/met_canaletto.jpg"
	for _, tc := range []struct {
		name  string
		cover map[string]any
		title string
		want  string
	}{
		{"page cover", nil, "여름 <여행>", `alt="여름 &lt;여행&gt;"`},
		{"chosen page cover", map[string]any{"type": "page_cover"}, "여름 여행", `alt="여름 여행"`},
		{"image in the page", map[string]any{"type": "page_content"}, "여름 여행", `alt="여름 여행"`},
		{"file property", map[string]any{"type": "property", "property": "photo"}, "여름 여행", `alt="여름 여행"`},
		{"row without a title", nil, "", `alt="제목 없음"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recordMap := databaseRecordMap(map[string]any{
				databaseBlockID: map[string]any{"id": databaseBlockID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseListViewID}},
				mediaBlockID:    map[string]any{"id": mediaBlockID, "type": "image", "properties": map[string]any{"source": [][]string{{uploadedImage}}}},
			})
			recordMap["block"].(map[string]any)[databaseRowID] = map[string]any{
				"id":         databaseRowID,
				"type":       "page",
				"content":    []string{mediaBlockID},
				"format":     map[string]any{"page_cover": coverURL},
				"properties": map[string]any{"title": [][]string{{tc.title}}, "photo": [][]string{{uploadedImage}}},
			}
			recordMap["collection_view"].(map[string]any)[databaseListViewID] = map[string]any{
				"id": databaseListViewID, "type": "gallery", "format": map[string]any{"gallery_cover": tc.cover},
			}
			html, err := RenderPage(RenderInput{
				RecordMap: marshalRecordMapObject(t, recordMap),
				PageID:    databaseBlockID,
				AssetURLs: map[string]string{coverURL: "/assets/cover", uploadedImage: "/assets/1", mediaBlockID: "/assets/1"},
				T: func(key, fallback string) string {
					if key == "notion.untitled" {
						return "제목 없음"
					}
					return fallback
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			assertContains(t, html, `<a class="notion-collection-card__cover-link"`)
			assertContains(t, html, tc.want)
			assertNotContains(t, html, `alt=""`)
		})
	}
}

func TestRenderPageShowsCaptionsOfLinksAndFiles(t *testing.T) {
	const caption = `<figcaption>캡션 <strong>&lt;텍스트&gt;</strong></figcaption></figure>`
	for _, tc := range []struct {
		name      string
		media     map[string]any
		source    string
		assetURLs map[string]string
		want      []string
	}{
		{name: "bookmark", media: map[string]any{"type": "bookmark"}, source: "https://example.com/post", want: []string{`<figure class="notion-bookmark notion-bookmark--bookmark"><a href="https://example.com/post"`, `</a>` + caption}},
		{name: "embed without a player", media: map[string]any{"type": "embed"}, source: "https://example.com/widget", want: []string{`<figure class="notion-bookmark notion-bookmark--embed">`, `</a>` + caption}},
		{name: "audio link", media: map[string]any{"type": "audio"}, source: "https://example.com/talk.mp3", want: []string{`</a>` + caption}},
		{name: "post", media: map[string]any{"type": "tweet"}, source: "https://x.com/notion/status/1234567890", want: []string{`<figure class="notion-tweet"><a href="https://x.com/notion/status/1234567890"`, `</a>` + caption}},
		{
			name:  "drive card",
			media: map[string]any{"type": "drive", "format": map[string]any{"drive_properties": map[string]any{"title": "예산", "url": "https://docs.google.com/spreadsheets/d/abc/edit"}}},
			want:  []string{`<figure class="notion-google-drive">`, `</a>` + caption},
		},
		{
			name:  "linked issue",
			media: map[string]any{"type": "external_object_instance", "format": map[string]any{"original_url": "https://github.com/makenotion/notion-sdk-js/pull/1", "attributes": []any{map[string]any{"id": "title", "values": []any{"Fix"}}}}},
			want:  []string{`<figure class="notion-external-object`, `</a>` + caption},
		},
		{name: "file link", media: map[string]any{"type": "file"}, source: "https://example.com/files/report.xlsx", want: []string{`<figure class="notion-file"><a href="https://example.com/files/report.xlsx"`, `<span class="notion-file__name">report.xlsx</span></a>` + caption}},
		{name: "file that is not stored", media: map[string]any{"type": "file"}, source: uploadedDocument, want: []string{`<figure class="notion-file notion-file--unavailable"><span class="notion-file__placeholder">`, `</span></span>` + caption}},
		{
			name:      "PDF",
			media:     map[string]any{"type": "pdf"},
			source:    "https://file.notion.so/f/f/1/2/%EC%95%88%EB%82%B4.pdf",
			assetURLs: map[string]string{mediaBlockID: "/assets/%EC%95%88%EB%82%B4.pdf"},
			want:      []string{`<figcaption>캡션 <strong>&lt;텍스트&gt;</strong><br><a href="/assets/%EC%95%88%EB%82%B4.pdf">안내.pdf</a></figcaption></figure>`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			properties := map[string]any{"caption": []any{[]any{"캡션 "}, []any{"<텍스트>", []any{[]any{"b"}}}}}
			if tc.source != "" {
				properties["source"] = [][]string{{tc.source}}
			}
			tc.media["properties"] = properties
			html := renderMediaBlock(t, tc.media, tc.assetURLs)
			for _, want := range tc.want {
				assertContains(t, html, want)
			}
			if got := strings.Count(html, "&lt;텍스트&gt;"); got != 1 {
				t.Errorf("caption appears %d times: %s", got, html)
			}

			delete(properties, "caption")
			withoutCaption := renderMediaBlock(t, tc.media, tc.assetURLs)
			if tc.name != "PDF" {
				assertNotContains(t, withoutCaption, "<figcaption>")
			}
		})
	}
}

func TestRenderPageKeepsCodeVerbatim(t *testing.T) {
	html := renderMediaBlock(t, map[string]any{"type": "code", "properties": map[string]any{
		"title":    [][]string{{"    if x:\n        "}, {"y()  \n    return 1\n\n"}},
		"language": [][]string{{"Python"}},
	}}, nil)
	assertContains(t, html, "<pre><code class=\"language-python\">    if x:\n        y()  \n    return 1</code></pre>")
}
