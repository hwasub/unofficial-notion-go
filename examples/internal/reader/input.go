// Package reader prepares a fetched page for the example programs.
package reader

import (
	"github.com/hwasub/unofficial-notion-go/ingest"
	"github.com/hwasub/unofficial-notion-go/notion"
)

// Input includes both capture warnings and any assets the example could not save.
func Input(fetched *ingest.Snapshot, urls map[string]string, failed int) (notion.RenderInput, error) {
	snapshot, err := fetched.RenderSnapshot()
	if err != nil {
		return notion.RenderInput{}, err
	}
	input := notion.InputForSnapshot(snapshot)
	input.AssetURLs = urls
	if failed > 0 {
		input.Warnings = append(input.Warnings, notion.RenderWarning{Kind: notion.RenderWarningAssetDownloadErrors, Count: failed})
	}
	return input, nil
}

// MapAsset registers exact keys first. Query-free aliases fill gaps only.
func MapAsset(urls map[string]string, asset ingest.AssetSnapshot, publicURL string) {
	for _, key := range notion.AssetSnapshot(asset).Keys() {
		if key == asset.Source || key == asset.BlockID || urls[key] == "" {
			urls[key] = publicURL
		}
	}
}
