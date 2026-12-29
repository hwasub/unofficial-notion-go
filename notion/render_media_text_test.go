package notion

import (
	"net/url"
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
		{name: "audio link", media: map[string]any{"type": "audio"}, source: "https://example.com/talk.mp3", want: []string{`<audio controls preload="metadata" src="https://example.com/talk.mp3"`, `<figcaption>캡션 <strong>&lt;텍스트&gt;</strong><br><a href="https://example.com/talk.mp3" rel="noopener noreferrer">talk.mp3</a></figcaption>`}},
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
			wantCount := 1
			if tc.name == "audio link" {
				wantCount = 2
				assertContains(t, html, `aria-label="캡션 &lt;텍스트&gt;"`)
			}
			if got := strings.Count(html, "&lt;텍스트&gt;"); got != wantCount {
				t.Errorf("caption appears %d times: %s", got, html)
			}

			delete(properties, "caption")
			withoutCaption := renderMediaBlock(t, tc.media, tc.assetURLs)
			if tc.name == "audio link" {
				assertContains(t, withoutCaption, `<figcaption><a href="https://example.com/talk.mp3"`)
			} else if tc.name != "PDF" {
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
	assertContains(t, html, "<pre tabindex=\"0\" role=\"region\" aria-label=\"Code\"><code class=\"language-python\">    if x:\n        y()  \n    return 1</code></pre>")
}

func TestPageWidthAndExternalPlayers(t *testing.T) {
	for _, fn := range []func(block) string{mediaStyle, embedStyle} {
		for _, flag := range []string{"", "block_page_width", "block_full_width"} {
			got := fn(block{Format: map[string]any{flag: true, "block_width": 420}})
			if strings.Contains(got, "420px") != (flag == "") {
				t.Errorf("%s = %q", flag, got)
			}
		}
	}
	for _, tc := range []struct {
		kind, src string
		player    bool
	}{
		{"video", "https://example.org/clip.MP4?v=4", true},
		{"audio", "https://example.org/audio.ogg", true},
		{"video", "http://example.org/clip.mp4", false},
		{"video", "https://example.org/watch?clip.mp4", false},
		{"audio", "https://file.notion.so/audio.mp3", false},
		{"video", "https://notion.so/clip.mp4", false},
	} {
		got := renderMediaBlock(t, map[string]any{"type": tc.kind, "properties": map[string]any{"source": tc.src}}, nil)
		if strings.Contains(got, "<"+tc.kind+" controls") != tc.player {
			t.Error(got)
		}
		if tc.player {
			assertContains(t, got, `<figcaption><a href="`+tc.src+`"`)
		}
	}
}

func TestNotionFileCards(t *testing.T) {
	const bucket = "https://prod-files-secure.s3.us-west-2.amazonaws.com/a/b/"
	const signature = "?X-Amz-Signature=CANARY"
	const proxy = "https://www.notion.so/image/"
	encoded := bucket + url.PathEscape("a%26b.png")
	for kind := range strings.FieldsSeq("bookmark embed drive tweet figma gist maps miro typeform replit codepen excalidraw external_object_instance unknown_widget") {
		t.Run(kind, func(t *testing.T) {
			props := map[string]any{
				"title":       [][]string{{"Example <title>"}},
				"description": [][]string{{"Description & details"}},
				"caption":     [][]string{{"My caption"}},
			}
			card := map[string]any{"type": kind, "properties": props, "format": map[string]any{
				"bookmark_icon":  "https://cdn.example.org/icon.png",
				"bookmark_cover": "https://cdn.example.org/cover.jpg",
			}}
			empty := renderMediaBlock(t, card, nil)
			assertNotContains(t, empty, "notion-bookmark")
			if strings.Contains(empty, "Example &lt;title&gt;") != (kind == "unknown_widget") {
				t.Errorf("missing address: %s", empty)
			}
			render := func(link string) string {
				t.Helper()
				props["link"] = [][]string{{link}}
				got := renderMediaBlock(t, card, nil)
				assertContains(t, got, `<figure class="notion-bookmark`)
				for _, bad := range []string{"<a ", "<iframe", "amazonaws.com", "notion.so", "CANARY"} {
					assertNotContains(t, got, bad)
				}
				return got
			}
			for _, suffix := range []string{"", signature} {
				got := render(bucket + "c.pdf" + suffix)
				assertContains(t, got, "<strong>Example &lt;title&gt;</strong>")
				assertContains(t, got, `class="notion-bookmark__description">Description &amp; details</span>`)
				assertContains(t, got, "<figcaption>My caption</figcaption>")
				assertContains(t, got, `src="https://cdn.example.org/icon.png"`)
				assertContains(t, got, `src="https://cdn.example.org/cover.jpg"`)
			}
			delete(props, "title")
			for link, name := range map[string]string{
				bucket + "c.pdf" + signature: "c.pdf",
				encoded:                      "a&amp;b.png",
				proxy + url.QueryEscape(encoded+signature):                          "a%26b.png",
				proxy + url.QueryEscape(proxy+url.QueryEscape(encoded)) + signature: "a%26b.png",
			} {
				assertContains(t, render(link), "<strong>"+name+"</strong>")
			}
		})
	}
}

func TestNotionFileCardMetadata(t *testing.T) {
	const file = "https://file.notion.so/report.pdf?signature=CANARY"
	for kind, format := range map[string]map[string]any{
		"drive": {"drive_properties": map[string]any{
			"url": file, "title": "Report", "icon": "https://example.org/icon.png", "thumbnail": "https://example.org/cover.jpg",
		}},
		"external_object_instance": {"original_url": file, "attributes": []any{
			map[string]any{"id": "title", "values": []string{"Report"}},
			map[string]any{"id": "avatar_url", "values": []string{file}},
		}},
	} {
		assets := map[string]string{mediaBlockID + ":avatar_url": "https://example.org/icon.png"}
		got := renderMediaBlock(t, map[string]any{"type": kind, "format": format}, assets)
		assertContains(t, got, "<strong>Report</strong>")
		assertContains(t, got, `src="https://example.org/icon.png"`)
		if kind == "drive" {
			assertContains(t, got, `src="https://example.org/cover.jpg"`)
		}
		assertNotContains(t, got, "<a ")
		assertNotContains(t, got, "CANARY")
	}
}
