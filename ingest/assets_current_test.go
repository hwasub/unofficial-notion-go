package ingest

import (
	"strings"
	"testing"
)

func TestCollectCurrentNotionAssetsAndRejectForeignSignatures(t *testing.T) {
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const current = "https://file.notion.com/f/f/space/file/image.png?signature=secret"
	for _, typ := range []string{"image", "page"} {
		block := map[string]any{"id": id, "type": typ, "properties": map[string]any{"source": []any{[]any{current}}}, "format": map[string]any{"page_cover": current}}
		rm := NormalizedRecordMap{Block: map[string]map[string]any{id: block}, SignedURLs: map[string]string{id: "http://127.0.0.1/private"}}
		assets := CollectAssets(rm, id)
		if len(assets) != 1 || assets[0].Source != "attachment:file:image.png" || strings.Contains(assets[0].SignedURL, "127.0.0.1") {
			t.Fatalf("assets: %#v", assets)
		}
	}
}

func TestCollectImageURLGoldens(t *testing.T) {
	const id = "22222222-2222-4222-8222-222222222222"
	const source = "attachment:file-id:image.png"
	const cdn = "https://img.notionusercontent.com/s3/prod-files-secure%2Fspace-id%2Ffile-id%2Fimage.png/size/w=2000"
	const fresh = "https://file.notion.com/f/f/space-id/file-id/image.png?expirationTimestamp=4102444800000&signature=current"
	const proxy = "https://app.notion.com/image/attachment%3Afile-id%3Aimage.png?table=block&id=" + id + "&cache=v2"
	for _, tc := range []struct{ name, raw, signed, wantSource, wantDownload string }{
		{"expired CDN", cdn + "?exp=1&sig=expired", "", source, proxy},
		{"fresh CDN", cdn + "?exp=4102444800&sig=fresh", "", source, cdn + "?exp=4102444800&sig=fresh"},
		{"fresh signed private", source, fresh, source, fresh},
		{"expired signed private", source, strings.Replace(fresh, "4102444800000", "1", 1), source, proxy},
		{"legacy cover", "https://www.notion.so/images/page-cover/solid_red.png", "", "https://app.notion.com/images/page-cover/solid_red.png", "https://app.notion.com/images/page-cover/solid_red.png"},
		{"legacy icon", "https://www.notion.so/icons/gray-link.svg", "", "https://app.notion.com/icons/gray-link.svg", "https://app.notion.com/icons/gray-link.svg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := map[string]any{"id": id, "type": "image", "properties": map[string]any{"source": []any{[]any{tc.raw}}}}
			rm := NormalizedRecordMap{Block: map[string]map[string]any{id: block}, SignedURLs: map[string]string{id: tc.signed}}
			got := CollectAssets(rm, id)
			if len(got) != 1 || got[0].Source != tc.wantSource || got[0].SignedURL != tc.wantDownload {
				t.Fatalf("assets = %+v, want source %q and download %q", got, tc.wantSource, tc.wantDownload)
			}
		})
	}
}
