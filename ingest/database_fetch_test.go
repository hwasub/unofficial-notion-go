package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

func databaseChunk() map[string]any {
	return map[string]any{
		"block":      map[string]any{limitsPageID: boxedBlock(limitsPageID, "collection_view_page", map[string]any{"collection_id": databaseID, "view_ids": []any{databaseViewID}})},
		"collection": map[string]any{databaseID: boxed(map[string]any{"id": databaseID})},
	}
}

func TestViewRecordFailuresNeverQueryWithoutFilters(t *testing.T) {
	for _, status := range []int{429, 503, 200} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var queries atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/loadPageChunk":
					json.NewEncoder(w).Encode(map[string]any{"recordMap": databaseChunk()})
				case "/syncRecordValuesMain":
					w.WriteHeader(status)
					json.NewEncoder(w).Encode(map[string]any{"recordMap": map[string]any{"collection_view": map[string]any{databaseViewID: map[string]any{"role": "none"}}}})
				default:
					queries.Add(1)
					fmt.Fprint(w, "{}")
				}
			}))
			defer srv.Close()
			snap, err := FetchSnapshot(context.Background(), FetchRequest{PageID: limitsPageID}, testLimits(), FetchOptions{Client: notionapi.New(notionapi.WithAPIBaseURL(srv.URL))})
			if queries.Load() != 0 {
				t.Errorf("sent %d unfiltered queries", queries.Load())
			}
			if status == 429 {
				if e, ok := AsHTTPError(err); !ok || e.Code != ErrorCodeRateLimited {
					t.Errorf("expected rate limit, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if snap.Truncated.Collections != (status == 503) || len(snap.Errors) != 1 {
				t.Errorf("truncated %t, warnings %v", snap.Truncated.Collections, snap.Errors)
			}
		})
	}
}

func TestCollectionRowsContinueToRequestedLimit(t *testing.T) {
	for _, tc := range []struct {
		rows, limit, want int
		cut               bool
	}{{999, 0, 999, false}, {1200, 0, 999, true}, {1200, 1200, 1200, false}, {1200, 1050, 1050, true}, {1200, 40, 40, true}} {
		t.Run(fmt.Sprintf("%d-limit-%d", tc.rows, tc.limit), func(t *testing.T) {
			api := newFakeNotion(t)
			rm := databaseChunk()
			rm["collection_view"] = map[string]any{databaseViewID: boxed(databaseView("table", nil))}
			api.page(notionrecordmap.AsMap(rm["block"]), rm)
			var calls atomic.Int32
			api.handlers["queryCollection"] = func(body map[string]any) any {
				calls.Add(1)
				reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
				n := min(int(notionrecordmap.AsMap(reducers["collection_group_results"])["limit"].(float64)), tc.rows)
				ids := make([]string, n)
				blocks := map[string]any{}
				for i := range n {
					ids[i] = fmt.Sprintf("row-%04d", i)
					if i < 1000 {
						blocks[ids[i]] = pageBlock(ids[i], "Row", nil)[1]
					}
				}
				return map[string]any{"recordMap": map[string]any{"block": blocks}, "result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": ids, "hasMore": n < tc.rows}}}}
			}
			api.handlers["syncRecordValuesMain"] = func(body map[string]any) any {
				blocks := map[string]any{}
				for _, entry := range notionrecordmap.AsSlice(body["requests"]) {
					pointer := notionrecordmap.AsMap(notionrecordmap.AsMap(entry)["pointer"])
					id := notionrecordmap.IDValue(pointer["id"])
					blocks[id] = pageBlock(id, "Row", nil)[1]
				}
				return map[string]any{"recordMap": map[string]any{"block": blocks}}
			}
			limits := RequestLimitsFromMap(map[string]any{"max_collection_rows": tc.limit}, DefaultLimitsFromEnv())
			snap, err := api.fetch(limits)
			if err != nil {
				t.Fatal(err)
			}
			count := len(snap.Page.RecordMap.Block) - 1
			if count != tc.want || snap.Truncated.Collections != tc.cut || (len(snap.Errors) > 0) != tc.cut {
				t.Errorf("rows %d cut %t errors %v", count, snap.Truncated.Collections, snap.Errors)
			}
			if tc.limit > 999 && calls.Load() != 2 {
				t.Errorf("got %d queries, want 2", calls.Load())
			}
		})
	}
}

func TestSnapshotReportsUnavailableViewOrRow(t *testing.T) {
	for _, kind := range []string{"view", "row"} {
		t.Run(kind, func(t *testing.T) {
			api := newFakeNotion(t)
			rm := databaseChunk()
			if kind == "row" {
				rm["collection_view"] = map[string]any{databaseViewID: boxed(databaseView("table", nil))}
				api.handlers["queryCollection"] = func(map[string]any) any {
					return map[string]any{"result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": []any{"row"}}}}}
				}
			}
			api.page(notionrecordmap.AsMap(rm["block"]), rm)
			snap, err := api.fetch(testLimits())
			if err != nil || !snap.Truncated.Collections || len(snap.Errors) == 0 {
				t.Errorf("missing %s not reported, err %v", kind, err)
			}
		})
	}
}

func TestRepairedQueryClearsOnlyRecoveredWarning(t *testing.T) {
	for _, fail := range []int{0, 1, 2, 3, 99} {
		t.Run(fmt.Sprintf("fail%d", fail), func(t *testing.T) {
			var calls atomic.Int32
			rm := databaseChunk()
			rm["collection_view"] = map[string]any{databaseViewID: boxed(databaseView("table", nil))}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/queryCollection" {
					if int(calls.Add(1)) <= fail {
						w.WriteHeader(500)
						fmt.Fprint(w, `{"message":"upstream https://file.notion.so/a.png?signature=temporary"}`)
						return
					}
					fmt.Fprint(w, `{"result":{"reducerResults":{"collection_group_results":{"blockIds":["row"],"hasMore":false}}},"recordMap":{"block":{"row":{"value":{"id":"row","type":"page"}}}}}`)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"recordMap": rm})
			}))
			defer srv.Close()
			snap, err := FetchSnapshot(t.Context(), FetchRequest{PageID: limitsPageID}, testLimits(), FetchOptions{Client: notionapi.New(notionapi.WithAPIBaseURL(srv.URL))})
			if err != nil {
				t.Fatal(err)
			}
			for _, warning := range snap.Errors {
				if strings.Contains(warning.Message, "temporary") {
					t.Error("upstream credential in snapshot error")
				}
			}
			complete := fail < 4
			if (snap.Page.RecordMap.Block["row"] != nil) != complete || snap.Truncated.Collections == complete || (len(snap.Errors) == 0) != complete {
				t.Errorf("calls=%d truncated=%t errors=%v", calls.Load(), snap.Truncated.Collections, snap.Errors)
			}
		})
	}
}

func TestFailedLargerPrefixKeepsRows(t *testing.T) {
	for _, status := range []int{500, 429} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			rm := databaseChunk()
			rm["collection_view"] = map[string]any{databaseViewID: boxed(databaseView("table", nil))}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/loadPageChunk":
					json.NewEncoder(w).Encode(map[string]any{"recordMap": rm})
				case "/queryCollection":
					var body map[string]any
					json.NewDecoder(r.Body).Decode(&body)
					reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
					if notionrecordmap.AsMap(reducers["collection_group_results"])["limit"] != 999.0 {
						w.WriteHeader(status)
						fmt.Fprint(w, `{"message":"larger prefix failed"}`)
						return
					}
					rows, ids := map[string]any{}, []string{}
					for i := range 999 {
						id := fmt.Sprintf("row-%04d", i)
						ids = append(ids, id)
						rows[id] = pageBlock(id, "Row", nil)[1]
					}
					json.NewEncoder(w).Encode(map[string]any{"recordMap": map[string]any{"block": rows}, "result": map[string]any{"reducerResults": map[string]any{"collection_group_results": map[string]any{"blockIds": ids, "hasMore": true}}}})
				default:
					fmt.Fprint(w, `{"recordMap":{}}`)
				}
			}))
			defer server.Close()
			limits := RequestLimitsFromMap(map[string]any{"max_collection_rows": 1500}, DefaultLimitsFromEnv())
			snap, err := FetchSnapshot(t.Context(), FetchRequest{PageID: limitsPageID}, limits, FetchOptions{Client: notionapi.New(notionapi.WithAPIBaseURL(server.URL))})
			if status == 429 {
				if e, ok := AsHTTPError(err); !ok || e.Code != ErrorCodeRateLimited {
					t.Fatalf("rate limit: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if n := len(snap.Page.RecordMap.Block) - 1; n != 999 || !snap.Truncated.Collections || len(snap.Errors) < 2 || !strings.Contains(snap.Errors[0].Message, "larger prefix failed") {
				t.Fatalf("rows %d, truncated %t, errors %v", n, snap.Truncated.Collections, snap.Errors)
			}
		})
	}
}
