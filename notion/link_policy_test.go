package notion

import (
	"regexp"
	"strings"
	"testing"
)

func TestContactLinksOnlyInText(t *testing.T) {
	for _, raw := range []string{"mailto:a+b@example.com", "tel:+1 (555) 123-4567"} {
		if safeRichTextLinkURL(raw) != raw {
			t.Error(raw)
		}
		if safeButtonURL(raw) != "" || safeExternalImageURL(raw) != "" || safeEmbedURL("embed", raw) != "" || imageHyperlinkHref(block{Format: map[string]any{"image_hyperlink": raw}}, RenderInput{}) != "" {
			t.Errorf("non-text: %s", raw)
		}
	}
	for _, raw := range []string{"mailto:abc", "mailto:x@y,z@a", "mailto:x@y?bcc=z@a", "mailto:x@y%0aBcc:bad", "mailto:x@y\r", "mailto:x@y%250d", "tel:+", "tel:123%0d", "tel:123\n", "tel:123;ext=5", "javascript:alert(1)"} {
		if safeRichTextLinkURL(raw) != "" {
			t.Error(raw)
		}
	}
}

func TestS3BucketClassification(t *testing.T) {
	for _, host := range []string{"s3.us-west-2.amazonaws.com", "s3-us-west-2.amazonaws.com"} {
		prefix := "https://" + host + "/"
		for _, path := range []string{"secure.notion-static.com/x", "public.notion-static.com/x", "prod-files-secure/x", "other/x?X-Amz-Signature=hidden"} {
			if safeRichTextLinkURL(prefix+path) != "" || safeExternalImageURL(prefix+path) != "" {
				t.Error(path)
			}
		}
		if safeRichTextLinkURL(prefix+"other/x") == "" || safeExternalImageURL(prefix+"other/x") == "" {
			t.Error(host)
		}
	}
}

func TestCardLabelsNeverContainLinks(t *testing.T) {
	anchors := regexp.MustCompile(`</?a(?: [^>]*)?>`)
	for _, kind := range []string{"bookmark", "drive", "file", "embed", "tweet", "external_object_instance", "page", "button"} {
		t.Run(kind, func(t *testing.T) {
			label := []any{[]any{"Inner", [][]string{{"a", "https://example.com/inner"}, {"b"}}}}
			rm := findingText()
			rm["block"].(map[string]any)[findingTextID] = map[string]any{"id": databaseRowID, "type": kind, "properties": map[string]any{"title": label, "description": label, "source": [][]string{{"https://example.com/outer"}}}}
			got := renderFinding(t, rm, databasePageID)
			assertContains(t, got, "<strong>Inner</strong>")
			open := false
			for _, a := range anchors.FindAllString(got, -1) {
				if open == strings.HasPrefix(a, "<a") {
					t.Fatal(got)
				}
				open = !open
			}
			assertNotContains(t, got, "/inner")
		})
	}
}

func TestPeekLinkPrefersRow(t *testing.T) {
	id, ok := notionPageIDFromLink("https://www.notion.so/" + databasePageID + "?v=123&p=" + databaseRowID)
	if !ok || id != databaseRowID {
		t.Error(id)
	}
}

func TestSignedSourceStillMapsToOwnedAsset(t *testing.T) {
	const source = "https://file.notion.com/f/f/space/file/image.png?signature=privateSignature"
	for _, key := range []string{source, strings.Split(source, "?")[0], "attachment:file:image.png"} {
		got := renderMediaBlock(t, map[string]any{"type": "image", "properties": map[string]any{"source": [][]string{{source}}}}, map[string]string{key: "/assets/image.png"})
		if !strings.Contains(got, `src="/assets/image.png"`) {
			t.Error("missing mapped image")
		}
		assertNotContains(t, got, "privateSignature")
	}
}

func TestRelativePathsOnlyForExportedAssets(t *testing.T) {
	const good = "assets/001-a.png"
	if (RenderInput{}).mappedAssetURL(good) != good || safeAuthorURL(good) != "" {
		t.Error("exported assets need a separate URL policy")
	}
	for _, raw := range []string{"assets/../x", "assets/%2e%2e/x", "assets/..", "assets//x", "assets/thing?x", "assets/x#z", "assets/https:evil", "assets/\\evil", "./assets/x", "//evil.org", "data:image/png,x"} {
		if (RenderInput{}).mappedAssetURL(raw) != "" {
			t.Error(raw)
		}
	}
}

func TestMailSubjectInBody(t *testing.T) {
	const prefix = "mailto:a@b.com?subject="
	for _, subject := range []string{"Hello%20there", "…", "Fish%20%26%20chips"} {
		href := prefix + subject
		got := renderFinding(t, findingText([]any{"Write", []any{[]any{"a", href}}}), databasePageID)
		assertContains(t, got, `<a href="`+href+`"`)
	}
	for _, subject := range []string{"hello&bcc=x@y", "a;cc=x@y", "x#fragment", "%0aBcc:x@y", "%250d", "%zz"} {
		if safeRichTextLinkURL(prefix+subject) != "" {
			t.Errorf("accepted subject %q", subject)
		}
	}
}
