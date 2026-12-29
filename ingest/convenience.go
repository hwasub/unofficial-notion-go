package ingest

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hwasub/unofficial-notion-go/notion"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

// Fetch applies the request's overrides to StandardLimits and fetches a page.
// Use FetchSnapshot with resolved limits to set your own hard ceilings.
func Fetch(ctx context.Context, request FetchRequest, opts FetchOptions) (*Snapshot, error) {
	return FetchSnapshot(ctx, request, RequestLimitsForRequest(request, StandardLimits()), opts)
}

type renderClient struct{ *notionapi.Client }

func (renderClient) AddSignedURLs(context.Context, map[string]any, []string) error { return nil }

// RenderURL fetches a public page with standard limits and returns its HTML
// fragment, including warnings. Its default client skips asset signing.
// A caller-supplied client still receives AddSignedURLs. For local media or
// custom page links, use Fetch and RenderSnapshot.
func RenderURL(ctx context.Context, url string, opts FetchOptions) (string, error) {
	if opts.Client == nil {
		opts.Client = renderClient{notionapi.New(notionapi.WithMaxResponseBytes(defaultMaxResponseBytes))}
	}
	fetched, err := Fetch(ctx, FetchRequest{URL: url}, opts)
	if err != nil {
		return "", err
	}
	snapshot, err := fetched.RenderSnapshot()
	if err != nil {
		return "", err
	}
	return notion.RenderPageContext(ctx, notion.InputForSnapshot(snapshot))
}

// RenderSnapshot makes an independent renderer snapshot, encoding only the
// normalized record map. Download assets before scrubbing it for storage.
func (s *Snapshot) RenderSnapshot() (*notion.Snapshot, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: nil ingest snapshot", notion.ErrInvalidSnapshot)
	}
	raw, err := json.Marshal(s.Page.RecordMap)
	if err != nil {
		return nil, fmt.Errorf("encode normalized record map: %w", err)
	}
	out := &notion.Snapshot{
		SchemaVersion: s.SchemaVersion, FetchedAt: s.FetchedAt, RootPageID: s.RootPageID, SourceURL: s.SourceURL,
		Limits: notion.SnapshotLimits(s.Limits), Truncated: notion.SnapshotFlags(s.Truncated),
		Page:          notion.PageSnapshot{PageID: s.Page.PageID, Title: s.Page.Title, AssetCount: s.Page.AssetCount, RecordMap: raw},
		MissingBlocks: s.MissingBlocks, MissingContentBlocks: s.MissingContentBlocks, MissingMentions: s.MissingMentions,
		DeniedContentBlocks: s.DeniedContentBlocks,
	}
	if s.Assets != nil {
		out.Assets = make([]notion.AssetSnapshot, len(s.Assets))
		for i, a := range s.Assets {
			out.Assets[i] = notion.AssetSnapshot(a)
		}
	}
	if s.Errors != nil {
		out.Errors = make([]notion.SnapshotError, len(s.Errors))
		for i, e := range s.Errors {
			out.Errors[i] = notion.SnapshotError(e)
		}
	}
	return out, nil
}
