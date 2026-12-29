package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwasub/unofficial-notion-go/ingest"
)

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "abc123")

	if err := writeFileAtomic(path, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "hello" {
		t.Fatalf("content = %q, want hello", got)
	}

	// Overwriting replaces the file and leaves no temp files behind.
	if err := writeFileAtomic(path, []byte("world!!")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "world!!" {
		t.Fatalf("content = %q, want world!!", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("expected exactly one file, got %d (temp left behind?)", len(entries))
	}
}

func TestRenderPageURLsUseInternalIDRoute(t *testing.T) {
	const pageID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	got := renderPageURLs(map[string]string{pageID: pageID})
	if got[pageID] != "/render?id="+pageID || strings.Contains(got[pageID], "notion.so") {
		t.Fatalf("render page URL = %q, want internal ID route", got[pageID])
	}
}

func TestRenderFetchRequestAcceptsInternalPageID(t *testing.T) {
	const pageID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	req, ok := renderFetchRequest(httptest.NewRequest("GET", "/render?id="+pageID, nil), 23)
	if !ok || req.PageID != pageID || req.URL != "" || req.MaxAssets != 23 {
		t.Fatalf("render fetch request = %+v, %v", req, ok)
	}
}

func TestHandleRenderShowsTheFormAgainAfterAWrongLink(t *testing.T) {
	a, err := newApp(t.TempDir(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	const link = `https://team.notion.site/"><script>`
	recorder := httptest.NewRecorder()
	a.handleRender(recorder, httptest.NewRequest("GET", "/render?url="+url.QueryEscape(link), nil))

	if recorder.Code != http.StatusBadRequest || !strings.HasPrefix(recorder.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("response = %d %q, want an HTML page with status 400", recorder.Code, recorder.Header().Get("Content-Type"))
	}
	body := recorder.Body.String()
	message := strings.Index(body, `role="alert">valid Notion page_id or URL is required`)
	form := strings.Index(body, `<form class="fullapp-form"`)
	if message < 0 || form < message {
		t.Fatalf("message at %d, form at %d, want the message above the form: %s", message, form, body)
	}
	if got := strings.Count(body, `value="https://team.notion.site/&#34;&gt;&lt;script&gt;"`); got != 1 {
		t.Fatalf("link kept in %d inputs, want one: %s", got, body)
	}
}

func TestEmbeddedScriptEnhancesServerRenderedTabs(t *testing.T) {
	script, err := embeddedStatic.ReadFile("static/notion.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(script)
	for _, want := range []string{
		"initializeNotionTabs();",
		"target = target.nextElementSibling;",
		`root.classList.add("notion-tabs--enhanced")`,
		"panel.hidden = panel.id !== targetID",
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("embedded tab script missing %q", want)
		}
	}
}

func TestStoreAssetsRespectsTotalBudget(t *testing.T) {
	payload := make([]byte, 1000)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer upstream.Close()

	// 500-byte budget with 1000-byte assets: only the first download fits.
	a, err := newApp(t.TempDir(), 10, 500)
	if err != nil {
		t.Fatal(err)
	}
	a.client = upstream.Client()
	assets := []ingest.AssetSnapshot{
		{BlockID: "b1", Source: "s1", SignedURL: upstream.URL},
		{BlockID: "b2", Source: "s2", SignedURL: upstream.URL},
		{BlockID: "b3", Source: "s3", SignedURL: upstream.URL},
	}
	urls, errCount := a.storeAssets(context.Background(), assets)

	if _, ok := urls["b1"]; !ok {
		t.Fatal("first asset should be stored within budget")
	}
	if _, ok := urls["b2"]; ok {
		t.Fatal("assets past the budget should be skipped")
	}
	if errCount == 0 {
		t.Fatal("expected a non-zero error count so the truncation surfaces as a warning")
	}
}

func TestStoreAssetsDownloadsAFileOnce(t *testing.T) {
	var downloads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		_, _ = w.Write([]byte("icon"))
	}))
	defer upstream.Close()

	a, err := newApp(t.TempDir(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	a.client = upstream.Client()
	const icon = "https://www.notion.so/icons/star.svg?mode=light"
	urls, errCount := a.storeAssets(context.Background(), []ingest.AssetSnapshot{
		{BlockID: "row-1:icon", Source: icon, SignedURL: upstream.URL},
		{BlockID: "row-2:icon", Source: icon, SignedURL: upstream.URL},
		{BlockID: "row-3:icon", Source: icon}, // signing failed for this row only
		{BlockID: "image", Source: "https://www.notion.so/icons/star.svg", SignedURL: upstream.URL},
	})
	if errCount != 0 {
		t.Fatalf("errors = %d, want none", errCount)
	}
	if got := downloads.Load(); got != 2 {
		t.Fatalf("downloads = %d, want one per source", got)
	}
	if urls["row-1:icon"] == "" || urls["row-2:icon"] != urls["row-1:icon"] || urls["row-3:icon"] != urls["row-1:icon"] {
		t.Fatalf("rows do not share the icon: %v", urls)
	}
	if urls["image"] == "" || urls["image"] == urls["row-1:icon"] {
		t.Fatalf("a source with another query is another file: %v", urls)
	}
}

func TestPagesCarrySecurityHeaders(t *testing.T) {
	recorder := httptest.NewRecorder()
	(&app{}).handleIndex(recorder, httptest.NewRequest("GET", "/", nil))
	policy := recorder.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self' " + katexJSURL, "base-uri 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(policy, want) {
			t.Errorf("content security policy %q lacks %q", policy, want)
		}
	}
	if got := recorder.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
}

func TestDocumentLoadsOnlyRequiredAssets(t *testing.T) {
	for _, body := range []string{homeDocument("", ""), homeDocument("Invalid link", "bad")} {
		if !strings.Contains(body, "/static/fullapp.css") || strings.Contains(body, "/static/notion.") || strings.Contains(body, "cdn.jsdelivr.net") {
			t.Error("the form should load only fullapp.css")
		}
	}
	plain := document("Page", "", "<p>Text</p>", true)
	if !strings.Contains(plain, "/static/notion.css") || !strings.Contains(plain, "/static/notion.js") || strings.Contains(plain, "cdn.jsdelivr.net") {
		t.Error("a text page should load the reader without KaTeX")
	}
	for _, equation := range []string{`<div class="notion-equation" role="math"></div>`, `<span class="notion-equation notion-equation--inline" role="math"></span>`} {
		body := document("Page", "", equation, true)
		if strings.Count(body, `integrity="sha384-`) != 2 || !strings.Contains(body, katexCSSIntegrity) || !strings.Contains(body, katexJSIntegrity) {
			t.Errorf("KaTeX files lack an integrity hash: %s", body)
		}
		katex := strings.Index(body, katexJSURL)
		if !strings.Contains(body, katexCSSURL) || katex < 0 || katex >= strings.Index(body, "/static/notion.js") {
			t.Error("KaTeX must load before the reader script")
		}
	}
}

func TestHomeShowsOneForm(t *testing.T) {
	w := httptest.NewRecorder()
	(&app{}).handleIndex(w, httptest.NewRequest("GET", "/", nil))
	if count := strings.Count(w.Body.String(), "<form "); count != 1 {
		t.Errorf("got %d forms", count)
	}
}

func TestAssetSandbox(t *testing.T) {
	a, err := newApp(t.TempDir(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer a.assetRoot.Close()
	const key = "1234567890123456"
	if err := a.assetRoot.WriteFile(key, []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	a.handleAsset(w, httptest.NewRequest("GET", "/assets/"+key, nil))
	if w.Header().Get("Content-Type") != "image/svg+xml" || w.Header().Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; sandbox" || w.Header().Get("Content-Disposition") != "" {
		t.Errorf("SVG headers = %v", w.Header())
	}
}

func TestSampleScriptMatchesEmbeddedCopy(t *testing.T) {
	source, err := os.ReadFile("../notion.js")
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := embeddedStatic.ReadFile("static/notion.js")
	if err != nil || string(source) != string(embedded) {
		t.Fatalf("embedded sample differs: %v", err)
	}
}

func TestStoreAssetsOverlapsDownloadsAndHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 4 {
			cancel()
		}
		<-r.Context().Done()
	}))
	defer upstream.Close()
	a, err := newApp(t.TempDir(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer a.assetRoot.Close()
	a.client = upstream.Client()
	assets := make([]ingest.AssetSnapshot, 7)
	for i := range assets {
		assets[i] = ingest.AssetSnapshot{BlockID: strconv.Itoa(i), Source: strconv.Itoa(i), SignedURL: upstream.URL}
	}
	_, failures := a.storeAssets(ctx, assets)
	if requests.Load() != 4 || failures != len(assets) {
		t.Errorf("requests=%d failures=%d", requests.Load(), failures)
	}
}

func TestPartialCollectionWarning(t *testing.T) {
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	s := &ingest.Snapshot{
		Truncated: ingest.SnapshotFlags{Collections: true},
		Assets:    []ingest.AssetSnapshot{{BlockID: "missing"}},
		Page: ingest.PageSnapshot{
			PageID: id,
			RecordMap: ingest.NormalizedRecordMap{
				Block: map[string]map[string]any{id: {"id": id, "type": "page"}},
			},
		},
	}
	html, err := (&app{}).renderSnapshot(t.Context(), s)
	if err != nil || !strings.Contains(html, "<li>1 asset download warning</li>") || !strings.Contains(html, "Collection data is incomplete") {
		t.Fatalf("rendered warning = %s, %v", html, err)
	}
}
