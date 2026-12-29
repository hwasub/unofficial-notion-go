package notion

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRenderPageCachedStoresRenderedHTMLOnDisk(t *testing.T) {
	initRenderCache(1<<20, t.TempDir())
	t.Cleanup(func() { initRenderCache(0, "") })

	const (
		rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		textID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	)
	input := RenderInput{
		RecordMap: marshalRecordMap(t, map[string]any{
			rootID: map[string]any{
				"id":      rootID,
				"type":    "page",
				"content": []string{textID},
			},
			textID: map[string]any{
				"id":   textID,
				"type": "text",
				"properties": map[string]any{
					"title": [][]any{{"Cached body"}},
				},
			},
		}),
		PageID: rootID,
	}

	first, err := RenderPageCached(input, "en")
	if err != nil {
		t.Fatal(err)
	}
	second, err := RenderPageCached(input, "en")
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("cached render changed: %q != %q", first, second)
	}
	stats := RenderCacheStats()
	if stats.Entries != 1 || stats.Misses != 1 || stats.Hits != 1 {
		t.Fatalf("stats = %+v, want one entry, one miss, one hit", stats)
	}
}

func TestRenderCacheKeyIncludesLocale(t *testing.T) {
	input := RenderInput{PageID: "page", RecordMap: []byte(`{"block":{}}`)}
	if RenderCacheKey(input, "en") == RenderCacheKey(input, "ko") {
		t.Fatal("RenderCacheKey did not include locale")
	}
}

func TestRenderCacheKeyIncludesLocalizationVersion(t *testing.T) {
	input := RenderInput{PageID: "page", RecordMap: []byte(`{"block":{}}`)}
	withVersion := input
	withVersion.LocalizationVersion = "fr-v2"
	if RenderCacheKey(input, "en") == RenderCacheKey(withVersion, "en") {
		t.Fatal("RenderCacheKey did not include LocalizationVersion")
	}
}

func TestRenderCacheKeyIncludesLocation(t *testing.T) {
	input := RenderInput{PageID: "page", RecordMap: []byte(`{"block":{}}`)}
	names := map[string]string{}
	for name, location := range map[string]*time.Location{
		"no location":      nil,
		"UTC":              time.UTC,
		"unnamed, 1 hour":  time.FixedZone("", 60*60),
		"unnamed, 2 hours": time.FixedZone("", 2*60*60),
	} {
		input.Location = location
		key := RenderCacheKey(input, "en")
		if other, ok := names[key]; ok {
			t.Fatalf("RenderCacheKey is the same for %q and %q", name, other)
		}
		names[key] = name
	}
}

func TestRenderCacheKeyIncludesExplicitPageURLs(t *testing.T) {
	input := RenderInput{PageID: "page", RecordMap: []byte(`{"block":{}}`)}
	withURL := input
	withURL.PageURLs = map[string]string{"page": "/render?id=page"}
	if RenderCacheKey(input, "en") == RenderCacheKey(withURL, "en") {
		t.Fatal("RenderCacheKey did not include PageURLs")
	}
}

func TestRenderCacheKeyIncludesUnsafeFlag(t *testing.T) {
	input := RenderInput{PageID: "page", RecordMap: []byte(`{"block":{}}`)}
	unsafe := input
	unsafe.UnsafeRenderNotionSignedURLs = true
	if RenderCacheKey(input, "en") == RenderCacheKey(unsafe, "en") {
		t.Fatal("RenderCacheKey did not include UnsafeRenderNotionSignedURLs")
	}
}

func TestRenderCacheKeyIncludesEffectiveRenderLimits(t *testing.T) {
	input := RenderInput{PageID: "page", RecordMap: []byte(`{"block":{}}`)}
	explicitDefaults := input
	explicitDefaults.MaxRecordMapBytes = DefaultMaxRecordMapBytes
	explicitDefaults.MaxBlocks = DefaultMaxBlocks
	explicitDefaults.MaxOutputBytes = DefaultMaxOutputBytes
	if RenderCacheKey(input, "en") != RenderCacheKey(explicitDefaults, "en") {
		t.Fatal("zero and explicit default limits produced different cache keys")
	}

	tests := []struct {
		name   string
		change func(*RenderInput)
	}{
		{"record_map", func(in *RenderInput) { in.MaxRecordMapBytes = 1 }},
		{"blocks", func(in *RenderInput) { in.MaxBlocks = 1 }},
		{"output", func(in *RenderInput) { in.MaxOutputBytes = 1 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			strict := input
			tt.change(&strict)
			if RenderCacheKey(input, "en") == RenderCacheKey(strict, "en") {
				t.Fatalf("RenderCacheKey did not include effective %s limit", tt.name)
			}
		})
	}
}

func TestRenderPageCachedDoesNotBypassStricterRenderLimits(t *testing.T) {
	const (
		rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		textID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	)
	base := RenderInput{
		RecordMap: marshalRecordMap(t, map[string]any{
			rootID: map[string]any{
				"id":      rootID,
				"type":    "page",
				"content": []string{textID},
			},
			textID: map[string]any{
				"id":         textID,
				"type":       "text",
				"properties": map[string]any{"title": [][]any{{"Cached body"}}},
			},
		}),
		PageID:            rootID,
		MaxRecordMapBytes: -1,
		MaxBlocks:         -1,
		MaxOutputBytes:    -1,
	}

	tests := []struct {
		name   string
		strict func(*RenderInput)
		want   error
	}{
		{"record_map", func(in *RenderInput) { in.MaxRecordMapBytes = 1 }, ErrRecordMapTooLarge},
		{"blocks", func(in *RenderInput) { in.MaxBlocks = 1 }, ErrTooManyBlocks},
		{"output", func(in *RenderInput) { in.MaxOutputBytes = 1 }, ErrOutputTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			initRenderCache(1<<20, t.TempDir())
			t.Cleanup(func() { initRenderCache(0, "") })
			if _, err := RenderPageCached(base, "en"); err != nil {
				t.Fatalf("populate permissive cache: %v", err)
			}
			strict := base
			tt.strict(&strict)
			if _, err := RenderPageCached(strict, "en"); !errors.Is(err, tt.want) {
				t.Fatalf("strict cached render error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestRenderPageCachedBypassesCacheForUnsafeURLs(t *testing.T) {
	initRenderCache(1<<20, t.TempDir())
	t.Cleanup(func() { initRenderCache(0, "") })

	const rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	input := RenderInput{
		RecordMap: marshalRecordMap(t, map[string]any{
			rootID: map[string]any{
				"id":   rootID,
				"type": "page",
			},
		}),
		PageID:                       rootID,
		UnsafeRenderNotionSignedURLs: true,
	}

	if _, err := RenderPageCached(input, "en"); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderPageCached(input, "en"); err != nil {
		t.Fatal(err)
	}

	stats := RenderCacheStats()
	if stats.Entries != 0 || stats.Hits != 0 || stats.Misses != 0 {
		t.Fatalf("stats = %+v, want no cache activity for unsafe renders", stats)
	}
}

func TestDiskRenderCacheEvictsOnlyOverBudget(t *testing.T) {
	cache := &DiskRenderCache{dir: t.TempDir(), maxBytes: 400}
	value := strings.Repeat("x", 100)
	for i, key := range []string{"aa01", "aa02"} {
		if _, err := cache.Do(key, func() (string, error) { return value, nil }); err != nil {
			t.Fatal(err)
		}
		if got := cache.Snapshot(); got.Entries != i+1 || got.Evictions != 0 {
			t.Fatalf("after %d puts within budget: %+v", i+1, got)
		}
	}
	if _, err := cache.Do("aa03", func() (string, error) { return value, nil }); err != nil {
		t.Fatal(err)
	}
	stats := cache.Snapshot()
	if stats.Evictions != 1 || stats.UsedBytes > 400 || stats.Entries != 2 {
		t.Fatalf("after exceeding the budget: %+v, want one eviction back under 400 bytes", stats)
	}
	if stats.Misses != 3 || stats.Hits != 0 {
		t.Fatalf("hits/misses = %d/%d, want 0/3 for three distinct first loads", stats.Hits, stats.Misses)
	}
}

func TestRenderCacheSeparatesHistoricalOffsets(t *testing.T) {
	initRenderCache(1<<20, t.TempDir())
	t.Cleanup(func() { initRenderCache(0, "") })
	zone, err := time.LoadLocation("America/Montevideo")
	if err != nil {
		t.Fatal(err)
	}
	id := hardeningID('c', 0)
	page := collectionPage{
		schema: map[string]any{"c": map[string]any{"type": "created_time", "name": "Created"}},
		view:   map[string]any{"type": "table"},
		rows:   []map[string]any{{}},
		blocks: map[string]any{id: map[string]any{"id": id, "type": "page", "created_time": time.Date(2014, 1, 1, 2, 30, 0, 0, time.UTC).UnixMilli()}},
	}
	input := RenderInput{PageID: collectionPageRootID, RecordMap: page.marshal(t), Location: zone}
	first, err := RenderPageCached(input, "en")
	if err != nil {
		t.Fatal(err)
	}
	input.Location = time.FixedZone(zone.String(), -3*3600)
	want, err := RenderPage(input)
	if err != nil || want == first {
		t.Fatalf("fixture did not change dates: %v %s", err, first)
	}
	if got, err := RenderPageCached(input, "en"); err != nil || got != want {
		t.Errorf("reused a different calendar day: %v", err)
	}
}
