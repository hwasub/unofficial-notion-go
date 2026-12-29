package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hwasub/unofficial-notion-go/examples/internal/assethttp"
	"github.com/hwasub/unofficial-notion-go/ingest"
	"github.com/hwasub/unofficial-notion-go/notion"
)

func TestAssetHeaders(t *testing.T) {
	tests := []struct {
		name       string
		data       []byte
		wantType   string
		wantInline bool
	}{
		{
			name:       "png",
			data:       []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0},
			wantType:   "image/png",
			wantInline: true,
		},
		{
			name:       "html",
			data:       []byte("<!doctype html><script>alert(1)</script>"),
			wantType:   "application/octet-stream",
			wantInline: false,
		},
		{
			name:       "svg",
			data:       []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
			wantType:   "image/svg+xml",
			wantInline: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			assethttp.SetHeaders(h, tc.data)
			gotType, gotInline := h.Get("Content-Type"), h.Get("Content-Disposition") == ""
			if gotType != tc.wantType || gotInline != tc.wantInline {
				t.Fatalf("asset headers = %q, %v; want %q, %v", gotType, gotInline, tc.wantType, tc.wantInline)
			}
		})
	}
}

func TestDocumentIncludesOptionalAssets(t *testing.T) {
	html := document("Test", "<p>body</p>", true, true)
	if !strings.Contains(html, `<link rel="stylesheet" href="/notion.css">`) {
		t.Fatalf("document missing stylesheet link: %s", html)
	}
	if !strings.Contains(html, `<script defer src="/notion.js"></script>`) {
		t.Fatalf("document missing script link: %s", html)
	}
	if !strings.Contains(html, `data-collection-lightbox-labels`) {
		t.Fatalf("document missing lightbox labels: %s", html)
	}

	html = document("Test", "<p>body</p>", false, false)
	if strings.Contains(html, "notion.css") || strings.Contains(html, "notion.js") {
		t.Fatalf("document included disabled assets: %s", html)
	}
}

func TestRenderPageURLsUseInternalIDRoute(t *testing.T) {
	const pageID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	got := renderPageURLs(map[string]string{pageID: pageID})
	if got[pageID] != "/render?id="+pageID {
		t.Fatalf("render page URL = %q, want internal ID route", got[pageID])
	}
}

func TestRenderFetchRequestAcceptsInternalPageID(t *testing.T) {
	const pageID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	req, ok := renderFetchRequest(httptest.NewRequest("GET", "/render?id="+pageID, nil), 17)
	if !ok || req.PageID != pageID || req.URL != "" || req.MaxAssets != 17 {
		t.Fatalf("render fetch request = %+v, %v", req, ok)
	}
}

func TestHandleRenderReportsTheStatusOfAFailedFetch(t *testing.T) {
	recorder := httptest.NewRecorder()
	(&server{}).handleRender(recorder, httptest.NewRequest("GET", "/render?url=https://team.notion.site/", nil))
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "valid Notion page_id or URL is required") {
		t.Fatalf("response = %d %q, want status 400 with the reason", recorder.Code, recorder.Body.String())
	}
}

func TestProxyAssetsDownloadsAFileOnce(t *testing.T) {
	var downloads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		_, _ = w.Write([]byte("icon"))
	}))
	defer upstream.Close()

	s := &server{assets: map[string][]byte{}, client: upstream.Client()}
	urls, failed := s.proxyAssets(context.Background(), []ingest.AssetSnapshot{
		{BlockID: "row-1:icon", Source: "icon", SignedURL: upstream.URL},
		{BlockID: "row-2:icon", Source: "icon", SignedURL: upstream.URL},
		{BlockID: "image", Source: "image", SignedURL: upstream.URL},
	})
	if failed != 0 {
		t.Errorf("failed = %d", failed)
	}
	if got := downloads.Load(); got != 2 {
		t.Fatalf("downloads = %d, want one per source", got)
	}
	if urls["row-1:icon"] == "" || urls["row-2:icon"] != urls["row-1:icon"] || urls["image"] == urls["row-1:icon"] {
		t.Fatalf("asset URLs = %v, want one shared by the rows", urls)
	}
}

func TestServerFetchRejectsOversizedAsset(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, 64))
	}))
	defer upstream.Close()

	s := &server{client: upstream.Client(), maxAssetBytes: 16}
	if _, err := s.fetch(context.Background(), upstream.URL); err == nil {
		t.Fatal("expected oversized asset to be rejected, got nil error")
	}
}

func TestServerFetchAcceptsAssetWithinLimit(t *testing.T) {
	payload := make([]byte, 16)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer upstream.Close()

	s := &server{client: upstream.Client(), maxAssetBytes: 16}
	data, err := s.fetch(context.Background(), upstream.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(data) != len(payload) {
		t.Fatalf("got %d bytes, want %d", len(data), len(payload))
	}
}

func TestServerStoreEnforcesBudget(t *testing.T) {
	s := &server{assets: map[string][]byte{}, maxStoreBytes: 10}
	if !s.store("a", make([]byte, 6)) {
		t.Fatal("first store within budget should succeed")
	}
	if s.store("b", make([]byte, 6)) {
		t.Fatal("second store exceeding the budget should be refused")
	}
	if _, ok := s.assets["b"]; ok {
		t.Fatal("refused asset must not be stored")
	}
	// Re-storing an existing key is a no-op and stays available.
	if !s.store("a", make([]byte, 6)) {
		t.Fatal("existing key should remain available")
	}
}

func TestHandleCSSDefaultsToEmbeddedStylesheet(t *testing.T) {
	srv := &server{}
	recorder := httptest.NewRecorder()
	srv.handleCSS(recorder, httptest.NewRequest("GET", "/notion.css", nil))
	if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
		t.Fatalf("content type = %q", got)
	}
	if recorder.Body.String() != notion.StyleCSS() {
		t.Fatal("embedded stylesheet not served verbatim")
	}
}

func TestPagesCarrySecurityHeaders(t *testing.T) {
	recorder := httptest.NewRecorder()
	(&server{}).handleIndex(recorder, httptest.NewRequest("GET", "/", nil))
	if policy := recorder.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "script-src 'self';") || !strings.Contains(policy, "default-src 'none'") {
		t.Errorf("content security policy = %q", policy)
	}
	if got := recorder.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
}

func TestAssetSandbox(t *testing.T) {
	s := server{assets: map[string][]byte{"icon": []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)}}
	w := httptest.NewRecorder()
	s.handleAsset(w, httptest.NewRequest("GET", "/assets/icon", nil))
	if w.Header().Get("Content-Type") != "image/svg+xml" || w.Header().Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; sandbox" || w.Header().Get("Content-Disposition") != "" {
		t.Errorf("SVG headers = %v", w.Header())
	}
}

func TestHomeHasViewport(t *testing.T) {
	w := httptest.NewRecorder()
	(&server{}).handleIndex(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), `name="viewport"`) {
		t.Error("missing viewport")
	}
}
