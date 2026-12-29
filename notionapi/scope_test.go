package notionapi

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func TestPageQueriesOnlyNeededCoversAndSignsRows(t *testing.T) {
	const root = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	for _, typ := range []string{"table", "list", "calendar", "timeline", "gallery", "board"} {
		t.Run(typ, func(t *testing.T) {
			c := referenceServer(t, func(endpoint string, body map[string]any, _ *http.Request) (int, any) {
				switch endpoint {
				case "loadPageChunk":
					return 200, map[string]any{"recordMap": map[string]any{
						"block":           map[string]any{root: boxed(map[string]any{"id": root, "type": "collection_view_page", "collection_id": "db", "view_ids": []string{"v"}})},
						"collection":      map[string]any{"db": boxed(map[string]any{"id": "db"})},
						"collection_view": map[string]any{"v": boxed(map[string]any{"id": "v", "type": typ, "format": map[string]any{typ + "_cover": map[string]any{"type": "page_content"}}})},
					}}
				case "queryCollection":
					reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
					if got := notionrecordmap.AsMap(reducers["collection_group_results"])["loadContentCover"]; got != (typ == "gallery" || typ == "board") {
						t.Errorf("loadContentCover = %v", got)
					}
					return 200, map[string]any{"recordMap": map[string]any{"block": map[string]any{"row": boxed(map[string]any{"id": "row", "type": "page", "format": map[string]any{"page_cover": "attachment:file:a.png"}})}}, "result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []string{"row"}}}}}
				case "getSignedFileUrls":
					return 200, map[string]any{"signedUrls": []string{"signed"}}
				}
				return 400, nil
			})
			rm, err := c.GetPage(context.Background(), root, PageOptions{FetchCollections: true, SignFileURLs: true})
			want := typ == "gallery" || typ == "board"
			signed := notionrecordmap.AsMap(rm["signed_urls"])["row"] == "signed"
			if err != nil || signed != want {
				t.Errorf("row cover signed=%t want %t, err %v", signed, want, err)
			}
		})
	}
}

func TestScopedRefreshSkipsUnrelatedRowsAndDeniedViews(t *testing.T) {
	const root = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	c := referenceServer(t, func(endpoint string, body map[string]any, _ *http.Request) (int, any) {
		t.Errorf("unexpected %s request for unavailable or unrelated data", endpoint)
		return 429, nil
	})
	rm := map[string]any{
		"block":           map[string]any{root: boxed(map[string]any{"id": root, "type": "collection_view_page", "view_ids": []any{"private"}, "collection_id": "db"})},
		"collection":      map[string]any{"db": boxed(map[string]any{"id": "db"})},
		"collection_view": map[string]any{"private": boxed(map[string]any{"role": "none"})},
		"collection_query": map[string]any{"other": map[string]any{"unrelated": map[string]any{
			"collection_group_results": map[string]any{"blockIds": []any{"invisible"}},
		}}},
	}
	if err := c.LoadReferencedRecords(context.Background(), rm, PageOptions{ReferenceRootID: root}); err != nil {
		t.Error(err)
	}
}

func TestGetPageReportsDeniedOrFailedQuery(t *testing.T) {
	const root = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	for _, which := range []string{"collection", "view", "blank", "failure"} {
		t.Run(which, func(t *testing.T) {
			var queries atomic.Int32
			c := referenceServer(t, func(endpoint string, body map[string]any, _ *http.Request) (int, any) {
				if endpoint == "queryCollection" {
					queries.Add(1)
					return 503, map[string]any{}
				}
				if endpoint != "loadPageChunk" {
					t.Errorf("unexpected %s", endpoint)
					return 400, nil
				}
				coll := map[string]any{"value": map[string]any{"id": "db", "schema": map[string]any{"title": map[string]any{"type": "title"}}}}
				view := map[string]any{"value": map[string]any{"id": "v", "type": "table"}}
				switch which {
				case "collection":
					coll["role"] = "none"
				case "view":
					view["role"] = "none"
				case "blank":
					view = map[string]any{"role": "none"}
				}
				return 200, map[string]any{"recordMap": map[string]any{
					"block":      map[string]any{root: boxed(map[string]any{"id": root, "type": "collection_view_page", "collection_id": "db", "view_ids": []string{"v"}})},
					"collection": map[string]any{"db": coll}, "collection_view": map[string]any{"v": view},
				}}
			})
			var warnings PageWarnings
			_, err := c.GetPage(context.Background(), root, PageOptions{FetchCollections: true, Warnings: &warnings})
			want := int32(0)
			if which == "failure" {
				want = 2
			}
			if err != nil || queries.Load() != want || len(warnings.Collections) != 1 {
				t.Errorf("err %v, queries %d, warnings %v", err, queries.Load(), warnings.Collections)
			}
		})
	}
}

func TestExplicitlyDeniedDirectQuery(t *testing.T) {
	c := referenceServer(t, func(string, map[string]any, *http.Request) (int, any) {
		t.Error("sent a query despite denial")
		return 200, map[string]any{}
	})
	if _, err := c.GetCollectionData(context.Background(), "c", "v", map[string]any{"role": "none", "value": map[string]any{"type": "table"}}, CollectionOptions{}); err == nil {
		t.Error("missing denial")
	}
}

func TestHiddenLanesDoNotLoadRowsOrCardImages(t *testing.T) {
	c := referenceServer(t, func(endpoint string, _ map[string]any, _ *http.Request) (int, any) {
		t.Errorf("loaded a hidden row or cover via %s", endpoint)
		return 200, map[string]any{}
	})
	view := map[string]any{"id": "v", "type": "board", "format": map[string]any{
		"board_columns_by": map[string]any{"type": "select", "property": "s"},
		"board_columns":    []any{map[string]any{"property": "s", "hidden": true, "value": map[string]any{"type": "select", "value": "Closed"}}},
		"board_cover":      map[string]any{"type": "page_content"}}}
	rm := map[string]any{"block": map[string]any{"r": map[string]any{"id": "r", "type": "page", "content": []any{"image"}}}, "collection_view": map[string]any{"v": view}, "collection_query": map[string]any{"c": map[string]any{"v": map[string]any{"results:select:Closed": map[string]any{"blockIds": []any{"r", "absent"}}}}}}
	if err := c.LoadReferencedRecords(t.Context(), rm, PageOptions{}); err != nil {
		t.Fatal(err)
	}
}
