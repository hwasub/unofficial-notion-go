package notionapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func jsonServer(handler http.HandlerFunc) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
}

func TestReadRequestsAreRetriedOnceAfterAServerError(t *testing.T) {
	for name, tc := range map[string]struct {
		status     int
		retryAfter string
		failures   int32
		wantCalls  int32
		wantErr    bool
	}{
		"passing failure":    {status: 502, failures: 1, wantCalls: 2},
		"lasting failure":    {status: 503, failures: 9, wantCalls: 2, wantErr: true},
		"long retry delay":   {status: 503, retryAfter: "60", failures: 1, wantCalls: 1, wantErr: true},
		"rate limit":         {status: 429, failures: 1, wantCalls: 1, wantErr: true},
		"rejected by Notion": {status: 400, failures: 1, wantCalls: 1, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := jsonServer(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) <= tc.failures {
					w.Header().Set("Retry-After", tc.retryAfter)
					w.WriteHeader(tc.status)
					return
				}
				_, _ = w.Write([]byte(`{}`))
			})
			defer server.Close()
			client := New(WithAPIBaseURL(server.URL))
			client.retryDelay = time.Millisecond
			_, err := client.GetBlocks(context.Background(), []string{"a"})
			if (err != nil) != tc.wantErr || calls.Load() != tc.wantCalls {
				t.Fatalf("calls = %d, err = %v", calls.Load(), err)
			}
		})
	}
}

func TestFetchIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := jsonServer(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	defer server.Close()
	if _, err := New(WithAPIBaseURL(server.URL)).Fetch(context.Background(), "saveTransactions", nil, nil, nil); err == nil || calls.Load() != 1 {
		t.Fatalf("calls = %d, err = %v", calls.Load(), err)
	}
}

func signingRecordMap(files int) map[string]any {
	blocks := map[string]any{}
	for i := range files {
		id := fmt.Sprintf("%032x", i+1)
		blocks[id] = map[string]any{"value": map[string]any{"id": id, "type": "file", "properties": map[string]any{
			"source": []any{[]any{"attachment:" + id + ":a.pdf"}},
		}}}
	}
	return map[string]any{"block": blocks}
}

func TestAddSignedURLsKeepsTheBatchesThatSucceeded(t *testing.T) {
	for name, status := range map[string]int{"server error": http.StatusInternalServerError, "rate limit": http.StatusTooManyRequests} {
		t.Run(name, func(t *testing.T) {
			var largest atomic.Int32
			server := jsonServer(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					URLs []SignedURLRequest `json:"urls"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				for size := int32(len(body.URLs)); ; {
					if seen := largest.Load(); size <= seen || largest.CompareAndSwap(seen, size) {
						break
					}
				}
				if strings.HasPrefix(body.URLs[0].PermissionRecord.ID, strings.Repeat("0", 31)+"1") {
					w.WriteHeader(status)
					return
				}
				signed := make([]string, len(body.URLs))
				for i, file := range body.URLs {
					signed[i] = "https://file.notion.so/" + file.PermissionRecord.ID
				}
				_ = json.NewEncoder(w).Encode(SignedURLResponse{SignedURLs: signed})
			})
			defer server.Close()
			client := New(WithAPIBaseURL(server.URL))
			client.retryDelay = time.Millisecond
			recordMap := signingRecordMap(1000)
			err := client.AddSignedURLs(context.Background(), recordMap, nil)
			var upstream *HTTPError
			if !errors.As(err, &upstream) || upstream.StatusCode != status {
				t.Fatalf("err = %v", err)
			}
			signed := recordMap["signed_urls"].(map[string]any)
			// Every file is stored under its block ID and its source.
			want := 2 * 750
			if status == http.StatusTooManyRequests {
				want = 2 * 500 // the last batch is not requested
			}
			if len(signed) != want || largest.Load() != signedURLBatchSize {
				t.Fatalf("signed %d keys, want %d; largest batch %d", len(signed), want, largest.Load())
			}
		})
	}
}

func TestGetPageStopsAtItsDataBudget(t *testing.T) {
	const rootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const viewCount = 400
	views, viewIDs := map[string]any{}, []string{}
	for i := range viewCount {
		id := fmt.Sprintf("bbbbbbbb-bbbb-bbbb-bbbb-%012x", i)
		viewIDs = append(viewIDs, id)
		views[id] = map[string]any{"value": map[string]any{"id": id, "type": "table"}}
	}
	page, err := json.Marshal(map[string]any{"recordMap": map[string]any{
		"block": map[string]any{rootID: map[string]any{"value": map[string]any{
			"id": rootID, "type": "collection_view_page", "collection_id": "cccccccc-cccc-cccc-cccc-cccccccccccc", "view_ids": viewIDs,
		}}},
		"collection":      map[string]any{"cccccccc-cccc-cccc-cccc-cccccccccccc": map[string]any{"value": map[string]any{"id": "cccccccc-cccc-cccc-cccc-cccccccccccc"}}},
		"collection_view": views,
	}})
	if err != nil {
		t.Fatal(err)
	}
	answer := []byte(`{"result":{"reducerResults":{}},"padding":"` + strings.Repeat("x", 1<<20) + `"}`)
	var queries atomic.Int32
	server := jsonServer(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/loadPageChunk" {
			_, _ = w.Write(page)
			return
		}
		queries.Add(1)
		_, _ = w.Write(answer)
	})
	defer server.Close()
	_, err = New(WithAPIBaseURL(server.URL), WithMaxResponseBytes(2<<20)).GetPage(context.Background(), rootID, PageOptions{FetchCollections: true, UserTimeZone: "Asia/Seoul"})
	var limit *HTTPError
	if !errors.As(err, &limit) || limit.Code != ErrorCodeMaxResponseBytesExceeded {
		t.Fatalf("err = %v", err)
	}
	if got := queries.Load(); got > 140 {
		t.Fatalf("sent %d of %d queries, want to stop at about 128 MiB", got, viewCount)
	}
}

func TestGetPageQueriesCollectionsInTheReadersTimeZone(t *testing.T) {
	const rootID, viewID, collectionID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "cccccccc-cccc-cccc-cccc-cccccccccccc"
	for zone, want := range map[string]string{"": "America/New_York", "Asia/Seoul": "Asia/Seoul"} {
		var got atomic.Value
		server := jsonServer(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/queryCollection" {
				var body struct {
					Loader struct {
						UserTimeZone string `json:"userTimeZone"`
					} `json:"loader"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				got.Store(body.Loader.UserTimeZone)
				_, _ = w.Write([]byte(`{}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"recordMap": map[string]any{
				"block":           map[string]any{rootID: map[string]any{"value": map[string]any{"id": rootID, "type": "collection_view_page", "collection_id": collectionID, "view_ids": []string{viewID}}}},
				"collection":      map[string]any{collectionID: map[string]any{"value": map[string]any{"id": collectionID}}},
				"collection_view": map[string]any{viewID: map[string]any{"value": map[string]any{"id": viewID, "type": "table"}}},
			}})
		})
		_, err := New(WithAPIBaseURL(server.URL)).GetPage(context.Background(), rootID, PageOptions{FetchCollections: true, UserTimeZone: zone})
		server.Close()
		if err != nil || got.Load() != want {
			t.Errorf("zone %q: queried in %v, want %q (err %v)", zone, got.Load(), want, err)
		}
	}
}

func TestRetryAfterToMSIsBounded(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for value, want := range map[string]int{
		"1.5": 1500, "Inf": maxRetryAfterMS, "NaN": 0, "1e300": maxRetryAfterMS, "-1": 0,
		"Fri, 01 Jan 2100 00:00:00 GMT": maxRetryAfterMS,
	} {
		if got := RetryAfterToMS(value, now); got != want {
			t.Errorf("RetryAfterToMS(%q) = %d, want %d", value, got, want)
		}
	}
}

func TestTransientReadFailures(t *testing.T) {
	for _, kind := range []string{"short hint", "body hint", "dropped body", "timeout", "past deadline"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			server := jsonServer(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					switch kind {
					case "short hint":
						w.Header().Set("Retry-After", "0.001")
						w.WriteHeader(429)
					case "body hint":
						w.WriteHeader(429)
						fmt.Fprint(w, `{"clientData":{"retryAfter":0.001}}`)
					case "dropped body":
						w.Header().Set("Content-Length", "8")
						fmt.Fprint(w, "{")
					case "timeout":
						w.WriteHeader(408)
					case "past deadline":
						w.Header().Set("Retry-After", "3")
						w.WriteHeader(429)
					}
					return
				}
				fmt.Fprint(w, "{}")
			})
			defer server.Close()
			client := New(WithAPIBaseURL(server.URL))
			client.retryDelay = time.Millisecond
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, err := client.GetBlocks(ctx, []string{"id"})
			if kind == "past deadline" {
				var upstream *HTTPError
				if !errors.As(err, &upstream) || upstream.StatusCode != 429 || calls.Load() != 1 {
					t.Errorf("got %v after %d calls", err, calls.Load())
				}
			} else if err != nil || calls.Load() != 2 {
				t.Errorf("got %v after %d calls", err, calls.Load())
			}
		})
	}
}

func TestGetPageParsesLastPathID(t *testing.T) {
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	c := referenceServer(t, func(_ string, body map[string]any, _ *http.Request) (int, any) {
		if body["pageId"] != id {
			t.Error("wrong page ID")
		}
		return 200, map[string]any{"recordMap": map[string]any{"block": map[string]any{id: boxed(map[string]any{"id": id, "type": "page"})}}}
	})
	for _, input := range []string{strings.ToUpper(id), "https://example.com/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/Page-" + id} {
		if _, err := c.GetPage(context.Background(), input, PageOptions{}); err != nil {
			t.Error(err)
		}
	}
}
