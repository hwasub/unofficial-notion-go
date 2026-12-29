package ingest

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/fetchbudget"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

const limitsPageID = "11111111-1111-1111-1111-111111111111"

// fakeNotion is a Notion server on the loopback interface. Each endpoint
// answers with what its handler returns: a body as a string, or a value to
// encode. An endpoint without a handler answers with an empty record map.
type fakeNotion struct {
	server        *httptest.Server
	handlers      map[string]func(body map[string]any) any
	requests      atomic.Int64
	requestBytes  atomic.Int64
	responseBytes atomic.Int64
}

func newFakeNotion(t *testing.T) *fakeNotion {
	t.Helper()
	f := &fakeNotion{handlers: map[string]func(map[string]any) any{}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The first MiB of a request is decoded and the rest only counted.
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		rest, _ := io.Copy(io.Discard, r.Body)
		f.requests.Add(1)
		f.requestBytes.Add(int64(len(raw)) + rest)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		var answer any = map[string]any{"recordMap": map[string]any{}}
		if handler := f.handlers[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]; handler != nil {
			answer = handler(body)
		}
		out, isText := answer.(string)
		if !isText {
			encoded, _ := json.Marshal(answer)
			out = string(encoded)
		}
		f.responseBytes.Add(int64(len(out)))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(f.server.Close)
	return f
}

// page makes the server answer loadPageChunk with the given blocks and tables.
func (f *fakeNotion) page(blocks map[string]any, tables map[string]any) {
	recordMap := map[string]any{"block": blocks}
	for name, table := range tables {
		recordMap[name] = table
	}
	f.handlers["loadPageChunk"] = func(map[string]any) any { return map[string]any{"recordMap": recordMap} }
}

func (f *fakeNotion) fetch(limits RequestLimits) (*Snapshot, error) {
	client := notionapi.New(notionapi.WithAPIBaseURL(f.server.URL))
	return FetchSnapshot(context.Background(), FetchRequest{PageID: limitsPageID}, limits, FetchOptions{Client: client})
}

func boxedBlock(id string, blockType string, fields map[string]any) map[string]any {
	value := map[string]any{"id": id, "type": blockType}
	for key, field := range fields {
		value[key] = field
	}
	return map[string]any{"value": value}
}

func allocatedBytes(run func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	run()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// A response made of many small values takes fifty times its length once it
// is decoded. The budget of a page counts that memory, so such a response is
// refused before it is decoded.
func TestFetchSnapshotRefusesAResponseThatDecodesFarOverItsSize(t *testing.T) {
	// Arrays of 100,000 items are the longest that a response may hold.
	items := "[" + strings.TrimSuffix(strings.Repeat(`{"":0},`, 100000), ",") + "]"
	filler := "[" + strings.TrimSuffix(strings.Repeat(items+",", (defaultMaxResponseBytes-8192)/(len(items)+1)), ",") + "]"
	notion := newFakeNotion(t)
	notion.handlers["loadPageChunk"] = func(map[string]any) any {
		return `{"recordMap":{"block":{"` + limitsPageID + `":{"value":{"id":"` + limitsPageID + `","type":"page","format":{"filler":` + filler + `}}}}}}`
	}
	var snapshot *Snapshot
	var err error
	allocated := allocatedBytes(func() { snapshot, err = notion.fetch(RequestLimits{}) })
	if mapped, _ := AsHTTPError(err); snapshot != nil || mapped == nil || mapped.Code != ErrorCodeMaxResponseBytesExceeded {
		t.Fatalf("snapshot returned = %v, err = %v, want %s", snapshot != nil, err, ErrorCodeMaxResponseBytesExceeded)
	}
	if sent := uint64(notion.responseBytes.Load()); allocated > 16*sent {
		t.Errorf("a response of %d MiB made the fetch allocate %d MiB", sent>>20, allocated>>20)
	}
}

// A response over the size limit counts for what was read of it. A page with
// many views that each answer so would otherwise read without bound: a failed
// view does not end the fetch.
func TestFetchSnapshotChargesOversizedResponsesToThePageBudget(t *testing.T) {
	const maxResponse, views = 1 << 20, 300
	const databaseKey, collectionID = "55555555-5555-5555-5555-555555555555", "dddddddd-0000-0000-0000-000000000001"
	viewIDs, viewRecords := manyViews(views)
	notion := newFakeNotion(t)
	notion.page(map[string]any{
		limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"content": []any{databaseKey}}),
		databaseKey:  boxedBlock(databaseKey, "collection_view", map[string]any{"collection_id": collectionID, "view_ids": viewIDs}),
	}, map[string]any{
		"collection":      map[string]any{collectionID: map[string]any{"value": map[string]any{"id": collectionID}}},
		"collection_view": viewRecords,
	})
	oversized := strings.Repeat(" ", maxResponse+1)
	notion.handlers["queryCollection"] = func(map[string]any) any { return oversized }

	client := notionapi.New(notionapi.WithAPIBaseURL(notion.server.URL), notionapi.WithMaxResponseBytes(maxResponse))
	ctx := fetchbudget.With(context.Background(), maxResponse)
	_, err := FetchSnapshot(ctx, FetchRequest{PageID: limitsPageID}, RequestLimits{MaxResponseBytes: maxResponse}, FetchOptions{Client: client})
	if mapped, ok := AsHTTPError(err); !ok || mapped.Code != ErrorCodeMaxResponseBytesExceeded {
		t.Errorf("err = %v, want %s", err, ErrorCodeMaxResponseBytesExceeded)
	}
	const budget = 128 << 20 // of a page whose responses may have 1 MiB
	if sent := notion.responseBytes.Load(); sent > budget+3*maxResponse {
		t.Errorf("the fetch read %d MiB of responses with a budget of %d MiB", sent>>20, budget>>20)
	}
}

// manyViews returns the IDs and records of n table views.
func manyViews(n int) (ids []any, records map[string]any) {
	records = map[string]any{}
	for i := range n {
		id := fmt.Sprintf("eeeeeeee-0000-0000-0000-%012d", i)
		ids = append(ids, id)
		records[id] = map[string]any{"value": map[string]any{"id": id, "type": "table"}}
	}
	return ids, records
}

// Response headers are outside the budget of a page, so they are limited on
// their own, and an error does not repeat a content type of any length.
func TestFetchSnapshotKeepsAHugeContentTypeOutOfTheError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/"+strings.Repeat("x", 1<<20))
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	client := notionapi.New(notionapi.WithAPIBaseURL(server.URL))
	_, err := FetchSnapshot(context.Background(), FetchRequest{PageID: limitsPageID}, RequestLimits{}, FetchOptions{Client: client})
	if err == nil {
		t.Fatal("the fetch took a response that is not JSON")
	}
	if len(err.Error()) > 8<<10 {
		t.Errorf("the error message has %d bytes", len(err.Error()))
	}
}

// The "id" field of a record is sent with every file of the block that is
// signed. Text that is too long to be an ID must not get there.
func TestFetchSnapshotDoesNotSendALongBlockIDForEveryFile(t *testing.T) {
	const idLen, files = 256 << 10, 4000
	const childKey = "33333333-3333-3333-3333-333333333333"
	parts := make([]any, files)
	for i := range parts {
		parts[i] = []any{fmt.Sprintf("attachment:%x:f", i)}
	}
	notion := newFakeNotion(t)
	notion.page(map[string]any{
		limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"content": []any{childKey}}),
		childKey:     boxedBlock(strings.Repeat("i", idLen), "text", map[string]any{"properties": map[string]any{"title": parts}}),
	}, nil)
	var err error
	allocated := allocatedBytes(func() { _, err = notion.fetch(RequestLimits{}) })
	if err != nil {
		t.Fatal(err)
	}
	if received, sent := notion.requestBytes.Load(), notion.responseBytes.Load(); received > sent {
		t.Errorf("a page of %d KiB made the fetch send %d KiB of requests", sent>>10, received>>10)
	}
	if allocated > 64<<20 {
		t.Errorf("the fetch allocated %d MiB", allocated>>20)
	}
}

// The size limit applies to the body after the transport has decompressed it.
func TestFetchSnapshotLimitsACompressedResponseByItsDecodedSize(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Errorf("the client did not ask for gzip")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		zipped := gzip.NewWriter(w)
		megabyte := strings.Repeat(" ", 1<<20)
		for range 1024 {
			if _, err := io.WriteString(zipped, megabyte); err != nil {
				break
			}
		}
		_ = zipped.Close()
	}))
	defer server.Close()
	client := notionapi.New(notionapi.WithAPIBaseURL(server.URL))
	var err error
	allocated := allocatedBytes(func() {
		_, err = FetchSnapshot(context.Background(), FetchRequest{PageID: limitsPageID}, RequestLimits{}, FetchOptions{Client: client})
	})
	if mapped, ok := AsHTTPError(err); !ok || mapped.Code != ErrorCodeMaxResponseBytesExceeded {
		t.Errorf("err = %v, want %s", err, ErrorCodeMaxResponseBytesExceeded)
	}
	if allocated > 512<<20 {
		t.Errorf("a compressed response of 1 GiB made the fetch allocate %d MiB", allocated>>20)
	}
}

// A fetch that is cancelled while requests for blocks are in flight returns
// and leaves no goroutine behind.
func TestFetchSnapshotLeavesNoGoroutinesWhenCancelled(t *testing.T) {
	children := make([]any, 500)
	for i := range children {
		children[i] = fmt.Sprintf("66666666-6666-6666-6666-%012d", i)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	before := runtime.NumGoroutine()
	notion := newFakeNotion(t)
	notion.page(map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", map[string]any{"content": children})}, nil)
	notion.handlers["syncRecordValuesMain"] = func(map[string]any) any {
		cancel()
		<-release
		return `{"recordMap":{}}`
	}
	httpClient := notion.server.Client()
	client := notionapi.New(notionapi.WithAPIBaseURL(notion.server.URL), notionapi.WithHTTPClient(httpClient))
	_, err := FetchSnapshot(ctx, FetchRequest{PageID: limitsPageID}, RequestLimits{}, FetchOptions{Client: client})
	if err == nil {
		t.Error("the cancelled fetch returned a snapshot")
	}
	close(release)
	// Close the listener before counting workers. A canceled request can
	// still finish dialing after CloseClientConnections has returned.
	notion.server.Close()
	httpClient.CloseIdleConnections()
	// The goroutines of the connections end a moment after they are closed.
	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines before the fetch, %d after", before, after)
	}
}
