package notionapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// The inputs and expected values in this file come from react-notion-x
// (MIT License, Copyright (c) 2026 Travis Fischer):
// packages/notion-client/src/notion-api.test.ts and
// packages/notion-client/src/retry.test.ts.

func referenceServer(t *testing.T, handler func(endpoint string, body map[string]any, r *http.Request) (int, any)) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		status, reply := handler(strings.TrimPrefix(r.URL.Path, "/"), body, r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)
	return New(WithAPIBaseURL(server.URL))
}

// The reference keys a page's cover by the page ID and by its source. This
// client also has a key for each role; a proxied source is signed as the file
// it stands for.
func TestReferenceAddSignedURLsSignsEveryPrivateAsset(t *testing.T) {
	const (
		imageID  = "11111111-1111-4111-8111-111111111111"
		pageID   = "22222222-2222-4222-8222-222222222222"
		proxyID  = "33333333-3333-4333-8333-333333333333"
		image    = "attachment:image-id:image.png"
		proxied  = "attachment:proxied-image-id:proxied-image.png"
		cover    = "attachment:cover-id:cover.jpg"
		icon     = "https://s3-us-west-2.amazonaws.com/secure.notion-static.com/icon-id/icon.png"
		file     = "https://prod-files-secure.s3.us-west-2.amazonaws.com/property-id/property.png"
		external = "https://github.githubassets.com/images/modules/open_graph/github-logo.png"
	)
	proxyURL := "https://app.notion.com/image/" + url.QueryEscape(proxied) + "?table=block&id=" + proxyID + "&cache=v2"
	var requested []string
	client := referenceServer(t, func(_ string, body map[string]any, _ *http.Request) (int, any) {
		signed := []string{}
		for _, item := range notionrecordmap.AsSlice(body["urls"]) {
			raw := notionrecordmap.StringValue(notionrecordmap.AsMap(item)["url"])
			requested = append(requested, raw)
			signed = append(signed, "signed:"+raw)
		}
		return http.StatusOK, map[string]any{"signedUrls": signed}
	})
	recordMap := map[string]any{"block": map[string]any{
		imageID: map[string]any{"role": "reader", "value": map[string]any{"id": imageID, "type": "image", "parent_table": "block",
			"properties": map[string]any{"source": []any{[]any{image}}}}},
		pageID: map[string]any{"role": "reader", "value": map[string]any{"id": pageID, "type": "page", "parent_table": "block",
			"format":     map[string]any{"page_cover": cover, "page_icon": icon, "bookmark_cover": external},
			"properties": map[string]any{"files": []any{[]any{"property file", []any{[]any{"a", file}}}}}}},
		proxyID: map[string]any{"role": "reader", "value": map[string]any{"id": proxyID, "type": "image", "parent_table": "block",
			"properties": map[string]any{"source": []any{[]any{proxyURL}}}}},
	}}
	if err := client.AddSignedURLs(context.Background(), recordMap, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{image, cover, icon, file, proxied}
	sort.Strings(want)
	sort.Strings(requested)
	if !reflect.DeepEqual(requested, want) {
		t.Errorf("signed %q, want %q", requested, want)
	}
	signed := notionrecordmap.AsMap(recordMap["signed_urls"])
	for key, source := range map[string]string{
		image: image, imageID: image, cover: cover, pageID: cover, icon: icon, file: file, proxied: proxied, proxyID: proxied,
	} {
		if got := notionrecordmap.StringValue(signed[key]); got != "signed:"+source {
			t.Errorf("signed_urls[%q] = %q, want %q", key, got, "signed:"+source)
		}
	}
	if _, ok := signed[external]; ok {
		t.Error("an external bookmark image was signed")
	}
}

func TestReferenceAddSignedURLsKeepsNullableResponseAlignment(t *testing.T) {
	const (
		firstID  = "11111111-1111-4111-8111-111111111111"
		secondID = "22222222-2222-4222-8222-222222222222"
		first    = "attachment:first-id:first.png"
		second   = "attachment:second-id:second.png"
		signed   = "https://file.notion.com/signed-second"
	)
	client := referenceServer(t, func(_ string, body map[string]any, _ *http.Request) (int, any) {
		reply := []any{}
		for _, item := range notionrecordmap.AsSlice(body["urls"]) {
			if notionrecordmap.StringValue(notionrecordmap.AsMap(item)["url"]) == second {
				reply = append(reply, signed)
			} else {
				reply = append(reply, nil)
			}
		}
		return http.StatusOK, map[string]any{"signedUrls": reply}
	})
	image := func(id string, source string) map[string]any {
		return map[string]any{"role": "reader", "value": map[string]any{"id": id, "type": "image", "parent_table": "block",
			"properties": map[string]any{"source": []any{[]any{source}}}}}
	}
	recordMap := map[string]any{"block": map[string]any{firstID: image(firstID, first), secondID: image(secondID, second)}}
	if err := client.AddSignedURLs(context.Background(), recordMap, nil); err != nil {
		t.Fatal(err)
	}
	urls := notionrecordmap.AsMap(recordMap["signed_urls"])
	for key, want := range map[string]string{first: "", firstID: "", second: signed, secondID: signed} {
		if got := notionrecordmap.StringValue(urls[key]); got != want {
			t.Errorf("signed_urls[%q] = %q, want %q", key, got, want)
		}
	}
}

// The reference returns a page without a child that Notion does not give. This
// client does so when MaxMissingBlocks allows it; the strict default is
// documented in the README. Both ask for the child once.
func TestReferenceGetPageStopsAskingForAnUnavailableChild(t *testing.T) {
	const (
		pageID  = "067dd719-a912-471e-a9a3-ac10710e7fdf"
		missing = "967dd719-a912-471e-a9a3-ac10710e7fdf"
	)
	asked := 0
	client := referenceServer(t, func(endpoint string, body map[string]any, _ *http.Request) (int, any) {
		block := map[string]any{pageID: map[string]any{"role": "reader", "value": map[string]any{"id": pageID, "type": "page", "content": []string{missing}}}}
		if endpoint != "loadPageChunk" {
			raw, _ := json.Marshal(body)
			if strings.Contains(string(raw), missing) {
				asked++
			}
			block = map[string]any{}
		}
		return http.StatusOK, map[string]any{"recordMap": map[string]any{"block": block}}
	})
	recordMap, err := client.GetPage(context.Background(), pageID, PageOptions{FetchMissingBlocks: true, MaxMissingBlocks: 1})
	if err != nil {
		t.Fatal(err)
	}
	blocks := notionrecordmap.AsMap(recordMap["block"])
	if blocks[pageID] == nil || blocks[missing] != nil {
		t.Errorf("blocks = %v", blocks)
	}
	if asked != 1 {
		t.Errorf("the missing child was requested %d times, want once", asked)
	}
}

// The reference merges the headers of a client, of a request and of ofetch.
// This client has no client-wide headers, so the test covers the two sources it
// has: its own headers and those of the call.
func TestReferenceFetchCombinesHeaders(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	client := New(WithAPIBaseURL(server.URL), WithActiveUser("test-user"))
	if _, err := client.Fetch(context.Background(), "loadPageChunk", map[string]any{}, map[string]string{"X-Order": "call", "X-Base": "true"}, nil); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"X-Order": "call", "X-Base": "true", "X-Notion-Active-User-Header": "test-user", "Content-Type": "application/json",
	} {
		if got.Get(key) != want {
			t.Errorf("%s = %q, want %q", key, got.Get(key), want)
		}
	}
}

// The reference returns undefined for a value without a delay; RetryAfterToMS
// returns 0 for it, as for a delay of 0.
func TestReferenceParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for value, want := range map[string]int{
		"5": 5000, "0.5": 500, "0": 0,
		now.Add(10 * time.Second).Format(http.TimeFormat):  10_000,
		now.Add(-10 * time.Second).Format(http.TimeFormat): 0,
		"": 0, "soon": 0,
	} {
		if got := RetryAfterToMS(value, now); got != want {
			t.Errorf("RetryAfterToMS(%q) = %d, want %d", value, got, want)
		}
	}
}

// The reference reads the delay of a 429 from the Retry-After header, or else
// from clientData.retryAfter in the body, and tolerates an HTML body. It waits
// itself; this client hands the delay to the caller in HTTPError.
func TestReferenceServerSuggestedDelay(t *testing.T) {
	for _, tc := range []struct {
		name, header, body string
		want               int
	}{
		{"header before body", "2", `{"clientData":{"retryAfter":99}}`, 2000},
		{"body hint", "", `{"clientData":{"retryAfter":7}}`, 7000},
		{"HTML from the edge", "", `<html>rate limited</html>`, 0},
		{"nothing suggested", "", `{}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.header != "" {
					w.Header().Set("Retry-After", tc.header)
				}
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			_, err := New(WithAPIBaseURL(server.URL)).Fetch(context.Background(), "loadPageChunk", nil, nil, nil)
			httpErr, ok := err.(*HTTPError)
			if !ok {
				t.Fatalf("error = %#v", err)
			}
			if httpErr.RetryAfterMS != tc.want {
				t.Errorf("RetryAfterMS = %d, want %d", httpErr.RetryAfterMS, tc.want)
			}
		})
	}
}

// Statuses the reference retries: 429, 500, 502, 503 and 504; not 400, 401,
// 403, 404, 409 and 425. This client repeats a read once after a server error
// and leaves a rate limit to the caller, so 429 is expected once here.
func TestReferenceRetriedStatusCodes(t *testing.T) {
	const pageID = "067dd719-a912-471e-a9a3-ac10710e7fdf"
	for status, want := range map[int]int{
		500: 2, 502: 2, 503: 2, 504: 2,
		429: 1, 400: 1, 401: 1, 403: 1, 404: 1, 409: 1, 425: 1,
	} {
		requests := 0
		client := referenceServer(t, func(string, map[string]any, *http.Request) (int, any) {
			requests++
			return status, map[string]any{}
		})
		if _, err := client.GetPageRaw(context.Background(), pageID, 100, 0); err == nil {
			t.Errorf("status %d: no error", status)
		}
		if requests != want {
			t.Errorf("status %d: %d requests, want %d", status, requests, want)
		}
	}
}
