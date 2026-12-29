// Command fullapp is a small public Notion renderer starter app.
package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hwasub/unofficial-notion-go/examples/internal/assethttp"
	"github.com/hwasub/unofficial-notion-go/examples/internal/reader"
	"github.com/hwasub/unofficial-notion-go/ingest"
	"github.com/hwasub/unofficial-notion-go/notion"
)

const (
	maxAssetBytes = 64 << 20
	// defaultMaxTotalAssetBytes caps the total bytes one render downloads across
	// all of its assets, bounding a single request's disk use.
	defaultMaxTotalAssetBytes = 512 << 20
	katexCSSURL               = "https://cdn.jsdelivr.net/npm/katex@0.19.1/dist/katex.min.css"
	katexCSSIntegrity         = "sha384-WwGtaC6ywCHxA5cstpj/3+xIZvTez8dq2IcBQaXRkenHZ7FVVq1ZROtURwfbtTlG"
	katexJSURL                = "https://cdn.jsdelivr.net/npm/katex@0.19.1/dist/katex.min.js"
	katexJSIntegrity          = "sha384-a1WQdjRj162i159OYq041X6I4K8NenkrI09LlPmiHg0YOb7CR+wJOraXwK9abpnE"
)

//go:embed static
var embeddedStatic embed.FS

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address; the default accepts connections from this computer only")
	assetDir := flag.String("asset-dir", "", "directory for downloaded Notion assets; default: a temporary directory")
	maxAssets := flag.Int("max-assets", 200, "maximum Notion assets to discover and proxy per render")
	maxTotalBytes := flag.Int64("max-total-bytes", defaultMaxTotalAssetBytes, "maximum total bytes of assets to download per render")
	flag.Parse()

	static, err := fs.Sub(embeddedStatic, "static")
	if err != nil {
		log.Fatal(err)
	}

	app, err := newApp(*assetDir, *maxAssets, *maxTotalBytes)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("asset directory: %s", app.assetDir)

	mux := http.NewServeMux()
	mux.HandleFunc("/", app.handleIndex)
	mux.HandleFunc("/render", app.handleRender)
	mux.HandleFunc("/assets/", app.handleAsset)
	mux.Handle("/static/", cacheStatic(http.StripPrefix("/static/", http.FileServer(http.FS(static)))))
	// The renderer stylesheet comes from the library itself so it always
	// matches the HTML this build emits; the exact pattern wins over /static/.
	mux.Handle("/static/notion.css", cacheStatic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		io.WriteString(w, notion.StyleCSS())
	})))

	log.Printf("listening on %s", *addr)
	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	log.Fatal(server.ListenAndServe())
}

type app struct {
	assetDir      string
	assetRoot     *os.Root
	client        *http.Client
	maxAssets     int
	maxTotalBytes int64
}

func newApp(assetDir string, maxAssets int, maxTotalBytes int64) (*app, error) {
	if maxAssets <= 0 {
		maxAssets = 200
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = defaultMaxTotalAssetBytes
	}
	if strings.TrimSpace(assetDir) == "" {
		dir, err := os.MkdirTemp("", "unofficial-notion-go-assets-*")
		if err != nil {
			return nil, err
		}
		assetDir = dir
	}
	if err := os.MkdirAll(assetDir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(assetDir)
	if err != nil {
		return nil, err
	}
	return &app{
		assetDir:      assetDir,
		assetRoot:     root,
		client:        assethttp.NewClient(),
		maxAssets:     maxAssets,
		maxTotalBytes: maxTotalBytes,
	}, nil
}

func (a *app) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeHTML(w, http.StatusOK, homeDocument("", ""))
}

// renderSlots bounds the pages that are fetched and rendered at one time. A
// page may take some hundred megabytes while it is fetched.
var renderSlots = make(chan struct{}, 2)

// admitRender reports whether the request may render a page, and answers it
// when it may not. Rendering fetches from Notion on behalf of whoever asks, so
// a page of another site must not be able to start it in a visitor's browser.
func admitRender(w http.ResponseWriter, r *http.Request) (release func(), ok bool) {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "cross-site requests are not allowed", http.StatusForbidden)
		return nil, false
	}
	select {
	case renderSlots <- struct{}{}:
		return func() { <-renderSlots }, true
	case <-r.Context().Done():
		http.Error(w, "too busy", http.StatusServiceUnavailable)
		return nil, false
	}
}

func (a *app) handleRender(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	pageURL := strings.TrimSpace(r.URL.Query().Get("url"))
	req, ok := renderFetchRequest(r, a.maxAssets)
	if !ok {
		writeHTML(w, http.StatusOK, homeDocument("Enter a public Notion page URL.", ""))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	release, ok := admitRender(w, r.WithContext(ctx))
	if !ok {
		return
	}
	defer release()

	defaults := ingest.DefaultLimitsFromEnv()
	limits := ingest.RequestLimitsForRequest(req, defaults)

	snapshot, err := ingest.FetchSnapshot(ctx, req, limits, ingest.FetchOptions{AllowMissingMentions: true, LinkChildDatabases: true})
	if err != nil {
		status, message := fetchFailure(err)
		writeHTML(w, status, homeDocument(message, pageURL))
		return
	}

	body, err := a.renderSnapshot(ctx, snapshot)
	if err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
		return
	}

	writeHTML(w, http.StatusOK, document(firstNonEmpty(snapshot.Page.Title, "Rendered Notion page"), pageURL, body, true))
}

func (a *app) renderSnapshot(ctx context.Context, snapshot *ingest.Snapshot) (string, error) {
	assetURLs, assetErrors := a.storeAssets(ctx, snapshot.Assets)
	input, err := reader.Input(snapshot, assetURLs, assetErrors)
	if err != nil {
		return "", err
	}
	pagePaths, err := notion.BuildPagePaths(input.RecordMap, input.PageID)
	if err != nil {
		return "", fmt.Errorf("build page links: %w", err)
	}
	input.PageURLs = renderPageURLs(pagePaths)
	input.ShowRowProperties = true
	return notion.RenderPageContext(ctx, input)
}

// fetchFailure returns the HTTP status and the message that explain a failed
// fetch, for example 400 for a link without a page ID.
func fetchFailure(err error) (int, string) {
	if httpErr, ok := ingest.AsHTTPError(err); ok {
		return httpErr.StatusCode, httpErr.Message
	}
	return http.StatusBadGateway, err.Error()
}

func renderFetchRequest(r *http.Request, maxAssets int) (ingest.FetchRequest, bool) {
	if r == nil {
		return ingest.FetchRequest{}, false
	}
	pageID := strings.TrimSpace(r.URL.Query().Get("id"))
	if pageID != "" {
		return ingest.FetchRequest{PageID: pageID, MaxAssets: maxAssets}, true
	}
	pageURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if pageURL == "" {
		return ingest.FetchRequest{}, false
	}
	return ingest.FetchRequest{URL: pageURL, MaxAssets: maxAssets}, true
}

func renderPageURLs(pagePaths map[string]string) map[string]string {
	urls := make(map[string]string, len(pagePaths))
	for pageID := range pagePaths {
		urls[pageID] = "/render?id=" + url.QueryEscape(pageID)
	}
	return urls
}

func (a *app) storeAssets(ctx context.Context, assets []ingest.AssetSnapshot) (map[string]string, int) {
	urls := make(map[string]string, len(assets)*3)
	// Keep exact sources separate from query-free aliases. Two different queries
	// can refer to different files.
	files := make([]ingest.AssetSnapshot, 0, len(assets))
	seen := map[string]bool{}
	for _, asset := range assets {
		if strings.TrimSpace(asset.SignedURL) == "" || (asset.Source != "" && seen[asset.Source]) {
			continue
		}
		seen[asset.Source] = true
		files = append(files, asset)
	}
	remaining := a.maxTotalBytes
	if remaining <= 0 {
		remaining = defaultMaxTotalAssetBytes
	}
	stored := map[string]string{}
	for len(files) > 0 && remaining > 0 && ctx.Err() == nil {
		// Reserve a file's maximum size per slot so concurrency cannot increase
		// the one-file overshoot of the serial byte budget.
		count := min(len(files), 4, 1+int((remaining-1)/maxAssetBytes))
		batch := files[:count]
		files = files[count:]
		sizes := make([]int, count)
		paths := make([]string, count)
		var wg sync.WaitGroup
		for i, asset := range batch {
			wg.Go(func() {
				data, err := a.fetchAsset(ctx, asset.SignedURL)
				if err != nil {
					return
				}
				sizes[i] = len(data)
				key := hashKey(asset.BlockID, asset.Source)
				if err := writeFileAtomic(filepath.Join(a.assetDir, key), data); err == nil {
					paths[i] = "/assets/" + key
				}
			})
		}
		wg.Wait()
		for i, asset := range batch {
			remaining -= int64(sizes[i])
			if paths[i] == "" {
				continue
			}
			if asset.Source != "" {
				stored[asset.Source] = paths[i]
			}
			reader.MapAsset(urls, asset, paths[i])
		}
	}
	failed := 0
	for _, asset := range assets {
		if public := stored[asset.Source]; public != "" {
			if asset.BlockID != "" {
				urls[asset.BlockID] = public
			}
		} else if asset.Source != "" || urls[asset.BlockID] == "" {
			failed++
		}
	}
	return urls, failed
}

// writeFileAtomic writes data to a temp file in the same directory and renames
// it into place, so a request reading /assets/<key> never observes a partial
// file while a concurrent render is still downloading it.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

func (a *app) fetchAsset(ctx context.Context, src string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAssetBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAssetBytes {
		return nil, fmt.Errorf("asset exceeds %d MiB", maxAssetBytes>>20)
	}
	return data, nil
}

func (a *app) handleAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/assets/")
	if !validAssetKey(key) {
		http.NotFound(w, r)
		return
	}
	data, err := a.assetRoot.ReadFile(key)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	assethttp.SetHeaders(w.Header(), data)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// writeHTML sends a page with headers that limit what it can do. Scripts and
// styles come from this origin and the pinned KaTeX files; images, media and
// embeds may also come from other HTTPS sites.
func writeHTML(w http.ResponseWriter, status int, html string) {
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	header.Set("Content-Security-Policy", "default-src 'none'; "+
		"script-src 'self' "+katexJSURL+"; "+
		"style-src 'self' 'unsafe-inline' "+katexCSSURL+"; "+
		"font-src https://cdn.jsdelivr.net/npm/katex@0.19.1/; "+
		"img-src 'self' https:; media-src 'self' https:; frame-src https:; "+
		"base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(status)
	io.WriteString(w, html)
}

func homeDocument(message, currentURL string) string {
	var out strings.Builder
	out.WriteString(`<section class="fullapp-home">
<svg width="112" height="82" viewBox="0 0 112 82" fill="none" aria-hidden="true">
  <g stroke="var(--ink)" stroke-width="2" stroke-linejoin="round" stroke-linecap="round">
    <path d="M4 24Q35 18 56 34Q80 18 108 24V70Q81 67 56 78Q28 66 4 70Z" fill="var(--action)"/>
    <path d="M11 17Q35 15 56 31Q78 15 101 17V62Q78 61 56 74Q34 61 11 62Z" fill="var(--surface)"/>
    <path d="M56 31V74M21 30Q34 31 45 38M21 40Q34 41 45 48M21 50Q34 51 39 55M68 38Q79 31 91 30M68 48Q79 41 91 40" stroke-width="1.5"/>
    <path d="M75 22V54L81 47L87 50V18Z" fill="#f5bc55"/>
    <path d="M47 15L43 7M56 12V2M65 15L69 7" stroke="var(--action)"/>
  </g>
</svg>
<h1>Read a Notion page</h1><p>Paste a public link to view the page in this browser.</p>`)
	if message != "" {
		out.WriteString(`<p class="fullapp-message" role="alert">`)
		out.WriteString(html.EscapeString(message))
		out.WriteString(`</p>`)
	}
	out.WriteString(`<form class="fullapp-form" action="/render" method="get">`)
	out.WriteString(`<label for="notion-url">Public Notion URL</label>`)
	out.WriteString(`<div class="fullapp-form__row"><input id="notion-url" name="url" type="url" autocomplete="url" value="`)
	out.WriteString(html.EscapeString(currentURL))
	out.WriteString(`" placeholder="https://www.notion.so/..." required>`)
	out.WriteString(`<button type="submit">Open page</button></div></form></section>`)
	return document("Notion reader", currentURL, out.String(), false)
}

func document(title, currentURL, body string, readerPage bool) string {
	escapedTitle := html.EscapeString(firstNonEmpty(title, "Rendered Notion page"))
	var out strings.Builder
	out.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">`)
	out.WriteString(`<meta name="viewport" content="width=device-width, initial-scale=1">`)
	out.WriteString(`<title>`)
	out.WriteString(escapedTitle)
	out.WriteString(`</title>`)
	if readerPage {
		out.WriteString(`<link rel="stylesheet" href="/static/notion.css">`)
	}
	out.WriteString(`<link rel="stylesheet" href="/static/fullapp.css">`)
	if readerPage && strings.Contains(body, `class="notion-equation`) {
		out.WriteString(`<link rel="stylesheet" href="`)
		out.WriteString(katexCSSURL)
		out.WriteString(`" integrity="`)
		out.WriteString(katexCSSIntegrity)
		out.WriteString(`" crossorigin="anonymous">`)
		out.WriteString(`<script defer src="`)
		out.WriteString(katexJSURL)
		out.WriteString(`" integrity="`)
		out.WriteString(katexJSIntegrity)
		out.WriteString(`" crossorigin="anonymous"></script>`)
	}
	if readerPage {
		out.WriteString(`<script defer src="/static/notion.js"></script>`)
	}
	out.WriteString(`</head><body><header class="fullapp-topbar">`)
	out.WriteString(`<a class="fullapp-brand" href="/"><svg width="28" height="28" viewBox="0 0 28 28" fill="none" aria-hidden="true"><rect width="28" height="28" rx="7" fill="currentColor"/><path d="M7 8h5l2 2 2-2h5v12h-5l-2 2-2-2H7zM14 10v12" stroke="var(--paper)" stroke-width="1.6" stroke-linejoin="round"/></svg>Notion reader</a>`)
	if readerPage {
		out.WriteString(`<form class="fullapp-topbar__form" action="/render" method="get">`)
		out.WriteString(`<label class="fullapp-visually-hidden" for="topbar-url">Public Notion URL</label>`)
		out.WriteString(`<input id="topbar-url" name="url" type="url" autocomplete="url" value="`)
		out.WriteString(html.EscapeString(currentURL))
		out.WriteString(`" placeholder="https://www.notion.so/...">`)
		out.WriteString(`<button type="submit">Open page</button></form>`)
	}
	out.WriteString(`</header>`)
	out.WriteString(`<main class="notion-body-wrap" data-collection-lightbox-labels data-lightbox-previous="Previous" data-lightbox-next="Next" data-lightbox-close="Close" data-lightbox-label="Image viewer">`)
	out.WriteString(body)
	out.WriteString(`</main></body></html>`)
	return out.String()
}

func hashKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:16]
}

func validAssetKey(key string) bool {
	if len(key) != 16 {
		return false
	}
	for _, ch := range key {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
