// Command fullapp is a small public Notion renderer starter app.
package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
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
	"time"

	"github.com/hwasub/unofficial-notion-go/examples/internal/assethttp"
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
	writeHTML(w, http.StatusOK, document("Notion renderer starter", "", homeBody("", "")))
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
		writeHTML(w, http.StatusOK, document("Notion renderer starter", "", homeBody("Enter a public Notion page URL.", "")))
		return
	}
	release, ok := admitRender(w, r)
	if !ok {
		return
	}
	defer release()

	defaults := ingest.DefaultLimitsFromEnv()
	limits := ingest.RequestLimitsForRequest(req, defaults)

	snapshot, err := ingest.FetchSnapshot(r.Context(), req, limits, ingest.FetchOptions{})
	if err != nil {
		status, message := fetchFailure(err)
		writeHTML(w, status, document("Notion renderer starter", pageURL, homeBody(message, pageURL)))
		return
	}

	assetURLs, assetErrors := a.storeAssets(r.Context(), snapshot.Assets)

	recordMap, err := json.Marshal(snapshot.Page.RecordMap)
	if err != nil {
		http.Error(w, "marshal record map: "+err.Error(), http.StatusInternalServerError)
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
		Warnings:  warningsForSnapshot(snapshot, assetErrors),
	})
	if err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
		return
	}

	writeHTML(w, http.StatusOK, document(firstNonEmpty(snapshot.Page.Title, "Rendered Notion page"), pageURL, body))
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
	stored := map[string]string{} // public URL of each downloaded source
	var errors int
	var used int64
	budget := a.maxTotalBytes
	if budget <= 0 {
		budget = defaultMaxTotalAssetBytes
	}
	for _, asset := range assets {
		// Many blocks can show the same file, such as the icon of database rows.
		if publicURL := stored[asset.Source]; publicURL != "" {
			if asset.BlockID != "" {
				urls[asset.BlockID] = publicURL
			}
			continue
		}
		signedURL := strings.TrimSpace(asset.SignedURL)
		if signedURL == "" {
			errors++
			log.Printf("asset %s: missing signed URL", asset.BlockID)
			continue
		}
		if used >= budget {
			errors++
			log.Printf("asset %s: per-request asset budget of %d bytes reached, skipping the rest", asset.BlockID, budget)
			break
		}
		data, err := a.fetchAsset(ctx, signedURL)
		if err != nil {
			errors++
			log.Printf("asset %s: %v", asset.BlockID, err)
			continue
		}
		used += int64(len(data))

		key := hashKey(asset.BlockID, asset.Source)
		if err := writeFileAtomic(filepath.Join(a.assetDir, key), data); err != nil {
			errors++
			log.Printf("asset %s: write: %v", asset.BlockID, err)
			continue
		}

		publicURL := "/assets/" + key
		if asset.BlockID != "" {
			urls[asset.BlockID] = publicURL
		}
		if asset.Source != "" {
			stored[asset.Source] = publicURL
		}
		for _, source := range sourceURLKeys(asset.Source) {
			urls[source] = publicURL
		}
	}
	return urls, errors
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

	contentType, inline := safeAssetContentType(data)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !inline {
		w.Header().Set("Content-Disposition", "attachment")
	}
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

func homeBody(message, currentURL string) string {
	var out strings.Builder
	out.WriteString(`<section class="fullapp-home"><h1>Notion renderer starter</h1>`)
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
	out.WriteString(`<button type="submit">Render</button></div></form></section>`)
	return out.String()
}

func document(title, currentURL, body string) string {
	escapedTitle := html.EscapeString(firstNonEmpty(title, "Rendered Notion page"))
	var out strings.Builder
	out.WriteString(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">`)
	out.WriteString(`<meta name="viewport" content="width=device-width, initial-scale=1">`)
	out.WriteString(`<title>`)
	out.WriteString(escapedTitle)
	out.WriteString(`</title>`)
	out.WriteString(`<link rel="stylesheet" href="/static/notion.css">`)
	out.WriteString(`<link rel="stylesheet" href="/static/fullapp.css">`)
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
	out.WriteString(`<script defer src="/static/notion.js"></script>`)
	out.WriteString(`</head><body><header class="fullapp-topbar">`)
	out.WriteString(`<a class="fullapp-brand" href="/">unofficial-notion-go</a>`)
	out.WriteString(`<form class="fullapp-topbar__form" action="/render" method="get">`)
	out.WriteString(`<label class="fullapp-visually-hidden" for="topbar-url">Public Notion URL</label>`)
	out.WriteString(`<input id="topbar-url" name="url" type="url" autocomplete="url" value="`)
	out.WriteString(html.EscapeString(currentURL))
	out.WriteString(`" placeholder="https://www.notion.so/...">`)
	out.WriteString(`<button type="submit">Render</button></form></header>`)
	out.WriteString(`<main class="notion-body-wrap" data-collection-lightbox-labels data-lightbox-previous="Previous" data-lightbox-next="Next" data-lightbox-close="Close" data-lightbox-label="Image viewer">`)
	out.WriteString(body)
	out.WriteString(`</main></body></html>`)
	return out.String()
}

func warningsForSnapshot(snapshot *ingest.Snapshot, assetErrors int) []notion.RenderWarning {
	if snapshot == nil {
		return nil
	}
	warnings := make([]notion.RenderWarning, 0, 4)
	if len(snapshot.Errors) > 0 {
		warnings = append(warnings, notion.RenderWarning{Kind: notion.RenderWarningFetchErrors, Count: len(snapshot.Errors)})
	}
	if assetErrors > 0 {
		warnings = append(warnings, notion.RenderWarning{Kind: notion.RenderWarningAssetDownloadErrors, Count: assetErrors})
	}
	if snapshot.Truncated.Assets {
		warnings = append(warnings, notion.RenderWarning{Kind: notion.RenderWarningAssetsTruncated, Count: 1})
	}
	if snapshot.Truncated.Blocks {
		warnings = append(warnings, notion.RenderWarning{Kind: notion.RenderWarningBlocksTruncated, Count: 1})
	}
	return warnings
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

func sourceURLKeys(source string) []string {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil
	}
	keys := []string{source}
	parsed, err := url.Parse(source)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return keys
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	withoutQuery := parsed.String()
	if withoutQuery != source {
		keys = append(keys, withoutQuery)
	}
	return keys
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
