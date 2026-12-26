package notionasset

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestStableSourcesAndCredentials(t *testing.T) {
	attachment := "attachment:file:image.png"
	file := "https://file.notion.com/f/f/space/file/image.png?signature=secret&expirationTimestamp=1"
	cdn := "https://img.notionusercontent.com/s3/prod-files-secure%2Fspace%2Ffile%2Fimage.png/size/w=100?tok=secret"
	for _, input := range []string{attachment, file, cdn, Origin + "/image/" + url.PathEscape(file)} {
		if got := Source(input); got != attachment {
			t.Errorf("Source(%q) = %q", input, got)
		}
		if input != attachment && !Signed(input) {
			t.Errorf("missed signature: %q", input)
		}
	}
	for _, input := range []string{"https://evil.example/image.png?signature=keep", "https://example.com/?token=keep"} {
		if Source(input) != "" || DownloadURL(input) != "" || ForStorage(input) != input {
			t.Errorf("external URL changed: %q", input)
		}
	}
	for _, input := range []string{"https://file.notion.com.evil.example/a", "https://u:p@file.notion.com/a", "http://file.notion.com/a", "https://file.notion.com:444/a", "https://app.notion.com/image/" + url.PathEscape("http://127.0.0.1/private")} {
		if DownloadURL(input) != "" {
			t.Errorf("unsafe download accepted: %q", input)
		}
	}
	opaque := "https://img.notionusercontent.com/opaque?tok=secret"
	if ForStorage(opaque) != "" {
		t.Fatal("opaque signature persisted")
	}
	for i := 0; i < 8; i++ {
		file = Origin + "/image/" + url.PathEscape(file)
	}
	if Source(file) != "" {
		t.Fatal("unbounded proxy nesting")
	}
	legacy := "https://s3.us-west-2.amazonaws.com/secure.notion-static.com/file/a?X-Amz-Signature=secret"
	if strings.Contains(ForStorage(legacy), "?") {
		t.Fatal("legacy signature persisted")
	}
}

func TestExpiredImageCDNTokens(t *testing.T) {
	const cdn = "https://img.notionusercontent.com/image"
	now := time.Unix(2_000_000_000, 0)
	for _, tc := range []struct {
		url     string
		expired bool
	}{
		{cdn + "?tok=header.eyJleHAiOjIwMDAwMDAwMDB9.signature", true},
		{cdn + "?tok=bad", false},
		{Origin + "/image/" + url.PathEscape(cdn+"?exp=1&sig=expired") + "?exp=4102444800", true},
		{"https://images.example.com/image?exp=1", false},
	} {
		if got := Expired(tc.url, now); got != tc.expired {
			t.Errorf("Expired(%q) = %v, want %v", tc.url, got, tc.expired)
		}
	}
}

func TestDownloadURLNeedsAPublicHost(t *testing.T) {
	const raw = "https://prod-files-secure/space/file/a.png"
	if got := DownloadURL(raw); got != "" {
		t.Errorf("DownloadURL(%q) = %q", raw, got)
	}
	if got := Source(raw); got != raw {
		t.Errorf("Source(%q) = %q", raw, got)
	}
}

// The checks look at the host and at how the path begins. A browser or a proxy
// resolves "." and ".." before it sends the request, so with them the address
// that is requested would not be the one that was checked.
func TestDownloadURLRefusesDotSegments(t *testing.T) {
	for _, raw := range []string{
		"https://s3.us-west-2.amazonaws.com/secure.notion-static.com/../another-bucket/x.png",
		"https://s3.us-west-2.amazonaws.com/secure.notion-static.com/%2e%2e/another-bucket/x.png",
		"https://www.notion.so/image/https%3A%2F%2Fsecure.notion-static.com%2Fx/../../api/v3/anything",
		"https://www.notion.so/images/../api/v3/anything",
	} {
		if got := DownloadURL(raw); got != "" {
			t.Errorf("DownloadURL(%q) = %q", raw, got)
		}
	}
	const plain = "https://s3.us-west-2.amazonaws.com/secure.notion-static.com/a/x.png"
	if got := DownloadURL(plain); got == "" {
		t.Errorf("DownloadURL(%q) is empty", plain)
	}
}
