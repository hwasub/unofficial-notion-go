package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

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
	if got := strings.Count(body, `value="https://team.notion.site/&#34;&gt;&lt;script&gt;"`); got != 2 {
		t.Fatalf("link kept in %d inputs, want both: %s", got, body)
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
	if body := recorder.Body.String(); strings.Count(body, `integrity="sha384-`) != 2 {
		t.Errorf("KaTeX files lack an integrity hash: %s", body)
	}
}
