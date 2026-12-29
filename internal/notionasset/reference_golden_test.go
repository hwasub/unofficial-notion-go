package notionasset

import (
	"encoding/base64"
	"net/url"
	"testing"
	"time"
)

// The inputs and expected values in this file come from react-notion-x
// (MIT License, Copyright (c) 2026 Travis Fischer):
// packages/notion-utils/src/map-image-url.test.ts and
// packages/notion-utils/src/image-url-contract.test.ts.
//
// The reference maps an image to Notion's image proxy; the proxied source is
// what Source returns. isNotionFileUrlExpired is Expired, and
// isNotionSignedFileUrl is Signed.

const (
	referenceLegacySource = "https://s3-us-west-2.amazonaws.com/secure.notion-static.com/file-id/image.png"
	referenceSignedSource = "https://file.notion.com/f/f/space-id/file-id/image.png?table=block&id=block-id&spaceId=space-id&expirationTimestamp=4102444800000&signature=signature"
	referenceAttachment   = "attachment:file-id:image.png"
	referenceImageCDN     = "https://img.notionusercontent.com/s3/prod-files-secure%2Fspace-id%2Ffile-id%2Fimage.png/size/w=2000"
)

func TestReferenceStableSources(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"current signed URL", referenceSignedSource, referenceAttachment},
		{"expired signed URL", "https://file.notion.com/f/f/space-id/file-id/image.png?table=block&id=block-id&spaceId=space-id&expirationTimestamp=1&signature=signature", referenceAttachment},
		{"file.notion.so", "https://file.notion.so/f/f/space-id/file-id/image.png?signature=test", referenceAttachment},
		{"escaped file name", "https://file.notion.com/f/f/space-id/file-id/image%20one.png?table=block&id=stale-block-id&spaceId=space-id&expirationTimestamp=1&signature=expired", "attachment:file-id:image one.png"},
		{"Unicode file name", "https://file.notion.so/f/f/space-id/file-id/%E7%8C%AB%20%26%20dog.png?expirationTimestamp=1&signature=expired", "attachment:file-id:猫 & dog.png"},
		{"unsigned S3 object", referenceLegacySource, referenceLegacySource},
		{"S3 signature without expiry", referenceLegacySource + "?X-Amz-Credential=credential&X-Amz-Signature=signature", referenceLegacySource},
		{"expired S3 signature", referenceLegacySource + "?X-Amz-Date=20200101T000000Z&X-Amz-Expires=60&X-Amz-Credential=credential&X-Amz-Signature=signature", referenceLegacySource},
		{"attachment", referenceAttachment, referenceAttachment},
		{"attachment in the image proxy", "https://app.notion.com/image/" + url.PathEscape(referenceAttachment) + "?table=block&id=block-id&cache=v2", referenceAttachment},
		{"legacy image proxy", "https://www.notion.so/image/" + url.PathEscape(referenceAttachment) + "?table=space&id=stale-id&cache=legacy", referenceAttachment},
		{"signed URL in the image proxy", "https://www.notion.so/image/" + url.QueryEscape(referenceSignedSource) + "?table=block&id=block-id&cache=v2", referenceAttachment},
		{"expired image CDN", referenceImageCDN + "?exp=1&sig=token&id=block-id&table=block", referenceAttachment},
		{"valid image CDN", referenceImageCDN + "?exp=4102444800&sig=fresh", referenceAttachment},
		{"image CDN without a source", "https://img.notionusercontent.com/image?exp=1&sig=expired", ""},
		{"built-in cover", "/images/page-cover/met_william_morris_1877.jpg", "https://app.notion.com/images/page-cover/met_william_morris_1877.jpg"},
		{"built-in icon", "/icons/gray-link.svg", "https://app.notion.com/icons/gray-link.svg"},
		{"legacy built-in cover", "https://www.notion.so/images/page-cover/solid_red.png", "https://app.notion.com/images/page-cover/solid_red.png"},
		{"legacy built-in icon", "https://www.notion.so/icons/gray-link.svg", "https://app.notion.com/icons/gray-link.svg"},
	} {
		if got := Source(tc.raw); got != tc.want {
			t.Errorf("%s: Source(%q) = %q, want %q", tc.name, tc.raw, got, tc.want)
		}
		if tc.want != "" {
			if again := Source(tc.want); again != tc.want {
				t.Errorf("%s: Source is not idempotent: %q", tc.name, again)
			}
		}
	}
}

// The reference returns an external address unchanged. Here such an address is
// no Notion asset, and ForStorage leaves it alone.
func TestReferenceExternalImages(t *testing.T) {
	for _, raw := range []string{
		"https://github.githubassets.com/images/modules/open_graph/github-logo.png",
		"https://images.unsplash.com/photo.jpg?auto=format",
		"https://images.unsplash.com/image.jpg",
		"https://github.com/favicon.ico",
	} {
		if IsAsset(raw) || Source(raw) != "" || SigningSource(raw) != "" || ForStorage(raw) != raw {
			t.Errorf("external image %q is treated as a Notion file", raw)
		}
	}
}

func TestReferencePrivateFiles(t *testing.T) {
	for raw, want := range map[string]string{
		referenceLegacySource: referenceLegacySource,
		referenceSignedSource: referenceAttachment,
		"https://file.notion.so/f/f/space-id/file-id/image.png?signature=test":   referenceAttachment,
		"https://prod-files-secure.s3.us-west-2.amazonaws.com/file-id/image.png": "https://prod-files-secure.s3.us-west-2.amazonaws.com/file-id/image.png",
		referenceAttachment: referenceAttachment,
	} {
		if !IsAsset(raw) {
			t.Errorf("IsAsset(%q) = false", raw)
		}
		if got := SigningSource(raw); got != want {
			t.Errorf("SigningSource(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestReferenceExpiration(t *testing.T) {
	now := time.UnixMilli(2_000_000_000_000)
	const file = "https://file.notion.com/file?"
	expiredCDN := "https://img.notionusercontent.com/image?exp=1&sig=expired"
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":2000000000}`)) + ".signature"
	for _, tc := range []struct {
		name, raw string
		now       time.Time
		want      bool
	}{
		{"millisecond expiration", file + "expirationTimestamp=2000000000000", now, true},
		{"future millisecond expiration", file + "expirationTimestamp=2000000000001", now, false},
		{"second expiration", file + "expirationTimestamp=2000000000", now, true},
		{"CloudFront expiration", file + "Expires=2000000000", now, true},
		{"image CDN expiration", file + "exp=2000000000", now, true},
		{"expired AWS V4 signature", file + "X-Amz-Date=20200101T000000Z&X-Amz-Expires=60", now, true},
		{"future AWS V4 signature", file + "X-Amz-Date=20350101T000000Z&X-Amz-Expires=60", now, false},
		{"malformed AWS V4 signature", file + "X-Amz-Date=20209999T999999Z&X-Amz-Expires=60", now, false},
		{"missing expiration", file + "signature=value", now, false},
		{"inside the image proxy", "https://www.notion.so/image/" + url.QueryEscape(expiredCDN) + "?table=block&id=block-id", now, true},
		{"behind a later outer expiration", "https://app.notion.com/image/" + url.QueryEscape(expiredCDN) + "?exp=4102444800&table=block&id=block-id", now, true},
		{"image token at its expiration", "https://img.notionusercontent.com/image?tok=" + token, now, true},
		{"image token before its expiration", "https://img.notionusercontent.com/image?tok=" + token, now.Add(-time.Millisecond), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Expired(tc.raw, tc.now); got != tc.want {
				t.Errorf("Expired(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestReferenceSignedURLs(t *testing.T) {
	for _, raw := range []string{
		"https://file.notion.com/f/f/space/file/image.png?signature=value",
		"https://img.notionusercontent.com/image?exp=2000000000&sig=value",
		"https://img.notionusercontent.com/image?tok=header.e30.signature",
		referenceLegacySource + "?X-Amz-Signature=value",
		"https://www.notion.so/image/" + url.QueryEscape("https://img.notionusercontent.com/image?exp=1&sig=expired") + "?table=block&id=block-id",
	} {
		if !Signed(raw) {
			t.Errorf("Signed(%q) = false", raw)
		}
	}
}
