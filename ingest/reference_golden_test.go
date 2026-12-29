package ingest

import (
	"net/url"
	"strings"
	"testing"
)

// The inputs and expected values in this file come from react-notion-x
// (MIT License, Copyright (c) 2026 Travis Fischer):
// packages/notion-utils/src/image-url-contract.test.ts,
// packages/notion-utils/src/map-image-url.test.ts and
// packages/react-notion-x/src/image-resolution.test.tsx.
//
// getPageImageUrls lists what a page shows; CollectAssets lists what a caller
// has to download. The stable identity is AssetSnapshot.Source and the address
// to request is SignedURL.

const (
	referenceRootID  = "11111111-1111-4111-8111-111111111111"
	referenceBlockID = "22222222-2222-4222-8222-222222222222"
	referenceMarkID  = "33333333-3333-4333-8333-333333333333"
)

func assertReferenceProxy(t *testing.T, raw string, source string, id string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme+"://"+u.Host != "https://app.notion.com" || strings.TrimPrefix(u.Path, "/image/") != source {
		t.Errorf("proxy = %q, want one for %q", raw, source)
	}
	if want := (url.Values{"table": {"block"}, "id": {id}, "cache": {"v2"}}).Encode(); u.Query().Encode() != want {
		t.Errorf("proxy query = %q, want %q", u.Query().Encode(), want)
	}
}

func referenceImage(id string, source string) map[string]any {
	return map[string]any{"id": id, "type": "image", "parent_table": "block", "properties": map[string]any{"source": []any{[]any{source}}}}
}

func TestReferenceImagesMapToAStableProxy(t *testing.T) {
	const s3 = "https://s3-us-west-2.amazonaws.com/secure.notion-static.com/file-id/image.png"
	for _, tc := range []struct{ name, source, want string }{
		{"unsigned legacy S3 object", s3, s3},
		{"signed legacy S3 object", s3 + "?X-Amz-Date=20200101T000000Z&X-Amz-Expires=60&X-Amz-Credential=expired&X-Amz-Signature=expired", s3},
		{"attachment source", "attachment:file-id:image.png", "attachment:file-id:image.png"},
		{"current file.notion.com signed URL", "https://file.notion.com/f/f/space-id/file-id/image%20one.png?table=block&id=stale-block-id&spaceId=space-id&expirationTimestamp=1&signature=expired", "attachment:file-id:image one.png"},
		{"file.notion.so with a Unicode file name", "https://file.notion.so/f/f/space-id/file-id/%E7%8C%AB%20%26%20dog.png?expirationTimestamp=1&signature=expired", "attachment:file-id:猫 & dog.png"},
		{"image CDN", "https://img.notionusercontent.com/s3/prod-files-secure%2Fspace-id%2Ffile-id%2Fimage.png/size/w=2000?exp=1&sig=token&id=block-id&table=block", "attachment:file-id:image.png"},
		{"legacy proxy", "https://www.notion.so/image/attachment%3Afile-id%3Aimage.png?table=space&id=stale-id&cache=legacy", "attachment:file-id:image.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rm := NormalizedRecordMap{Block: map[string]map[string]any{referenceBlockID: referenceImage(referenceBlockID, tc.source)}}
			assets := CollectAssets(rm, referenceBlockID)
			if len(assets) != 1 {
				t.Fatalf("assets = %+v", assets)
			}
			if assets[0].Source != tc.want {
				t.Errorf("source = %q, want %q", assets[0].Source, tc.want)
			}
			assertReferenceProxy(t, assets[0].SignedURL, tc.want, referenceBlockID)
		})
	}
}

// NormalizeRecordMap hyphenates IDs, which the image proxy requires.
func TestReferenceProxyUsesHyphenatedBlockID(t *testing.T) {
	const compact, id = "30bedb27f12481afad6fd52af5294891", "30bedb27-f124-81af-ad6f-d52af5294891"
	rm := NormalizeRecordMap(map[string]any{"block": map[string]any{compact: map[string]any{"value": referenceImage(compact, "attachment:file-id:image.png")}}})
	assets := CollectAssets(rm, id)
	if len(assets) != 1 {
		t.Fatalf("assets = %+v", assets)
	}
	assertReferenceProxy(t, assets[0].SignedURL, "attachment:file-id:image.png", id)
}

func TestReferenceExpiredSignaturesAreNotEmitted(t *testing.T) {
	const (
		image, cover, icon  = "attachment:image-id:image.png", "attachment:cover-id:cover.png", "attachment:icon-id:icon.png"
		markCover, markIcon = "attachment:bookmark-cover-id:cover.png", "attachment:bookmark-icon-id:icon.png"
	)
	for name, expired := range map[string]string{
		"file.notion.com":  "https://file.notion.com/f/f/space-id/file-id/image.png?table=block&id=block-id&spaceId=space-id&expirationTimestamp=1&signature=expired",
		"image CDN":        "https://img.notionusercontent.com/s3/prod-files-secure%2Fspace-id%2Ffile-id%2Fimage.png/size/w=2000?exp=1&sig=expired&id=block-id&table=block",
		"AWS V4 signature": "https://prod-files-secure.s3.us-west-2.amazonaws.com/space-id/file-id/image.png?X-Amz-Date=20200101T000000Z&X-Amz-Expires=60&X-Amz-Signature=expired",
	} {
		t.Run(name, func(t *testing.T) {
			signed := map[string]string{}
			for _, source := range []string{image, cover, icon, markCover, markIcon} {
				signed[source] = expired
			}
			rm := NormalizedRecordMap{SignedURLs: signed, Block: map[string]map[string]any{
				referenceRootID: {"id": referenceRootID, "type": "page", "content": []any{referenceMarkID, referenceBlockID},
					"format": map[string]any{"page_cover": cover, "page_icon": icon}},
				referenceMarkID: {"id": referenceMarkID, "type": "bookmark", "parent_id": referenceRootID,
					"format": map[string]any{"bookmark_cover": markCover, "bookmark_icon": markIcon}},
				referenceBlockID: referenceImage(referenceBlockID, image),
			}}
			got := map[string]string{}
			for _, asset := range CollectAssets(rm, referenceRootID) {
				got[asset.Source] = asset.SignedURL
			}
			for source, id := range map[string]string{
				cover: referenceRootID, icon: referenceRootID, markCover: referenceMarkID, markIcon: referenceMarkID, image: referenceBlockID,
			} {
				if got[source] == expired {
					t.Errorf("%s keeps an expired signature", source)
					continue
				}
				assertReferenceProxy(t, got[source], source, id)
			}
		})
	}
}

// A signature found under a page's ID belongs to its cover, not to its icon.
func TestReferenceCoverSignatureIsNotUsedForTheIcon(t *testing.T) {
	const cover, icon = "attachment:cover-id:cover.png", "attachment:icon-id:icon.png"
	const signed = "https://file.notion.com/f/f/space-id/cover-id/cover.png?expirationTimestamp=4102444800000&signature=cover"
	rm := NormalizedRecordMap{SignedURLs: map[string]string{referenceRootID: signed}, Block: map[string]map[string]any{
		referenceRootID: {"id": referenceRootID, "type": "page", "format": map[string]any{"page_cover": cover, "page_icon": icon}},
	}}
	for _, asset := range CollectAssets(rm, referenceRootID) {
		if asset.Source == icon && asset.SignedURL == signed {
			t.Error("the icon uses the signature of the cover")
		}
	}
}

func TestReferenceFreshSignatureIsUsed(t *testing.T) {
	const image = "attachment:image-id:image.png"
	const signed = "https://file.notion.com/f/f/space-id/image-id/image.png?expirationTimestamp=4102444800000&signature=current"
	for _, key := range []string{image, referenceBlockID} {
		rm := NormalizedRecordMap{SignedURLs: map[string]string{key: signed}, Block: map[string]map[string]any{referenceBlockID: referenceImage(referenceBlockID, image)}}
		if assets := CollectAssets(rm, referenceBlockID); len(assets) != 1 || assets[0].SignedURL != signed || assets[0].Source != image {
			t.Errorf("signed under %q: assets = %+v", key, assets)
		}
	}
}
