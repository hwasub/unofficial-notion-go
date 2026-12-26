package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/hwasub/unofficial-notion-go/ingest"
)

func TestDownloadAssetsDownloadsAFileOnce(t *testing.T) {
	var downloads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		_, _ = w.Write([]byte("icon"))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	urls, available := downloadAssets(context.Background(), upstream.Client(), []ingest.AssetSnapshot{
		{BlockID: "row-1:icon", Source: "icon", SignedURL: upstream.URL},
		{BlockID: "row-2:icon", Source: "icon", SignedURL: upstream.URL},
		{BlockID: "image", Source: "image", SignedURL: upstream.URL},
	}, dir)
	if downloads.Load() != 2 || available != 3 {
		t.Fatalf("downloads = %d for %d assets, want 2 for 3", downloads.Load(), available)
	}
	if urls["row-1:icon"] == "" || urls["row-2:icon"] != urls["row-1:icon"] || urls["image"] == urls["row-1:icon"] {
		t.Fatalf("asset URLs = %v, want one shared by the rows", urls)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatalf("files = %v, error = %v, want one per source", files, err)
	}
}

// An asset over the size limit is not kept, and neither is the part of it
// that was written.
func TestDownloadRefusesAnAssetOverTheSizeLimit(t *testing.T) {
	megabyte := make([]byte, 1<<20)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range maxAssetBytes>>20 + 1 {
			if _, err := w.Write(megabyte); err != nil {
				return
			}
		}
	}))
	defer upstream.Close()

	target := filepath.Join(t.TempDir(), "asset")
	if err := download(context.Background(), upstream.Client(), upstream.URL, target); err == nil {
		t.Fatalf("download kept an asset of more than %d MiB", maxAssetBytes>>20)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("the part that was written is still there: %v", err)
	}
}
