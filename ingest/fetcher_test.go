package ingest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

type fakePageClient struct {
	getPageCalls        []string
	getPageOptions      []notionapi.PageOptions
	getPageRecordMap    map[string]any
	getPageErr          error
	collectionCalls     []collectionCall
	collectionData      map[string]any
	collectionDataFunc  func(collectionID, viewID string) (map[string]any, error)
	signedURLCalledWith []string
	signedURLErr        error
}

type collectionCall struct {
	CollectionID string
	ViewID       string
	SpaceID      string
	UserTimeZone string
}

func (f *fakePageClient) GetPage(_ context.Context, pageID string, opts notionapi.PageOptions) (map[string]any, error) {
	f.getPageCalls = append(f.getPageCalls, pageID)
	f.getPageOptions = append(f.getPageOptions, opts)
	if f.getPageErr != nil {
		return nil, f.getPageErr
	}
	return cloneMap(f.getPageRecordMap), nil
}

func (f *fakePageClient) AddSignedURLs(_ context.Context, recordMap map[string]any, contentBlockIDs []string) error {
	f.signedURLCalledWith = append([]string{}, contentBlockIDs...)
	if f.signedURLErr != nil {
		return f.signedURLErr
	}
	if _, ok := recordMap["signed_urls"]; !ok {
		recordMap["signed_urls"] = map[string]any{}
	}
	return nil
}

func (f *fakePageClient) GetCollectionData(_ context.Context, collectionID string, viewID string, _ any, opts notionapi.CollectionOptions) (map[string]any, error) {
	f.collectionCalls = append(f.collectionCalls, collectionCall{CollectionID: collectionID, ViewID: viewID, SpaceID: opts.SpaceID, UserTimeZone: opts.UserTimeZone})
	if f.collectionDataFunc != nil {
		return f.collectionDataFunc(collectionID, viewID)
	}
	return cloneMap(f.collectionData), nil
}

func TestFetchSnapshotFetchesOnlyRequestedPage(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	childID := "878d7114-b59d-453e-adbb-d56faf9c66d4"
	client := &fakePageClient{getPageRecordMap: recordMap(
		pageBlock(rootID, "Root", []string{childID}),
		pageBlock(childID, "Child", nil),
	)}
	snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimits(), FetchOptions{
		Client: client,
		Now:    fixedNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(client.getPageCalls, []string{rootID}) {
		t.Fatalf("getPage calls = %#v", client.getPageCalls)
	}
	if snapshot.Page.PageID != rootID || snapshot.Page.Title != "Root" {
		t.Fatalf("snapshot page = %#v", snapshot.Page)
	}
}

func TestFetchSnapshotSigningFailureIsBestEffort(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	client := &fakePageClient{
		getPageRecordMap: recordMap(pageBlock(rootID, "Root", nil)),
		signedURLErr:     errors.New("boom https://file.notion.com/test?signature=temporary"),
	}
	var loggedSigningFailure bool
	snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimits(), FetchOptions{
		Client: client,
		Now:    fixedNow,
		Log: func(event string, fields map[string]any) {
			if event == "notion_asset_signing_failed" {
				if strings.Contains(fmt.Sprint(fields["error"]), "temporary") {
					t.Error("logged temporary query")
				}
				loggedSigningFailure = true
			}
		},
	})
	if err != nil {
		t.Fatalf("expected snapshot to succeed, got %v", err)
	}
	if !loggedSigningFailure {
		t.Fatal("expected notion_asset_signing_failed log event")
	}
	if len(snapshot.Errors) != 1 {
		t.Fatalf("snapshot errors = %#v", snapshot.Errors)
	}
	if strings.Contains(snapshot.Errors[0].Message, "temporary") {
		t.Error("temporary query retained in signing failure")
	}
	if snapshot.Errors[0].PageID != rootID {
		t.Fatalf("snapshot error page id = %q", snapshot.Errors[0].PageID)
	}
	if !strings.Contains(snapshot.Errors[0].Message, "asset URL signing failed") {
		t.Fatalf("snapshot error message = %q", snapshot.Errors[0].Message)
	}
}

func TestFetchSnapshotReportsMissingBlocks(t *testing.T) {
	const (
		rootID    = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
		textID    = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		goneID    = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		privateID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	)
	mention := boxed(map[string]any{"id": textID, "type": "text", "parent_id": rootID, "properties": map[string]any{
		"title": []any{[]any{"‣", []any{[]any{"p", privateID}}}},
	}})
	tests := []struct {
		name     string
		children []string
		limit    int
		missing  int
		content  int
		mentions int
		errors   int
	}{
		{name: "missing content is counted and reported", children: []string{textID, goneID}, limit: 5, missing: 2, content: 1, mentions: 1, errors: 1},
		{name: "a private mention is only counted", children: []string{textID}, limit: 5, missing: 1, mentions: 1},
		{name: "only missing content", children: []string{goneID}, limit: 1, missing: 1, content: 1, errors: 1},
		{name: "strict requests report nothing", children: []string{textID, goneID}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakePageClient{getPageRecordMap: map[string]any{"block": map[string]any{
				rootID: pageBlock(rootID, "Root", tc.children)[1],
				textID: mention,
			}}}
			limits := testLimits()
			limits.MaxMissingBlocks = tc.limit
			var logged int
			snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, limits, FetchOptions{
				Client: client,
				Now:    fixedNow,
				Log: func(event string, _ map[string]any) {
					if event == "notion_blocks_missing" {
						logged++
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := client.getPageOptions[0].MaxMissingBlocks; got != tc.limit {
				t.Fatalf("page client limit = %d, want %d", got, tc.limit)
			}
			if snapshot.MissingBlocks != tc.missing || len(snapshot.Errors) != tc.errors {
				t.Fatalf("missing = %d, errors = %#v", snapshot.MissingBlocks, snapshot.Errors)
			}
			if snapshot.MissingContentBlocks != tc.content || snapshot.MissingMentions != tc.mentions {
				t.Fatalf("missing content = %d, mentions = %d", snapshot.MissingContentBlocks, snapshot.MissingMentions)
			}
			if (logged > 0) != (tc.missing > 0) {
				t.Fatalf("logged %d missing-block events", logged)
			}
		})
	}
}

func TestFetchSnapshotRejectsMaxBlocks(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	childID := "878d7114-b59d-453e-adbb-d56faf9c66d4"
	client := &fakePageClient{getPageRecordMap: recordMap(
		pageBlock(rootID, "Root", nil),
		pageBlock(childID, "Child", nil),
	)}
	_, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimitsWithMaxBlocks(1), FetchOptions{Client: client, Now: fixedNow})
	if err == nil {
		t.Fatal("expected error")
	}
	httpErr, ok := AsHTTPError(err)
	if !ok || httpErr.StatusCode != 413 || httpErr.Code != "max_blocks_exceeded" {
		t.Fatalf("error = %#v", err)
	}
}

func TestFetchSnapshotPassesMaxBlocksToPageClient(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	client := &fakePageClient{getPageRecordMap: recordMap(pageBlock(rootID, "Root", nil))}
	_, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimitsWithMaxBlocks(17), FetchOptions{Client: client, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if len(client.getPageOptions) != 1 {
		t.Fatalf("get page options = %#v", client.getPageOptions)
	}
	if client.getPageOptions[0].MaxBlocks != 17 {
		t.Fatalf("MaxBlocks passed to GetPage = %d, want 17", client.getPageOptions[0].MaxBlocks)
	}
}

func TestFetchSnapshotMarksAssetTruncationOnlyWhenAssetsDropped(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	image1ID := "2ad6e61c-f824-80c9-a6c4-d251043457d3"
	image2ID := "3ad6e61c-f824-80c9-a6c4-d251043457d3"
	client := &fakePageClient{getPageRecordMap: recordMap(
		pageBlock(rootID, "Root", []string{image1ID, image2ID}),
		imageBlock(image1ID, "https://www.notion.so/images/page-cover/solid_blue.png"),
		imageBlock(image2ID, "https://www.notion.so/images/page-cover/solid_red.png"),
	)}

	exact, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimitsWithMaxAssets(2), FetchOptions{Client: client, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if exact.Truncated.Assets {
		t.Fatalf("exact asset limit marked truncated: %+v", exact.Truncated)
	}

	truncated, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimitsWithMaxAssets(1), FetchOptions{Client: client, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if !truncated.Truncated.Assets || len(truncated.Assets) != 1 || truncated.Page.AssetCount != 2 {
		t.Fatalf("asset truncation = flags %+v, assets %d, total %d", truncated.Truncated, len(truncated.Assets), truncated.Page.AssetCount)
	}
}

// An icon that many rows share is one file. It must not use up the places of
// other files, nor make a page that shows all its files look incomplete.
func TestFetchSnapshotAssetLimitCountsFiles(t *testing.T) {
	sharedIcon := append(slices.Repeat([]string{"icon"}, 250), "cover")
	keptIcons := make([]int, 0, 200)
	for i := range 199 {
		keptIcons = append(keptIcons, i)
	}
	tests := []struct {
		name      string
		files     []string // the file that each image of the page shows
		limit     int
		want      []int // images whose file is listed
		truncated bool
	}{
		{"shared file before another one", sharedIcon, 200, append(keptIcons, 250), false},
		{"places left for repeated files", []string{"a", "a", "b", "a"}, 3, []int{0, 1, 2}, false},
		{"more files than places", []string{"a", "a", "b", "c", "d"}, 3, []int{0, 2, 3}, true},
		{"no places", []string{"a"}, 0, []int{}, true},
		{"no files", nil, 0, []int{}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ids, blocks := []string{}, [][2]any{}
			for i, file := range tc.files {
				ids = append(ids, fmt.Sprintf("image-%03d", i))
				blocks = append(blocks, imageBlock(ids[i], "https://www.notion.so/images/page-cover/"+file+".png"))
			}
			client := &fakePageClient{getPageRecordMap: recordMap(append(blocks, pageBlock(databasePageID, "Root", ids))...)}
			snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: databasePageID}, testLimitsWithMaxAssets(tc.limit), FetchOptions{Client: client, Now: fixedNow})
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, asset := range snapshot.Assets {
				got = append(got, asset.BlockID)
			}
			want := []string{}
			for _, i := range tc.want {
				want = append(want, ids[i])
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("listed images = %v, want %v", got, want)
			}
			if snapshot.Truncated.Assets != tc.truncated || snapshot.Page.AssetCount != len(tc.files) {
				t.Errorf("truncated = %v, total = %d, want %v and %d", snapshot.Truncated.Assets, snapshot.Page.AssetCount, tc.truncated, len(tc.files))
			}
		})
	}
}

func TestFetchSnapshotDoesNotMarkExactBlockLimitAsTruncated(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	childID := "878d7114-b59d-453e-adbb-d56faf9c66d4"
	client := &fakePageClient{getPageRecordMap: recordMap(
		pageBlock(rootID, "Root", []string{childID}),
		pageBlock(childID, "Child", nil),
	)}
	snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimitsWithMaxBlocks(2), FetchOptions{Client: client, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Truncated.Blocks {
		t.Fatalf("exact block limit marked truncated: %+v", snapshot.Truncated)
	}
}

func TestFetchSnapshotExplainsLinksWithoutAPageID(t *testing.T) {
	_, err := FetchSnapshot(context.Background(), FetchRequest{URL: "https://team.notion.site/"}, testLimits(), FetchOptions{Client: &fakePageClient{}})
	httpErr, ok := AsHTTPError(err)
	if !ok || httpErr.StatusCode != http.StatusBadRequest || !strings.Contains(httpErr.Message, "32-character ID") {
		t.Fatalf("error = %#v", err)
	}
}

func TestFetchSnapshotMapsNotFound(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	client := &fakePageClient{getPageErr: errors.New(`Notion page not found "root"`)}
	_, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimits(), FetchOptions{Client: client, Now: fixedNow})
	httpErr, ok := AsHTTPError(err)
	if !ok || httpErr.StatusCode != 404 || httpErr.Code != "notion_page_not_found" {
		t.Fatalf("error = %#v", err)
	}
}

func TestMapNotionUpstreamErrors(t *testing.T) {
	tests := []struct {
		name       string
		cause      error
		statusCode int
		code       string
		retryAfter int
	}{
		{
			name:       "upstream 404",
			cause:      &notionapi.HTTPError{StatusCode: http.StatusNotFound, Message: "missing"},
			statusCode: http.StatusNotFound,
			code:       "notion_page_not_found",
		},
		{
			name:       "upstream 429",
			cause:      &notionapi.HTTPError{StatusCode: http.StatusTooManyRequests, Message: "rate limited", RetryAfterMS: 2500},
			statusCode: http.StatusTooManyRequests,
			code:       "notion_rate_limited",
			retryAfter: 2500,
		},
		{
			name:       "oversized response",
			cause:      &notionapi.HTTPError{StatusCode: http.StatusRequestEntityTooLarge, Code: notionapi.ErrorCodeMaxResponseBytesExceeded, Message: "notion response exceeded max response bytes"},
			statusCode: http.StatusRequestEntityTooLarge,
			code:       notionapi.ErrorCodeMaxResponseBytesExceeded,
		},
		{
			name:       "missing blocks",
			cause:      &notionapi.HTTPError{StatusCode: http.StatusBadGateway, Code: notionapi.ErrorCodeMissingBlocks, Message: "incomplete page"},
			statusCode: http.StatusBadGateway,
			code:       notionapi.ErrorCodeMissingBlocks,
		},
		{
			name:       "upstream 5xx",
			cause:      &notionapi.HTTPError{StatusCode: http.StatusServiceUnavailable, Message: "temporarily unavailable"},
			statusCode: http.StatusBadGateway,
			code:       "notion_upstream_error",
		},
		{
			name:       "upstream 400 preserved, not 500",
			cause:      &notionapi.HTTPError{StatusCode: http.StatusBadRequest, Message: "bad request"},
			statusCode: http.StatusBadRequest,
			code:       "notion_upstream_error",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mapNotionError(tc.cause)
			if got.StatusCode != tc.statusCode || got.Code != tc.code || got.RetryAfterMS != tc.retryAfter {
				t.Fatalf("mapNotionError = %#v", got)
			}
		})
	}
}

func TestFetchSnapshotRepairsCollectionQueries(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	collectionBlockID := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	collectionID := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	viewID := "cccccccc-cccc-cccc-cccc-cccccccccccc"
	rowID := "dddddddd-dddd-dddd-dddd-dddddddddddd"
	client := &fakePageClient{
		getPageRecordMap: map[string]any{
			"block": map[string]any{
				rootID:            pageBlock(rootID, "Root", []string{collectionBlockID})[1],
				collectionBlockID: boxed(map[string]any{"id": collectionBlockID, "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}, "space_id": "space-id"}),
			},
			"collection": map[string]any{},
			"collection_view": map[string]any{
				viewID: boxed(map[string]any{"id": viewID, "type": "board", "name": "Board", "format": map[string]any{}}),
			},
			"collection_query": map[string]any{
				collectionID: map[string]any{viewID: map[string]any{"collection_group_results": map[string]any{"blockIds": []any{rowID}}}},
			},
			"signed_urls": map[string]any{},
		},
		collectionData: map[string]any{
			"result": map[string]any{"reducerResults": map[string]any{
				"board_columns": map[string]any{"results": []any{map[string]any{"value": map[string]any{"type": "select", "value": "Ready"}, "visible": true}}},
			}},
			"recordMap": recordMap(pageBlock(rowID, "Card", nil)),
		},
	}
	snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimits(), FetchOptions{Client: client, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(client.collectionCalls, []collectionCall{{CollectionID: collectionID, ViewID: viewID, SpaceID: "space-id"}}) {
		t.Fatalf("collection calls = %#v", client.collectionCalls)
	}
	query := snapshot.Page.RecordMap.CollectionQuery.(map[string]any)
	viewQuery := query[collectionID].(map[string]any)[viewID].(map[string]any)
	if viewQuery["board_columns"] == nil {
		t.Fatalf("collection query not repaired: %#v", viewQuery)
	}
	if title := GetTitle(snapshot.Page.RecordMap.Block[rowID]); title != "Card" {
		t.Fatalf("merged row title = %q", title)
	}
}

func TestFetchSnapshotRejectsCollectionRepairOverMaxBlocks(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	collectionBlockID := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	collectionID := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	viewID := "cccccccc-cccc-cccc-cccc-cccccccccccc"
	rowID := "dddddddd-dddd-dddd-dddd-dddddddddddd"
	client := &fakePageClient{
		getPageRecordMap: map[string]any{
			"block": map[string]any{
				rootID:            pageBlock(rootID, "Root", []string{collectionBlockID})[1],
				collectionBlockID: boxed(map[string]any{"id": collectionBlockID, "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}}),
			},
			"collection": map[string]any{},
			"collection_view": map[string]any{
				viewID: boxed(map[string]any{"id": viewID, "type": "table", "name": "Table", "format": map[string]any{}}),
			},
			"collection_query": map[string]any{
				collectionID: map[string]any{viewID: map[string]any{"collection_group_results": map[string]any{"blockIds": []any{rowID}}}},
			},
			"signed_urls": map[string]any{},
		},
		collectionData: map[string]any{
			"result":    map[string]any{"reducerResults": map[string]any{}},
			"recordMap": recordMap(pageBlock(rowID, "Card", nil)),
		},
	}
	_, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimitsWithMaxBlocks(2), FetchOptions{Client: client, Now: fixedNow})
	httpErr, ok := AsHTTPError(err)
	if !ok || httpErr.StatusCode != http.StatusRequestEntityTooLarge || httpErr.Code != "max_blocks_exceeded" {
		t.Fatalf("error = %#v", err)
	}
}

func TestCollectionQueryNeedsRepairForGroupedViews(t *testing.T) {
	view := map[string]any{
		"type": "board",
		"format": map[string]any{
			"board_columns_by": map[string]any{"property": "K{tS", "type": "multi_select"},
			"board_columns": []any{
				map[string]any{"property": "K{tS", "value": map[string]any{"type": "multi_select", "value": "group 1"}},
			},
		},
	}
	query := map[string]any{
		"collection_group_results": map[string]any{"blockIds": []any{"row-id"}},
	}
	recordMap := map[string]any{
		"block": map[string]any{"row-id": boxed(map[string]any{"id": "row-id", "type": "page"})},
	}
	if !collectionQueryNeedsRepair(query, view, recordMap) {
		t.Fatal("expected grouped collection query to need repair")
	}
}

// A collection_view block discovered while merging repair results must itself
// be repaired on a later pass, not silently skipped.
func TestRepairProcessesCollectionViewsDiscoveredDuringRepair(t *testing.T) {
	collectionA, viewA := "aaaa-collection", "aaaa-view"
	collectionB, viewB := "bbbb-collection", "bbbb-view"
	client := &fakePageClient{}
	client.collectionDataFunc = func(collectionID, _ string) (map[string]any, error) {
		if collectionID == collectionA {
			return map[string]any{
				"result": map[string]any{"reducerResults": map[string]any{
					"collection_group_results": map[string]any{"blockIds": []any{}},
				}},
				"recordMap": map[string]any{
					"block": map[string]any{
						"bbbb-block": map[string]any{"value": map[string]any{"id": "bbbb-block", "type": "collection_view", "collection_id": collectionB, "view_ids": []any{viewB}}},
					},
					"collection_view": map[string]any{
						viewB: map[string]any{"value": map[string]any{"id": viewB, "type": "table", "format": map[string]any{}}},
					},
				},
			}, nil
		}
		return map[string]any{
			"result": map[string]any{"reducerResults": map[string]any{
				"collection_group_results": map[string]any{"blockIds": []any{}},
			}},
		}, nil
	}
	recordMap := map[string]any{
		"block": map[string]any{
			"aaaa-block": map[string]any{"value": map[string]any{"id": "aaaa-block", "type": "collection_view", "collection_id": collectionA, "view_ids": []any{viewA}}},
		},
		"collection_view": map[string]any{
			viewA: map[string]any{"value": map[string]any{"id": viewA, "type": "table", "format": map[string]any{}}},
		},
	}
	if _, err := repairCollectionQueries(context.Background(), client, recordMap, "", 0, collectionReducerLimit, "", func(string, map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	want := []collectionCall{
		{CollectionID: collectionA, ViewID: viewA},
		{CollectionID: collectionB, ViewID: viewB},
	}
	if !reflect.DeepEqual(client.collectionCalls, want) {
		t.Fatalf("collection calls = %#v, want %#v", client.collectionCalls, want)
	}
}

// When the repair response carries reducerResults that cannot be read as a
// map, an existing (possibly usable) query must not be clobbered by it.
func TestRepairPreservesExistingQueryWhenReducerResultsMalformed(t *testing.T) {
	collectionID, viewID := "col-1", "view-1"
	client := &fakePageClient{collectionData: map[string]any{
		"result": map[string]any{"reducerResults": "garbage"},
	}}
	existingQuery := map[string]any{"collection_group_results": map[string]any{"blockIds": []any{"row-missing"}}}
	recordMap := map[string]any{
		"block": map[string]any{
			"block-1": map[string]any{"value": map[string]any{"id": "block-1", "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}}},
		},
		"collection_view": map[string]any{
			viewID: map[string]any{"value": map[string]any{"id": viewID, "type": "table", "format": map[string]any{}}},
		},
		"collection_query": map[string]any{
			collectionID: map[string]any{viewID: existingQuery},
		},
	}
	if _, err := repairCollectionQueries(context.Background(), client, recordMap, "", 0, collectionReducerLimit, "", func(string, map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	if len(client.collectionCalls) != 1 {
		t.Fatalf("collection calls = %#v, want exactly one", client.collectionCalls)
	}
	got := recordMap["collection_query"].(map[string]any)[collectionID].(map[string]any)[viewID]
	if !reflect.DeepEqual(got, existingQuery) {
		t.Fatalf("existing query clobbered: %#v", got)
	}
}

func TestRepairDeduplicatesViewIDs(t *testing.T) {
	collectionID, viewID := "col-1", "view-1"
	client := &fakePageClient{collectionData: map[string]any{
		"result": map[string]any{"reducerResults": map[string]any{
			"collection_group_results": map[string]any{"blockIds": []any{}},
		}},
	}}
	recordMap := map[string]any{
		"block": map[string]any{
			"block-1": map[string]any{"value": map[string]any{"id": "block-1", "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID, viewID}}},
		},
		"collection_view": map[string]any{
			viewID: map[string]any{"value": map[string]any{"id": viewID, "type": "table", "format": map[string]any{}}},
		},
	}
	if _, err := repairCollectionQueries(context.Background(), client, recordMap, "", 0, collectionReducerLimit, "", func(string, map[string]any) {}); err != nil {
		t.Fatal(err)
	}
	if len(client.collectionCalls) != 1 {
		t.Fatalf("collection calls = %#v, want exactly one", client.collectionCalls)
	}
}

// A page whose views keep reporting "needs repair" must stop at the per-page
// call budget with a degraded (but successful) result instead of fanning out
// without bound.
func TestRepairStopsAtCallBudget(t *testing.T) {
	collectionID := "col-1"
	viewIDs := make([]any, 0, maxCollectionRepairCalls*2)
	collectionViews := map[string]any{}
	for i := 0; i < maxCollectionRepairCalls*2; i++ {
		viewID := fmt.Sprintf("view-%03d", i)
		viewIDs = append(viewIDs, viewID)
		collectionViews[viewID] = map[string]any{"value": map[string]any{"id": viewID, "type": "table", "format": map[string]any{}}}
	}
	client := &fakePageClient{collectionData: map[string]any{}}
	recordMap := map[string]any{
		"block": map[string]any{
			"block-1": map[string]any{"value": map[string]any{"id": "block-1", "type": "collection_view", "collection_id": collectionID, "view_ids": viewIDs}},
		},
		"collection_view": collectionViews,
	}
	var budgetLogged bool
	report, err := repairCollectionQueries(context.Background(), client, recordMap, "", 0, collectionReducerLimit, "", func(event string, _ map[string]any) {
		if event == "notion_collection_repair_budget_exhausted" {
			budgetLogged = true
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(client.collectionCalls); got != maxCollectionRepairCalls {
		t.Fatalf("collection calls = %d, want %d", got, maxCollectionRepairCalls)
	}
	if !budgetLogged {
		t.Fatal("expected notion_collection_repair_budget_exhausted log event")
	}
	if !report.BudgetExhausted || len(report.Errors) == 0 {
		t.Fatalf("report = %+v, want BudgetExhausted with a surfaced error", report)
	}
}

func TestRepairReportsFailedView(t *testing.T) {
	collectionID, viewID := "col-1", "view-1"
	client := &fakePageClient{
		collectionDataFunc: func(string, string) (map[string]any, error) {
			return nil, fmt.Errorf("boom")
		},
	}
	recordMap := map[string]any{
		"block": map[string]any{
			"block-1": map[string]any{"value": map[string]any{"id": "block-1", "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}}},
		},
		"collection_view": map[string]any{
			viewID: map[string]any{"value": map[string]any{"id": viewID, "type": "table", "format": map[string]any{}}},
		},
	}
	report, err := repairCollectionQueries(context.Background(), client, recordMap, "", 0, collectionReducerLimit, "", func(string, map[string]any) {})
	if err != nil {
		t.Fatal(err)
	}
	if report.FailedViews != 1 || len(report.Errors) != 1 {
		t.Fatalf("report = %+v, want exactly one failed view surfaced as an error", report)
	}
}

func TestFetchSnapshotReportsCollectionReducerLimit(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	blockIDs := make([]any, 999)
	for i := range blockIDs {
		blockIDs[i] = fmt.Sprintf("row-%03d", i)
	}
	recordMap := recordMap(pageBlock(rootID, "Root", nil))
	recordMap["collection_query"] = map[string]any{
		"collection-id": map[string]any{
			"view-id": map[string]any{
				"collection_group_results": map[string]any{"blockIds": blockIDs},
			},
		},
	}
	client := &fakePageClient{getPageRecordMap: recordMap}
	var logged bool
	snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimits(), FetchOptions{
		Client: client,
		Now:    fixedNow,
		Log: func(event string, _ map[string]any) {
			logged = logged || event == "notion_collection_reducer_limit_reached"
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Truncated.Collections {
		t.Fatalf("collection truncation flag = false: %+v", snapshot.Truncated)
	}
	if !logged {
		t.Fatal("collection reducer limit event was not logged")
	}
	if len(snapshot.Errors) != 1 || !strings.Contains(snapshot.Errors[0].Message, "reducer row limit") {
		t.Fatalf("snapshot errors = %#v", snapshot.Errors)
	}
}

func testLimits() RequestLimits {
	return RequestLimits{MaxAssets: 200, MaxBlocks: 5000, TimeoutMS: 60000, MaxResponseBytes: 15728640}
}

func testLimitsWithMaxBlocks(maxBlocks int) RequestLimits {
	limits := testLimits()
	limits.MaxBlocks = maxBlocks
	return limits
}

func testLimitsWithMaxAssets(maxAssets int) RequestLimits {
	limits := testLimits()
	limits.MaxAssets = maxAssets
	return limits
}

func fixedNow() time.Time {
	return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
}

func pageBlock(id string, title string, content []string) [2]any {
	block := map[string]any{
		"id":         id,
		"type":       "page",
		"properties": map[string]any{"title": []any{[]any{title}}},
	}
	if content != nil {
		items := make([]any, 0, len(content))
		for _, child := range content {
			items = append(items, child)
		}
		block["content"] = items
	}
	return [2]any{id, boxed(block)}
}

func imageBlock(id string, source string) [2]any {
	return [2]any{id, boxed(map[string]any{
		"id":   id,
		"type": "image",
		"properties": map[string]any{
			"source": []any{[]any{source}},
		},
	})}
}

func recordMap(entries ...[2]any) map[string]any {
	blocks := map[string]any{}
	for _, entry := range entries {
		blocks[entry[0].(string)] = entry[1]
	}
	return map[string]any{"block": blocks, "collection": map[string]any{}, "collection_view": map[string]any{}, "collection_query": map[string]any{}, "signed_urls": map[string]any{}}
}

func boxed(value map[string]any) map[string]any {
	return map[string]any{"value": value}
}

func cloneMap(value map[string]any) map[string]any {
	return cloneAny(value).(map[string]any)
}

func cloneAny(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, child := range typed {
			out[key] = cloneAny(child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = cloneAny(child)
		}
		return out
	default:
		return typed
	}
}

type referencedRecordClient struct {
	*fakePageClient
	loadCalls []map[string]any
}

func (c *referencedRecordClient) LoadReferencedRecords(_ context.Context, recordMap map[string]any, _ notionapi.PageOptions) error {
	c.loadCalls = append(c.loadCalls, recordMap)
	users := notionrecordmap.EnsureMap(recordMap, "notion_user")
	users["eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"] = boxed(map[string]any{"id": "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee", "name": "Row owner", "email": "owner@example.com"})
	return nil
}

func TestFetchSnapshotLoadsRecordsReferencedByRepairedRows(t *testing.T) {
	rootID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	collectionBlockID := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	collectionID := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	viewID := "cccccccc-cccc-cccc-cccc-cccccccccccc"
	rowID := "dddddddd-dddd-dddd-dddd-dddddddddddd"
	client := &referencedRecordClient{fakePageClient: &fakePageClient{
		getPageRecordMap: map[string]any{
			"block": map[string]any{
				rootID:            pageBlock(rootID, "Root", []string{collectionBlockID})[1],
				collectionBlockID: boxed(map[string]any{"id": collectionBlockID, "type": "collection_view", "collection_id": collectionID, "view_ids": []any{viewID}}),
			},
			"collection_view": map[string]any{viewID: boxed(map[string]any{"id": viewID, "type": "table", "format": map[string]any{}})},
		},
		collectionData: map[string]any{
			"result":    map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []any{rowID}}}},
			"recordMap": recordMap(pageBlock(rowID, "Row", nil)),
		},
	}}

	snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimits(), FetchOptions{Client: client, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if len(client.loadCalls) != 1 {
		t.Fatalf("LoadReferencedRecords calls = %d, want 1 after repair", len(client.loadCalls))
	}
	if notionrecordmap.GetBlockValue(notionrecordmap.AsMap(client.loadCalls[0]["block"])[rowID]) == nil {
		t.Fatal("LoadReferencedRecords ran before the repaired row was merged")
	}
	want := map[string]map[string]any{"eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee": {"id": "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee", "name": "Row owner"}}
	if !reflect.DeepEqual(snapshot.Page.RecordMap.NotionUser, want) {
		t.Fatalf("snapshot users = %#v, want %#v", snapshot.Page.RecordMap.NotionUser, want)
	}

	unrepaired := &referencedRecordClient{fakePageClient: &fakePageClient{getPageRecordMap: recordMap(pageBlock(rootID, "Root", nil))}}
	if _, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, testLimits(), FetchOptions{Client: unrepaired, Now: fixedNow}); err != nil {
		t.Fatal(err)
	}
	if len(unrepaired.loadCalls) != 0 {
		t.Fatalf("LoadReferencedRecords calls without repair = %d, want 0", len(unrepaired.loadCalls))
	}
}

func TestFetchSnapshotPassesTheTimeZone(t *testing.T) {
	const rootID, viewID, collectionID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "cccccccc-cccc-cccc-cccc-cccccccccccc"
	client := &fakePageClient{
		getPageRecordMap: map[string]any{
			"block":           map[string]any{rootID: map[string]any{"value": map[string]any{"id": rootID, "type": "collection_view_page", "collection_id": collectionID, "view_ids": []any{viewID}}}},
			"collection_view": map[string]any{viewID: map[string]any{"value": map[string]any{"id": viewID, "type": "table"}}},
		},
		collectionData: map[string]any{},
	}
	if _, err := FetchSnapshot(context.Background(), FetchRequest{PageID: rootID}, RequestLimits{}, FetchOptions{Client: client, UserTimeZone: "Asia/Seoul"}); err != nil {
		t.Fatal(err)
	}
	if got := client.getPageOptions[0].UserTimeZone; got != "Asia/Seoul" {
		t.Errorf("page time zone = %q", got)
	}
	if len(client.collectionCalls) != 1 || client.collectionCalls[0].UserTimeZone != "Asia/Seoul" {
		t.Errorf("repair calls = %+v", client.collectionCalls)
	}
}

func TestUpstreamErrorTextOmitsTemporaryQuery(t *testing.T) {
	const message = "read https://file.notion.com/test?signature=temporary and http://example.org/x#token failed"
	for _, cause := range []error{errors.New(message), &notionapi.HTTPError{Message: message}, &HTTPError{Message: message}} {
		if got := mapNotionError(cause).Message; got != "read https://file.notion.com/test and http://example.org/x failed" {
			t.Errorf("temporary query in %T", cause)
		}
	}
}

func TestSnapshotTitleOmitsSuggestions(t *testing.T) {
	const root = "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	title := []any{[]any{"Visible "}, []any{"SECRETDRAFT", []any{[]any{"si", "x"}}}}
	client := &fakePageClient{getPageRecordMap: recordMap([2]any{root, boxed(map[string]any{"id": root, "type": "page", "properties": map[string]any{"title": title}})})}
	snapshot, err := FetchSnapshot(t.Context(), FetchRequest{PageID: root}, testLimits(), FetchOptions{Client: client, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshot.Page.Title; got != "Visible" {
		t.Errorf("title = %q", got)
	}
}

func TestMissingBlockLogOmitsInvalidIDs(t *testing.T) {
	const valid = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	const invalid = "https://file.notion.so/a?signature=secret"
	client := &fakePageClient{getPageRecordMap: map[string]any{"block": map[string]any{
		limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"content": []any{valid, invalid}, "properties": map[string]any{"title": mention("bad")}}),
	}}}
	limits := testLimits()
	limits.MaxMissingBlocks = 5
	var logged map[string]any
	snap, err := FetchSnapshot(t.Context(), FetchRequest{PageID: limitsPageID}, limits, FetchOptions{Client: client, Log: func(event string, fields map[string]any) {
		if event == "notion_blocks_missing" {
			logged = fields
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if snap.MissingBlocks != 3 || logged["invalid_ids"] != 2 || !reflect.DeepEqual(logged["content"], []string{valid}) || len(logged["mentions"].([]string)) != 0 {
		t.Errorf("missing %d, logged %v", snap.MissingBlocks, logged)
	}
}
