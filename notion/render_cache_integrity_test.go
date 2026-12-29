package notion

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// cacheTestPage returns the input of a page with one paragraph of text.
func cacheTestPage(t *testing.T, text string) RenderInput {
	t.Helper()
	const (
		rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		textID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	)
	return RenderInput{
		RecordMap: marshalRecordMap(t, map[string]any{
			rootID: map[string]any{"id": rootID, "type": "page", "content": []string{textID}},
			textID: map[string]any{"id": textID, "type": "text", "properties": map[string]any{"title": [][]any{{text}}}},
		}),
		PageID: rootID,
	}
}

// Renders, evictions, statistics and a new cache at the same time must never
// hand out the HTML of another page or a part of one.
func TestRenderPageCachedIsSafeForConcurrentUse(t *testing.T) {
	dir := t.TempDir()
	initRenderCache(8<<10, dir) // small, so that entries are evicted
	t.Cleanup(func() { initRenderCache(0, "") })

	inputs := make([]RenderInput, 24)
	want := make([]string, len(inputs))
	for i := range inputs {
		inputs[i] = cacheTestPage(t, fmt.Sprintf("entry %d %s", i, strings.Repeat("x", 600)))
		html, err := RenderPage(inputs[i])
		if err != nil {
			t.Fatal(err)
		}
		want[i] = html
	}

	var wg sync.WaitGroup
	for worker := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 300 {
				n := (worker*7 + i) % len(inputs)
				got, err := RenderPageCached(inputs[n], "en")
				if err != nil {
					t.Errorf("render %d: %v", n, err)
					return
				}
				if got != want[n] {
					t.Errorf("render %d returned %d bytes that are not its HTML of %d bytes", n, len(got), len(want[n]))
					return
				}
				if i%50 == 0 {
					_ = RenderCacheStats()
				}
				if worker == 0 && i%100 == 99 {
					initRenderCache(8<<10, dir)
				}
			}
		}()
	}
	wg.Wait()
	if stats := RenderCacheStats(); stats.UsedBytes > 2*stats.LimitBytes {
		t.Errorf("the cache holds %d bytes, more than twice its limit of %d", stats.UsedBytes, stats.LimitBytes)
	}
}

// A file that a crash or a full disk left incomplete, or that holds something
// other than what was written for its key, is not served as the page.
func TestRenderPageCachedIgnoresDamagedEntries(t *testing.T) {
	initRenderCache(1<<20, t.TempDir())
	t.Cleanup(func() { initRenderCache(0, "") })

	stored := func(input RenderInput) (html string, path string, file []byte) {
		t.Helper()
		html, err := RenderPageCached(input, "en")
		if err != nil {
			t.Fatal(err)
		}
		path = currentRenderCache().pathFor(RenderCacheKey(input, "en"))
		if file, err = os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
		return html, path, file
	}
	input := cacheTestPage(t, strings.Repeat("real body ", 40))
	first, path, file := stored(input)
	_, _, otherFile := stored(cacheTestPage(t, "another page"))
	for name, damaged := range map[string]string{
		"empty file":            "",
		"half of the file":      string(file[:len(file)/2]),
		"file without its end":  string(file[:len(file)-1]),
		"HTML alone":            first,
		"other HTML":            `<script>alert(1)</script>`,
		"entry of another page": string(otherFile),
	} {
		if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := RenderPageCached(input, "en")
		if err != nil {
			t.Fatal(err)
		}
		if got != first {
			t.Errorf("%s: RenderPageCached returned %q, want a new render", name, got)
		}
	}
}

// A process that ends while it writes an entry leaves a temporary file. It is
// removed once it is old, or it would stay outside the limit for good.
func TestRenderCacheRemovesStaleTemporaryFiles(t *testing.T) {
	initRenderCache(4<<10, t.TempDir())
	t.Cleanup(func() { initRenderCache(0, "") })

	input := cacheTestPage(t, "body")
	if _, err := RenderPageCached(input, "en"); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(filepath.Dir(currentRenderCache().pathFor(RenderCacheKey(input, "en"))), ".deadbeef.html.123.tmp")
	if err := os.WriteFile(stale, []byte(strings.Repeat("x", 64<<10)), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	for i := range 2 * renderCacheRescanPuts {
		if _, err := RenderPageCached(cacheTestPage(t, fmt.Sprintf("body %d", i)), "en"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(stale); err == nil {
		t.Errorf("a temporary file of an hour ago is still there after %d new entries", 2*renderCacheRescanPuts)
	}
}

func TestCacheBudgetSpansVersions(t *testing.T) {
	c := DiskRenderCache{dir: t.TempDir(), maxBytes: 3}
	for _, name := range []string{"v9", "vendor", "v1-other"} {
		path := filepath.Join(c.dir, name)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "entry.html"), []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := c.Snapshot(); got.Entries != 1 || got.UsedBytes != 4 {
		t.Error(got)
	}
	if used := c.prune(); used != 0 || c.Snapshot().Evictions != 1 {
		t.Error(c.Snapshot())
	}
	for _, name := range []string{"vendor", "v1-other"} {
		if _, err := os.Stat(filepath.Join(c.dir, name, "entry.html")); err != nil {
			t.Fatal(err)
		}
	}
}
