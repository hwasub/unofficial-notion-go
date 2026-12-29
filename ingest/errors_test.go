package ingest

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/hwasub/unofficial-notion-go/notionapi"
)

func TestFetchErrorMatching(t *testing.T) {
	upstream := &notionapi.HTTPError{StatusCode: 429, Message: "retry later"}
	for _, tc := range []struct {
		cause  error
		code   string
		status int
	}{
		{context.Canceled, "canceled", 499}, {context.DeadlineExceeded, ErrorCodeFetchTimeout, 504},
		{&url.Error{Op: "Post", Err: io.EOF}, ErrorCodeUpstreamError, 502}, {io.ErrUnexpectedEOF, ErrorCodeUpstreamError, 502}, {upstream, ErrorCodeRateLimited, 429},
	} {
		_, err := FetchSnapshot(context.Background(), FetchRequest{PageID: limitsPageID}, testLimits(), FetchOptions{Client: &fakePageClient{getPageErr: tc.cause}})
		var e *HTTPError
		if !errors.As(err, &e) || e.StatusCode != tc.status || e.Code != tc.code || !errors.Is(err, tc.cause) {
			t.Errorf("cause %v mapped to %#v", tc.cause, e)
		}
		if tc.cause == upstream {
			var got *notionapi.HTTPError
			if !errors.As(err, &got) || got != upstream {
				t.Error("lost upstream error")
			}
		}
	}
	_, err := FetchSnapshot(context.Background(), FetchRequest{}, testLimits(), FetchOptions{})
	if e, ok := AsHTTPError(err); !ok || e.Code != "invalid_page_id" {
		t.Errorf("invalid link error %v", err)
	}
}

func TestPrivateMentionPolicy(t *testing.T) {
	for _, child := range []bool{false, true} {
		api := newFakeNotion(t)
		fields := map[string]any{"properties": map[string]any{"rel": mention("private")}}
		if child {
			fields["content"] = []any{"private"}
		}
		api.page(map[string]any{limitsPageID: boxedBlock(limitsPageID, "page", fields)}, nil)
		_, err := api.fetch(testLimits())
		if err == nil || !strings.Contains(err.Error(), "MaxMissingBlocks") {
			t.Errorf("strict error %v", err)
		}
		snap, err := FetchSnapshot(context.Background(), FetchRequest{PageID: limitsPageID}, testLimits(), FetchOptions{AllowMissingMentions: true, Client: notionapi.New(notionapi.WithAPIBaseURL(api.server.URL))})
		if child {
			if e, ok := AsHTTPError(err); !ok || e.Code != ErrorCodeMissingBlocks {
				t.Errorf("missing child accepted: %v", err)
			}
		} else if err != nil || snap.MissingMentions != 1 || snap.MissingContentBlocks != 0 || snap.MissingBlocks != 1 {
			t.Errorf("missing mention not counted: %v", err)
		}
	}
}
