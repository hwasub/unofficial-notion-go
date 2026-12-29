package reader

import (
	"testing"

	"github.com/hwasub/unofficial-notion-go/ingest"
)

func TestMapAssetPreservesExactSources(t *testing.T) {
	const plain = "https://example.test/photo"
	const small = plain + "?size=small"
	for _, order := range [][]string{{plain, small}, {small, plain}} {
		urls := map[string]string{}
		for _, source := range order {
			MapAsset(urls, ingest.AssetSnapshot{BlockID: "id:" + source, Source: source}, source)
		}
		for _, source := range order {
			if urls[source] != source || urls["id:"+source] != source {
				t.Error(urls)
			}
		}
	}
}
