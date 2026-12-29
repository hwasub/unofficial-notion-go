package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/hwasub/unofficial-notion-go/notion"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

const exampleID = "1ad6e61c-f824-80c9-a6c4-d251043457d3"

func TestZeroDefaultsAndPageFallback(t *testing.T) {
	req := FetchRequest{PageID: "invalid", URL: "https://www.notion.so/" + exampleID, MaxAssets: 50}
	limits := RequestLimitsForRequest(req, DefaultLimits{})
	if limits.MaxAssets != 50 || limits.MaxBlocks != 5000 || limits.TimeoutMS != 60000 {
		t.Errorf("limits = %+v", limits)
	}
	client := &fakePageClient{getPageRecordMap: recordMap(pageBlock(exampleID, "Page", nil))}
	if _, err := FetchSnapshot(t.Context(), req, limits, FetchOptions{Client: client}); err != nil {
		t.Fatal(err)
	}
}

func TestRawRootRequiresNormalization(t *testing.T) {
	raw, _ := json.Marshal(recordMap(pageBlock(exampleID, "Page", nil)))
	_, err := notion.RenderPage(notion.RenderInput{PageID: exampleID, RecordMap: raw})
	if err == nil || !strings.Contains(err.Error(), "ingest.NormalizeRecordMap") {
		t.Fatalf("raw map error = %v", err)
	}
}

func TestFetchAndRenderSnapshot(t *testing.T) {
	client := &fakePageClient{getPageRecordMap: recordMap(pageBlock(exampleID, "Page", nil)), signedURLErr: errors.New("signing failed")}
	opts := FetchOptions{Client: client}
	req := FetchRequest{PageID: exampleID, MaxAssets: 50, MaxBlocks: 12, MaxMissingBlocks: 3}
	s, err := Fetch(t.Context(), req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if s.Limits.MaxAssets != 50 || client.getPageOptions[0].MaxBlocks != 12 || client.getPageOptions[0].MaxMissingBlocks != 3 {
		t.Fatal("request limits not applied")
	}
	s.MissingBlocks, s.MissingContentBlocks, s.MissingMentions = 3, 2, 1
	s.Truncated.Collections = true
	s.Assets = []AssetSnapshot{{BlockID: "row:icon", Source: "https://example.com/photo?a#b"}}
	converted, err := s.RenderSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(s)
	got, _ := json.Marshal(converted)
	if string(got) != string(want) {
		t.Errorf("converted snapshot differs from wire format")
	}
	if err := notion.ValidateSnapshot(converted, exampleID); err != nil {
		t.Fatal(err)
	}
	if keys := converted.Assets[0].Keys(); !reflect.DeepEqual(keys, []string{"row:icon", "https://example.com/photo?a#b", "https://example.com/photo"}) {
		t.Errorf("keys = %v", keys)
	}
	in := notion.InputForSnapshot(converted)
	if len(in.Warnings) != 2 || in.Warnings[1].Kind != notion.RenderWarningCollectionsTruncated {
		t.Errorf("warnings = %v", in.Warnings)
	}
	if _, err := notion.RenderPage(in); err != nil {
		t.Fatal(err)
	}
	if _, err := (*Snapshot)(nil).RenderSnapshot(); err == nil {
		t.Error("nil snapshot accepted")
	}
	s.Page.RecordMap.CollectionQuery = make(chan int)
	if _, err := s.RenderSnapshot(); err == nil {
		t.Error("invalid record map accepted")
	}
}

type cancelOnSign struct {
	*fakePageClient
	cancel context.CancelFunc
}

func (c cancelOnSign) AddSignedURLs(ctx context.Context, _ map[string]any, _ []string) error {
	c.cancel()
	return ctx.Err()
}

func TestRenderURLForwardsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := cancelOnSign{&fakePageClient{getPageRecordMap: recordMap(pageBlock(exampleID, "Page", nil))}, cancel}
	html, err := RenderURL(ctx, exampleID, FetchOptions{Client: client})
	if html != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled render returned %d bytes and %v", len(html), err)
	}
}

func TestRenderClientSkipsAssetSigning(t *testing.T) {
	api := newFakeNotion(t)
	api.page(map[string]any{
		exampleID: boxedBlock(exampleID, "page", map[string]any{"format": map[string]any{"page_icon": "attachment:icon:star.png"}}),
	}, nil)
	client := notionapi.New(notionapi.WithAPIBaseURL(api.server.URL))
	for _, tc := range []struct {
		client   PageClient
		requests int64
	}{
		{renderClient{client}, 1},
		{client, 2},
	} {
		api.requests.Store(0)
		_, err := RenderURL(t.Context(), exampleID, FetchOptions{Client: tc.client})
		if err != nil || api.requests.Load() != tc.requests {
			t.Errorf("%T made %d requests, want %d, error %v", tc.client, api.requests.Load(), tc.requests, err)
		}
	}
}
