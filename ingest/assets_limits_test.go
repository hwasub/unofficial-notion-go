package ingest

import (
	"fmt"
	"strings"
	"testing"
)

// assetSources returns count sources joined by commas, each made by format
// from its index.
func assetSources(format string, count int) string {
	var b strings.Builder
	for i := range count {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, format, i)
	}
	return b.String()
}

// One value can name many assets, and each asset repeats what it belongs to:
// the name of its property in its key, the space of its block in its address.
// Text of any length in the place of those must not be repeated with them.
func TestCollectAssetsDoesNotRepeatLongTextForEveryAsset(t *testing.T) {
	long := strings.Repeat("p", 64<<10)
	icons, attachments := assetSources("/icons/%x", 20000), assetSources("attachment:%x:f", 10000)
	for name, tc := range map[string]struct {
		input int
		block map[string]any
	}{
		"property name": {len(long) + len(icons), map[string]any{"properties": map[string]any{
			"title": []any{[]any{"Page"}},
			long:    []any{[]any{icons}},
		}}},
		"space ID": {len(long) + len(attachments), map[string]any{"space_id": long, "properties": map[string]any{
			"title": []any{[]any{attachments}},
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			recordMap := NormalizeRecordMap(map[string]any{"block": map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", tc.block)}})
			returned := 0
			for _, asset := range CollectAssets(recordMap, limitsPageID) {
				returned += len(asset.BlockID) + len(asset.PageID) + len(asset.Type) + len(asset.Source) + len(asset.SignedURL) + len(asset.Filename)
			}
			if returned > 4*tc.input {
				t.Errorf("a block of %d KiB gave assets of %d KiB", tc.input>>10, returned>>10)
			}
		})
	}
}

// Text such as "/icons/1,/icons/2,…" names an asset every few bytes. The
// assets of a page are bounded before the limit of the request is applied.
func TestFetchSnapshotBoundsTheAssetsAPageNames(t *testing.T) {
	const sources, maxAssets = 50000, 200
	notion := newFakeNotion(t)
	notion.page(map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{
		"properties": map[string]any{"title": []any{[]any{assetSources("/icons/%x", sources)}}},
	})}, nil)
	snapshot, err := notion.fetch(RequestLimits{MaxAssets: maxAssets})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Page.AssetCount == 0 || snapshot.Page.AssetCount > maxCollectedAssets {
		t.Errorf("the page has %d assets, want between 1 and %d", snapshot.Page.AssetCount, maxCollectedAssets)
	}
	if len(snapshot.Assets) != maxAssets || !snapshot.Truncated.Assets {
		t.Errorf("the snapshot holds %d assets (truncated: %v), want the first %d", len(snapshot.Assets), snapshot.Truncated.Assets, maxAssets)
	}
}
