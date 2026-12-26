// Command server renders public Notion pages over HTTP and proxies their
// assets from memory, demonstrating the caller-controlled asset-serving pattern
// the library expects.
//
// Usage:
//
//	go run ./examples/server -js examples/notion.js
//
// Then open http://localhost:8080/ and paste a public Notion page URL. The
// stylesheet served at /notion.css defaults to the embedded notion.StyleCSS();
// pass -css to serve a custom file instead, or -css none to skip it.
//
// This is a demonstration, not production code: assets are cached in memory and
// never evicted, non-media files are served as downloads, there is no
// authentication or rate limiting, and every request re-fetches the page from
// Notion.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hwasub/unofficial-notion-go/examples/internal/assethttp"
	"github.com/hwasub/unofficial-notion-go/ingest"
	"github.com/hwasub/unofficial-notion-go/notion"
)

// defaultMaxAssetBytes caps a single proxied asset. Larger downloads are
// rejected rather than silently truncated to a corrupt file.
const defaultMaxAssetBytes = 64 << 20

// Asset budgets bounding memory use. defaultMaxRequestAssetBytes caps the total
// bytes one /render call will download; defaultMaxStoreBytes caps the whole
// in-memory asset store across requests (this demo never evicts, so it refuses
// new assets once full). Operators should tune these for real traffic.
const (
	defaultMaxRequestAssetBytes = 256 << 20
	defaultMaxStoreBytes        = 512 << 20
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address; the default accepts connections from this computer only")
	cssPath := flag.String("css", "", "stylesheet served at /notion.css (default: embedded notion.StyleCSS(); \"none\" to skip)")
	jsPath := flag.String("js", "examples/notion.js", "script served at /notion.js")
	flag.Parse()

	srv := &server{
		assets:               map[string][]byte{},
		client:               assethttp.NewClient(),
		cssPath:              *cssPath,
		jsPath:               *jsPath,
		maxAssetBytes:        defaultMaxAssetBytes,
		maxRequestAssetBytes: defaultMaxRequestAssetBytes,
		maxStoreBytes:        defaultMaxStoreBytes,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", srv.handleIndex)
	mux.HandleFunc("/render", srv.handleRender)
	mux.HandleFunc("/assets/", srv.handleAsset)
	if *cssPath != "none" {
		mux.HandleFunc("/notion.css", srv.handleCSS)
	}
	if *jsPath != "" {
		mux.HandleFunc("/notion.js", srv.handleJS)
	}

	log.Printf("listening on %s", *addr)
	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	log.Fatal(httpServer.ListenAndServe())
}

type server struct {
	mu                   sync.Mutex
	assets               map[string][]byte
	usedBytes            int64 // total bytes currently held in assets
	client               *http.Client
	cssPath              string
	jsPath               string
	maxAssetBytes        int64 // per-asset download cap; <=0 uses defaultMaxAssetBytes
	maxRequestAssetBytes int64 // per-/render total download cap; <=0 uses default
	maxStoreBytes        int64 // whole in-memory store cap; <=0 uses default
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	setHTMLHeaders(w)
	io.WriteString(w, `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">`+
		`<title>Notion renderer demo</title></head><body>`+
		`<h1>Notion renderer demo</h1>`+
		`<form action="/render"><input name="url" size="80" `+
		`placeholder="https://www.notion.so/..."> <button>Render</button></form>`+
		`</body></html>`)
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

func (s *server) handleRender(w http.ResponseWriter, r *http.Request) {
	req, ok := renderFetchRequest(r, 200)
	if !ok {
		http.Error(w, "missing url or id query parameter", http.StatusBadRequest)
		return
	}
	release, ok := admitRender(w, r)
	if !ok {
		return
	}
	defer release()

	ctx := r.Context()
	defaults := ingest.DefaultLimitsFromEnv()
	limits := ingest.RequestLimitsForRequest(req, defaults)

	snapshot, err := ingest.FetchSnapshot(ctx, req, limits, ingest.FetchOptions{})
	if err != nil {
		status := http.StatusBadGateway
		if httpErr, ok := ingest.AsHTTPError(err); ok {
			status = httpErr.StatusCode // 400 for a link without a page ID, for example
		}
		http.Error(w, "fetch: "+err.Error(), status)
		return
	}

	// Download assets into the in-memory store and key the public /assets/<id>
	// URLs by both block ID and source URL, as RenderPage expects.
	assetURLs := s.proxyAssets(ctx, snapshot.Assets)

	recordMap, err := json.Marshal(snapshot.Page.RecordMap)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	pagePaths, err := notion.BuildPagePaths(recordMap, snapshot.RootPageID)
	if err != nil {
		http.Error(w, "build page links: "+err.Error(), http.StatusInternalServerError)
		return
	}
	body, err := notion.RenderPage(notion.RenderInput{
		RecordMap: recordMap,
		PageID:    snapshot.RootPageID,
		PageURLs:  renderPageURLs(pagePaths),
		AssetURLs: assetURLs,
	})
	if err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
		return
	}

	setHTMLHeaders(w)
	io.WriteString(w, document(snapshot.Page.Title, body, s.cssPath != "none", s.jsPath != ""))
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

func (s *server) proxyAssets(ctx context.Context, assets []ingest.AssetSnapshot) map[string]string {
	urls := make(map[string]string, len(assets)*2)
	budget := s.maxRequestAssetBytes
	if budget <= 0 {
		budget = defaultMaxRequestAssetBytes
	}
	var used int64
	for _, asset := range assets {
		// Many blocks can show the same file, such as the icon of database rows.
		if public := urls[asset.Source]; asset.Source != "" && public != "" {
			urls[asset.BlockID] = public
			continue
		}
		if strings.TrimSpace(asset.SignedURL) == "" {
			continue
		}
		if used >= budget {
			log.Printf("asset %s: per-request asset budget of %d bytes reached, skipping the rest", asset.BlockID, budget)
			break
		}
		data, err := s.fetch(ctx, asset.SignedURL)
		if err != nil {
			log.Printf("asset %s: %v", asset.BlockID, err)
			continue
		}
		used += int64(len(data))
		key := hashKey(asset.BlockID, asset.Source)
		if !s.store(key, data) {
			log.Printf("asset %s: in-memory asset store is full, skipping", asset.BlockID)
			continue
		}
		public := "/assets/" + key
		urls[asset.BlockID] = public
		if asset.Source != "" {
			urls[asset.Source] = public
		}
	}
	return urls
}

// store records an asset unless doing so would exceed the in-memory store cap.
// It returns whether the asset is available afterward (already present or newly
// stored). The demo never evicts, so it refuses new assets once full.
func (s *server) store(key string, data []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.assets[key]; ok {
		return true
	}
	limit := s.maxStoreBytes
	if limit <= 0 {
		limit = defaultMaxStoreBytes
	}
	if s.usedBytes+int64(len(data)) > limit {
		return false
	}
	s.assets[key] = data
	s.usedBytes += int64(len(data))
	return true
}

func (s *server) fetch(ctx context.Context, src string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %s", resp.Status)
	}
	limit := s.maxAssetBytes
	if limit <= 0 {
		limit = defaultMaxAssetBytes
	}
	// Read one extra byte so an asset exactly at the limit is accepted but an
	// oversized one is rejected instead of being silently truncated.
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("asset exceeds %d bytes", limit)
	}
	return data, nil
}

func (s *server) handleAsset(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/assets/")
	s.mu.Lock()
	data, ok := s.assets[key]
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	contentType, inline := safeAssetContentType(data)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !inline {
		w.Header().Set("Content-Disposition", "attachment")
	}
	_, _ = w.Write(data)
}

func (s *server) handleCSS(w http.ResponseWriter, r *http.Request) {
	if s.cssPath == "" {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		io.WriteString(w, notion.StyleCSS())
		return
	}
	http.ServeFile(w, r, s.cssPath)
}

func (s *server) handleJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	http.ServeFile(w, r, s.jsPath)
}

// setHTMLHeaders limits what a rendered page can do. Everything runs from this
// origin; images, media and embeds may also come from other HTTPS sites.
func setHTMLHeaders(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	header.Set("Content-Security-Policy", "default-src 'none'; "+
		"script-src 'self'; style-src 'self' 'unsafe-inline'; "+
		"img-src 'self' https:; media-src 'self' https:; frame-src https:; "+
		"base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
}

func safeAssetContentType(data []byte) (string, bool) {
	detected := strings.ToLower(strings.TrimSpace(http.DetectContentType(data)))
	switch {
	case strings.HasPrefix(detected, "image/") && detected != "image/svg+xml":
		return detected, true
	case strings.HasPrefix(detected, "audio/"), strings.HasPrefix(detected, "video/"):
		return detected, true
	case detected == "application/pdf":
		return detected, false
	default:
		return "application/octet-stream", false
	}
}

func hashKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:16]
}

func document(title, body string, includeCSS bool, includeJS bool) string {
	out := `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width, initial-scale=1">` +
		"<title>" + html.EscapeString(title) + "</title>"
	if includeCSS {
		out += `<link rel="stylesheet" href="/notion.css">`
	}
	if includeJS {
		out += `<script defer src="/notion.js"></script>`
	}
	out += `</head><body>` +
		`<main class="notion-body-wrap" data-collection-lightbox-labels data-lightbox-previous="Previous" data-lightbox-next="Next" data-lightbox-close="Close" data-lightbox-label="Image viewer">` +
		body + `</main></body></html>`
	return out
}
