package notionapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func repeatJSON(open, item string, n int, close string) []byte {
	return []byte(open + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + close)
}

func TestFetchRefusesAResponseThatDecodesFarOverItsSize(t *testing.T) {
	// 3 MiB of tiny objects would take about 160 MiB once decoded.
	body := repeatJSON(`{"recordMap":{"block":{"x":[`, string(repeatJSON(`[`, `{"":0}`, 50000, `]`)), 8, `]}}}`)
	server := jsonServer(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) })
	defer server.Close()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := New(WithAPIBaseURL(server.URL), WithMaxResponseBytes(4<<20)).Fetch(context.Background(), "loadPageChunk", map[string]any{}, nil, nil)
	runtime.ReadMemStats(&after)
	var limit *HTTPError
	if !errors.As(err, &limit) || limit.Code != ErrorCodeMaxResponseBytesExceeded {
		t.Fatalf("err = %v, want %s", err, ErrorCodeMaxResponseBytesExceeded)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 32<<20 {
		t.Fatalf("allocated %d MiB for a response that was refused", grown>>20)
	}
}

func TestFetchDoesNotDecodeALargeErrorBody(t *testing.T) {
	body := repeatJSON(`{"message":"busy","x":[`, string(repeatJSON(`[`, `{"":0}`, 50000, `]`)), 8, `]}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", strings.Repeat("x", 32<<10))
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(body)
	}))
	defer server.Close()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := New(WithAPIBaseURL(server.URL), WithMaxResponseBytes(4<<20)).Fetch(context.Background(), "loadPageChunk", map[string]any{}, nil, nil)
	runtime.ReadMemStats(&after)
	var upstream *HTTPError
	if !errors.As(err, &upstream) || upstream.StatusCode != http.StatusBadRequest || len(upstream.Message) > maxErrorMessageBytes+32 {
		t.Fatalf("err = %.200v", err)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 32<<20 {
		t.Fatalf("allocated %d MiB for an error body", grown>>20)
	}
}

func TestFetchKeepsTheContentTypeOutOfTheErrorMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/"+strings.Repeat("x", 32<<10))
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	_, err := New(WithAPIBaseURL(server.URL)).Fetch(context.Background(), "loadPageChunk", map[string]any{}, nil, nil)
	var upstream *HTTPError
	if !errors.As(err, &upstream) || upstream.Code != ErrorCodeUnexpectedContentType || len(upstream.Message) > maxErrorMessageBytes+32 {
		t.Fatalf("err = %.200v", err)
	}
}

func TestNewSharesOneDefaultHTTPClient(t *testing.T) {
	first, second := New(), New()
	if first.httpClient != second.httpClient {
		t.Fatal("every Client has an HTTP client of its own, so none reuses connections")
	}
	replaced := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("unused") })
	if transport, _ := newDefaultHTTPClient(replaced).Transport.(*http.Transport); transport == nil || transport.Proxy != nil {
		t.Fatal("no transport of its own when the application replaced http.DefaultTransport")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
