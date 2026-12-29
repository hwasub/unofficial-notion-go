package notion

import (
	"bytes"
	"html"
	"net/url"
	"strings"
	"testing"
)

func TestMappedPrivateURLAndPlayerUserInfo(t *testing.T) {
	if (RenderInput{}).mappedAssetURL("https://file.notion.com/f/f/a/b/x?signature=private") != "" {
		t.Error("private mapping allowed")
	}
	if externalPlayerURL(block{Type: "video", Properties: map[string]any{"source": []any{[]any{"https://user@example.org/file.mp4"}}}}) != "" {
		t.Error("player accepted userinfo")
	}
}

func TestEncodedFileLink(t *testing.T) {
	const source = "https://s3.us-west-2.amazonaws.com/secure.notion-static.com/id/report%3Fexp%3D30.pdf"
	const file = source + "?width=200&downloadName=R%26token%3Dguide.pdf"
	const hosted = "https://cdn.example.org/report.pdf"
	blocks := map[string]any{databasePageID: map[string]any{"id": databasePageID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}}}
	rm := databaseRecordMap(blocks)
	schema := rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["schema"].(map[string]any)
	schema["docs"] = map[string]any{"name": "Download", "type": "file"}
	props := blocks[databaseRowID].(map[string]any)["properties"].(map[string]any)
	props["docs"] = [][]any{{"Open PDF", [][]string{{"a", file}}}}
	raw := marshalRecordMapObject(t, rm)
	for _, key := range []string{source, file} {
		got, err := RenderPage(RenderInput{PageID: databasePageID, RecordMap: raw, AssetURLs: map[string]string{key: hosted}})
		if err != nil || !strings.Contains(got, `href="`+hosted+`"`) {
			t.Errorf("missing mapped file link for %q: %v, %s", key, err, got)
		}
	}
	clean, err := ScrubSnapshotForStorage(&Snapshot{Page: PageSnapshot{RecordMap: raw}, Assets: []AssetSnapshot{{Source: source}}})
	if err != nil || clean.Assets[0].Source != source || !bytes.Equal(raw, clean.Page.RecordMap) {
		t.Errorf("unsigned file changed: %v, %+v", err, clean)
	}
}

func TestAuthorTextSurvivesRenderingAndStorage(t *testing.T) {
	const file = "https://file.notion.so/f/f/s/id/guide.pdf?signature=EXAMPLE&exp=1"
	for _, text := range []string{
		"Read " + file + " here",
		"fetch('https://s3.us-west-2.amazonaws.com/secure.notion-static.com/x?X-Amz-Signature=EXAMPLE')",
		"code " + url.QueryEscape(file),
		"See " + strings.ReplaceAll(file, "/", `\/`),
		"Example https://file.notion.so/f/f/1/2/x.pngと/products?exp=30",
	} {
		parts := []any{[]any{text}}
		rm := findingText(parts...)
		blocks := rm["block"].(map[string]any)
		blocks[databasePageID].(map[string]any)["properties"] = map[string]any{"title": parts}
		for _, kind := range []string{"text", "code"} {
			blocks[findingTextID].(map[string]any)["type"] = kind
			raw := marshalRecordMapObject(t, rm)
			stored, err := scrubRecordMapSignedURLs(raw)
			if err != nil || !bytes.Equal(raw, stored) {
				t.Fatalf("storage changed %s: %v", kind, err)
			}
			if got := html.UnescapeString(renderFinding(t, rm, databasePageID)); strings.Count(got, text) != 2 {
				t.Errorf("%s lost %q: %s", kind, text, got)
			}
		}
		rm = databaseRecordMap(map[string]any{databasePageID: map[string]any{"id": databasePageID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}}})
		rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)["schema"].(map[string]any)["note"] = map[string]any{"name": "Notes", "type": "text"}
		rm["block"].(map[string]any)[databaseRowID].(map[string]any)["properties"].(map[string]any)["note"] = parts
		if got := html.UnescapeString(renderFinding(t, rm, databasePageID)); !strings.Contains(got, text) {
			t.Errorf("cell lost %q: %s", text, got)
		}
		raw := marshalRecordMapObject(t, rm)
		snap, err := ScrubSnapshotForStorage(&Snapshot{Page: PageSnapshot{RecordMap: raw, Title: text}})
		if err != nil || snap.Page.Title != text || !bytes.Equal(raw, snap.Page.RecordMap) {
			t.Errorf("storage changed %q: %v", text, err)
		}
	}
	rm := findingText([]any{file}, []any{" split: https://file.notion.so/x?"}, []any{"signature=EXAMPLE"})
	if got := html.UnescapeString(renderFinding(t, rm, databasePageID)); !strings.Contains(got, file+" split: https://file.notion.so/x?signature=EXAMPLE") {
		t.Fatal(got)
	}
	raw := marshalRecordMapObject(t, rm)
	snap, err := ScrubSnapshotForStorage(&Snapshot{Page: PageSnapshot{RecordMap: raw, Title: file}, Assets: []AssetSnapshot{{Source: file, SignedURL: file, Filename: file}}})
	if err != nil {
		t.Fatal(err)
	}
	want := marshalRecordMapObject(t, findingText([]any{"attachment:id:guide.pdf"}, []any{" split: https://file.notion.so/x?"}, []any{"signature=EXAMPLE"}))
	if !bytes.Equal(snap.Page.RecordMap, want) || snap.Page.Title != file || snap.Assets[0].Source != "attachment:id:guide.pdf" || snap.Assets[0].Filename != file || snap.Assets[0].SignedURL != "" {
		t.Errorf("unexpected scrub %s %+v", snap.Page.RecordMap, snap.Assets)
	}
}

func TestSignedAddressSinks(t *testing.T) {
	const file = "https://file.notion.so/f/f/space/id/picture.png?signature=CANARY"
	const s3 = "https://s3.us-west-2.amazonaws.com/secure.notion-static.com/a/picture.png?X-Amz-Signature=CANARY"
	const proxy = "https://www.notion.so/image/"
	for name, raw := range map[string]string{
		"file":                file,
		"email in file":       file + "&downloadName=a@b.com",
		"s3":                  s3,
		"public":              "https://s3.us-west-2.amazonaws.com/public.notion-static.com/emoji.png?X-Amz-Signature=CANARY",
		"image":               proxy + url.QueryEscape(s3) + "?width=200",
		"image without query": proxy + url.QueryEscape(file),
		"nested":              proxy + url.QueryEscape(proxy+url.QueryEscape(file)),
		"cdn":                 "https://img.notionusercontent.com/s3/prod-files-secure%2Fspace%2Fid%2Fpicture.png/size/w=80?tok=CANARY",
	} {
		t.Run(name, func(t *testing.T) {
			check := func(kind, got string, generatedNames bool) {
				t.Helper()
				for _, a := range strictAttr.FindAllStringSubmatch(got, -1) {
					switch a[1] {
					case "href", "src", "data-full-src", "srcset", "poster", "style":
						if strings.Contains(a[2], "CANARY") {
							t.Errorf("%s address %s", kind, a[0])
							return
						}
					}
				}
				if generatedNames && strings.Contains(got, "CANARY") {
					t.Errorf("%s generated name %.320s", kind, got)
				}
			}
			for _, kind := range append([]string{"collection_view", "collection_view_page"}, hostileBlockTypes...) {
				check(kind, renderMediaBlock(t, hostileBlock(mediaBlockID, kind, raw, nil), nil), false)
				blk := map[string]any{"type": kind,
					"properties": map[string]any{"source": [][]string{{raw}}, "link": [][]string{{raw}}},
					"format": map[string]any{"source": raw, "display_source": raw, "original_url": raw, "uri": raw,
						"drive_properties": map[string]any{"url": raw, "thumbnail": raw, "icon": raw},
						"image_hyperlink":  raw, "bookmark_icon": raw, "bookmark_cover": raw, "page_icon": raw, "page_cover": raw}}
				check(kind+" source", renderMediaBlock(t, blk, nil), true)
			}
			page := block{ID: databaseRowID, Type: "page", Format: map[string]any{"page_cover": raw, "page_icon": raw}}
			for _, local := range []string{raw, "/assets/local.png"} {
				input := RenderInput{AssetURLs: map[string]string{raw: local}}
				var artwork strings.Builder
				renderPageCover(&artwork, recordMap{}, page, input)
				renderPageIcon(&artwork, recordMap{}, page, input)
				check("page artwork", artwork.String(), true)
				check("card artwork", collectionCoverHTML(recordMap{}, page, input), true)
				if local != raw && strings.Count(artwork.String(), local) != 2 {
					t.Errorf("missing artwork: %s", artwork.String())
				}
				for _, kind := range []string{"image", "video", "audio", "pdf", "file"} {
					blk := map[string]any{"type": kind, "properties": map[string]any{"source": [][]string{{raw}}}}
					check(kind+" mapped", renderMediaBlock(t, blk, input.AssetURLs), true)
				}
			}
			check("url", renderCollectionURL(raw), false)
			for kind := range strings.FieldsSeq("title text checkbox number select multi_select status date created_time last_edited_time person people created_by last_edited_by relation formula rollup file files url email phone_number unique_id auto_increment_id unknown") {
				rm := databaseRecordMap(map[string]any{databasePageID: map[string]any{"id": databasePageID, "type": "collection_view_page", "collection_id": databaseCollectionID, "view_ids": []string{databaseTableViewID}}})
				coll := rm["collection"].(map[string]any)[databaseCollectionID].(map[string]any)
				coll["schema"].(map[string]any)["prop"] = map[string]any{"name": "Test", "type": kind}
				row := rm["block"].(map[string]any)[databaseRowID].(map[string]any)
				row["properties"].(map[string]any)["prop"] = [][]string{{raw}}
				row["format"] = map[string]any{"page_cover": raw, "page_icon": raw}
				check("property "+kind, renderFinding(t, rm, databasePageID), kind == "file" || kind == "files")
			}
		})
	}
}

func TestImageProxyFileNames(t *testing.T) {
	const proxy = "https://www.notion.so/image/"
	const file = "https://file.notion.so/file.png?signature=CANARY"
	for _, src := range []string{"/image/" + url.QueryEscape(file), proxy + url.QueryEscape(proxy+url.QueryEscape(file))} {
		if got := renderCollectionURL(src); strings.Contains(got, "<a") || got != html.EscapeString(collectionURLLabel(src)) {
			t.Errorf("url cell %s", got)
		}
		assertNotContains(t, renderEmailLink(src+"?name=a@b.com"), "mailto:")
		got := renderCollectionFiles([]any{[]any{src}}, recordMap{}, RenderInput{})
		assertContains(t, got, "<span>file.png</span>")
		assertNotContains(t, got, "CANARY")
	}
}

func TestStoredAndLiveMediaMappings(t *testing.T) {
	const file = "https://file.notion.so/f/f/space/id/picture.png?signature=CANARY"
	const s3 = "https://s3.us-west-2.amazonaws.com/secure.notion-static.com/a/picture.png"
	const signed = "https://www.notion.so/signed/https%3A%2F%2Fsecure.notion-static.com%2Fpicture.png?table=block&token=CANARY"
	const cdn = "https://img.notionusercontent.com/s3/prod-files-secure%2Fspace%2Fid%2Fpicture.png/size/w=80?tok=CANARY"
	const stable = "attachment:id:picture.png"
	for _, tc := range []struct{ live, stored string }{
		{file, stable},
		{cdn, stable},
		{s3 + "?X-Amz-Signature=CANARY", s3},
		{"https://www.notion.so/image/" + url.QueryEscape(file) + "?width=200", stable},
		{signed, signed},
		{"https://file.notion.so/f/f/space/id/보고서 1.png?signature=CANARY", "attachment:id:보고서 1.png"},
	} {
		raw := marshalRecordMap(t, map[string]any{
			databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{mediaBlockID}, "format": map[string]any{"page_icon": tc.live}},
			mediaBlockID:   map[string]any{"id": mediaBlockID, "type": "file", "properties": map[string]any{"source": [][]string{{tc.live}}}},
		})
		live := &Snapshot{Page: PageSnapshot{PageID: databasePageID, RecordMap: raw},
			Assets: []AssetSnapshot{{BlockID: mediaBlockID, Source: tc.live}, {BlockID: databasePageID + ":icon", Source: tc.live}}}
		stored, err := ScrubSnapshotForStorage(live)
		if err != nil || stored.Assets[0].Source != tc.stored {
			t.Fatalf("storage for %q: %v, %+v", tc.live, err, stored)
		}
		for _, snap := range []*Snapshot{live, stored} {
			input := InputForSnapshot(snap)
			for i, want := range []string{`href="/assets/mapped.png"`, `src="/assets/mapped.png"`} {
				asset := snap.Assets[i]
				for _, key := range append(asset.Keys(), tc.stored) {
					input.AssetURLs = map[string]string{key: "/assets/mapped.png", "": "/wrong"}
					got, err := RenderPage(input)
					if err != nil || !strings.Contains(got, want) || strings.Contains(got, "/wrong") {
						t.Errorf("source %q, key %q: %v, %s", asset.Source, key, err, got)
					}
				}
			}
		}
	}
}

func TestAuthorTextInLabelsAndAttributes(t *testing.T) {
	const text = "See https://file.notion.so/x?signature=EXAMPLE&exp=1 here"
	const dest = "https://example.org/open"
	const local = "/assets/local.png"
	parts := []any{[]any{text}}
	render := func(kind, field string) string {
		blk := map[string]any{"type": kind, "properties": map[string]any{field: parts}}
		return renderMediaBlock(t, blk, map[string]string{mediaBlockID: local})
	}
	check := func(place, got, want string) {
		t.Helper()
		if !strings.Contains(html.UnescapeString(got), want) {
			t.Errorf("%s missing %q in %s", place, want, got)
		}
	}
	for _, field := range []string{"alt_text", "caption", "title"} {
		check("image "+field, render("image", field), `alt="`+text+`"`)
	}
	for _, field := range []string{"caption", "title"} {
		check("player "+field, render("audio", field), `aria-label="`+text+`"`)
	}
	check("file title", render("file", "title"), text)
	const address = "https://file.notion.so/x?signature=EXAMPLE"
	file := map[string]any{"type": "file", "properties": map[string]any{"title": [][]string{{address}}}}
	check("file title consisting of a URL", renderMediaBlock(t, file, map[string]string{mediaBlockID: local}), address)
	check("language", render("code", "language"), text)
	check("equation", render("equation", "equation"), `data-tex="`+text+`"`)
	check("inline equation", richText([]any{[]any{"‣", []any{[]any{"e", text}}}}), `data-tex="`+text+`"`)
	check("date", dateMentionHTML("date", text), `datetime="`+text+`"`)
	check("emoji", customEmojiHTML("e", text, recordMap{CustomEmojis: map[string]string{"e": dest}}, RenderInput{}), `alt="`+text+`"`)
	row := block{ID: databaseRowID, Properties: map[string]any{"title": parts}, Format: map[string]any{"page_cover": dest}}
	check("cover", collectionCoverHTML(recordMap{}, row, RenderInput{}), `alt="`+text+`"`)
	coll := collection{Schema: map[string]collectionProperty{"title": {Type: "title"}}}
	check("tooltip", collectionCellTooltip(row, coll, "title", false), text)
	check("file label", renderCollectionFiles([]any{[]any{text, []any{[]any{"a", dest}}}}, recordMap{}, RenderInput{}), text)
	for _, kind := range []string{"url", "email", "phone_number", "file", "files"} {
		group := collectionGroup{Label: text, ValueType: kind}
		check(kind+" group", collectionGroupHeading(recordMap{}, group, RenderInput{}), text)
		coll.Schema["field"] = collectionProperty{Type: kind}
		row.Properties["field"] = parts
		check(kind+" cell", collectionPropertyHTML(recordMap{}, row, coll, "field", RenderInput{}), text)
	}
	check("mention", linkMentionHTML(dest, text), text)
	check("mention fallback", linkMentionHTMLValue(nil, text, nil, nil), text)
	check("mention title", linkMentionHTMLValue(map[string]any{"href": dest, "title": text}, "‣", nil, nil), text)
	check("mention provider", linkMentionHTMLValue(map[string]any{"href": dest, "link_provider": text}, "‣", nil, nil), text)
	check("external mention", externalObjectMentionHTML(block{}, dest, text), text)
	meta := hostileBlock(mediaBlockID, "external_object_instance", text, nil)["format"].(map[string]any)
	blk := block{Format: meta}
	check("object title", externalObjectTitle(blk), text)
	check("owner", externalObjectOwner(blk), text)
	check("updated", externalObjectUpdatedAt(blk, englishDateLayouts), text)
	meta["drive_properties"].(map[string]any)["url"] = dest
	check("drive", renderMediaBlock(t, map[string]any{"type": "drive", "format": meta}, nil), text)
}
