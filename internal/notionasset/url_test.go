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

func TestPublicEmojiBucketIsDirectlyDownloadable(t *testing.T) {
	const file = "https://s3-us-west-2.amazonaws.com/public.notion-static.com/emoji/image.png"
	if Source(file) != file || DownloadURL(file) != file || SigningSource(file) != "" {
		t.Error("public emoji needs a direct download URL")
	}
	for _, raw := range []string{
		"https://s3-us-west-2.amazonaws.com/public.notion-static.com.extra/image.png",
		"https://s3-us-west-2.amazonaws.com/public.notion-static.com/%2e%2e/other/image.png",
		"https://example.com/public.notion-static.com/image.png",
	} {
		if DownloadURL(raw) != "" {
			t.Error("allowed a foreign bucket")
		}
	}
}

func TestNeedsProxyChecksSignatureLifetime(t *testing.T) {
	now := time.Unix(2000000000, 0)
	for _, raw := range []string{referenceLegacySource + "?X-Amz-Signature=temporary", "https://file.notion.com/f/f/s/a/image?signature=fake&expirationTimestamp=2000000030000", referenceImageCDN + "?tok=bad", "https://file.notion.com/f/f/s/a/image?signature=fake"} {
		if !NeedsProxy(raw, now) {
			t.Error("reused an unverifiable or nearly expired URL")
		}
	}
}

func TestStorageMatchesV012(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"https://file.notion.so/f/f/s/id/1)_Intro.pdf?signature=x", "attachment:id:1)_Intro.pdf"},
		{"https://file.notion.so/f/f/s/id/보고서.pdf?token=x", "attachment:id:보고서.pdf"},
		{"https://file.notion.so/f/f/s/id/my file.pdf?sig=S", "attachment:id:my file.pdf"},
		{"https://file.notion.so/f/f/s/id/a|b.pdf?exp=90", "attachment:id:a|b.pdf"},
		{"https://file.notion.so/f/f/s/id/x?sig=%zz", "https://file.notion.so/f/f/s/id/x?sig=%zz"},
		{"https://file.notion.so/f/f/s/id/x?signature=S;other=1", "https://file.notion.so/f/f/s/id/x?signature=S;other=1"},
		{"https://file.notion.so/f/f/s/id/x?signature=x https://file.notion.so/f/f/s/id/a.pdf?token=y", "attachment:id:x"},
		{"Read https://file.notion.so/f/f/s/id/x?sig=S here", "Read https://file.notion.so/f/f/s/id/x?sig=S here"},
		{"https://file.notion.so/opaque?tok=S", ""},
		{"https://s3.us-west-2.amazonaws.com/secure.notion-static.com/x?X-Amz-Signature=S", "https://s3.us-west-2.amazonaws.com/secure.notion-static.com/x"},
		{"https://img.notionusercontent.com/s3/prod-files-secure%2Fs%2Fid%2Fa.png/size/w=10?tok=S", "attachment:id:a.png"},
		{"https://s3.us-west-2.amazonaws.com/public.notion-static.com/x?sig=S", "https://s3.us-west-2.amazonaws.com/public.notion-static.com/x?sig=S"},
		{"https://www.notion.so/signed/https%3A%2F%2Ffile.notion.so%2Ff%2Ff%2Fs%2Fid%2Fx?token=S", "https://www.notion.so/signed/https%3A%2F%2Ffile.notion.so%2Ff%2Ff%2Fs%2Fid%2Fx?token=S"},
		{"https://www.notion.so/image/https%3A%2F%2Ffile.notion.so%2Ff%2Ff%2Fs%2Fid%2Fx%3Fsig%3DS", "attachment:id:x"},
		{"https://www.notion.so/image/https%3A%2F%2Fs3.us-west-2.amazonaws.com%2Fpublic.notion-static.com%2Fx?token=S", ""},
		{"https://www.notion.so/image/https%3A%2F%2Ffile.notion.so%2Fx%3Fsig%3D%25zz?token=S", "https://file.notion.so/x?sig=%zz"},
		{"https://www.notion.so/image/https://www.notion.so/image/https://www.notion.so/image/https://www.notion.so/image/https://www.notion.so/image/https://www.notion.so/image/https://example.com/x", ""},
	} {
		if got := ForStorage(tc.raw); got != tc.want {
			t.Errorf("ForStorage(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestStripURLQueries(t *testing.T) {
	const message = "GET \"https://a.example/p%3Fx?q=1#fragment\" and HTTP://b.example/path#token failed\nhttps://c.example/foo ?x=keep"
	const want = "GET \"https://a.example/p%3Fx\" and HTTP://b.example/path failed\nhttps://c.example/foo ?x=keep"
	if got := StripURLQueries(message); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
