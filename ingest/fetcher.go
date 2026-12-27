package ingest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/fetchbudget"
	"github.com/hwasub/unofficial-notion-go/internal/notionid"
	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

// PageClient is the subset of a Notion client that FetchSnapshot depends on. It
// fetches a page's record map, signs asset URLs, and queries collection data
// used to repair incomplete collection views. notionapi.Client satisfies it,
// and FetchSnapshot constructs a default one when none is supplied.
type PageClient interface {
	// GetPage fetches the record map for the page identified by pageID.
	GetPage(ctx context.Context, pageID string, opts notionapi.PageOptions) (map[string]any, error)
	// AddSignedURLs populates signed URLs for the given content block IDs in
	// the record map. It is best-effort and may fail without aborting a fetch.
	AddSignedURLs(ctx context.Context, recordMap map[string]any, contentBlockIDs []string) error
	// GetCollectionData queries a collection view, used to repair collection
	// query results that are missing or incomplete in the page record map.
	GetCollectionData(ctx context.Context, collectionID string, collectionViewID string, collectionView any, opts notionapi.CollectionOptions) (map[string]any, error)
}

// referencedRecordLoader is implemented by clients that can load the records
// that rows added by collection repair refer to, such as their users and
// page-content card covers. notionapi.Client implements it.
type referencedRecordLoader interface {
	LoadReferencedRecords(ctx context.Context, recordMap map[string]any, opts notionapi.PageOptions) error
}

// FetchOptions configures a FetchSnapshot call. All fields are optional: a nil
// Client causes a default notionapi client to be constructed, a nil Now uses
// time.Now, and a nil Log discards events.
type FetchOptions struct {
	Client PageClient                                // Notion client to use; defaults to a new notionapi client
	Now    func() time.Time                          // clock used for timestamps and durations; defaults to time.Now
	Log    func(event string, fields map[string]any) // structured event sink; defaults to a no-op

	// UserTimeZone is the IANA time zone, such as "Asia/Seoul", that database
	// filters such as "today" and "this week" use. It defaults to the client's
	// zone, which is "America/New_York" unless notionapi.WithUserTimeZone set it.
	UserTimeZone string
}

// FetchSnapshot fetches a single public Notion page identified by request,
// repairs incomplete collection queries, normalizes the record map, and
// discovers its assets, returning a Snapshot bounded by limits. Asset URL
// signing is best-effort and reported via Snapshot.Errors rather than failing
// the call, and so is a database view that cannot be loaded. Validation and
// upstream failures are returned as an *HTTPError. That includes running into a
// rate limit or the timeout while databases are loaded, so that callers retry
// instead of keeping an incomplete page.
func FetchSnapshot(ctx context.Context, request FetchRequest, limits RequestLimits, opts FetchOptions) (*Snapshot, error) {
	rootPageID := notionid.ParsePageID(notionrecordmap.FirstNonEmpty(request.PageID, request.URL))
	if rootPageID == "" {
		return nil, &HTTPError{StatusCode: 400, Message: "valid Notion page_id or URL is required; it must contain the 32-character ID of the page"}
	}
	limits = normalizeRequestLimits(limits)
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	client := opts.Client
	if client == nil {
		// WithMaxResponseBytes treats a non-positive value as "use the default".
		client = notionapi.New(notionapi.WithMaxResponseBytes(int64(limits.MaxResponseBytes)))
	}
	log := opts.Log
	if log == nil {
		log = func(string, map[string]any) {}
	}

	startedAt := now()
	fetchedAt := now().UTC().Format(time.RFC3339Nano)
	log("notion_snapshot_started", map[string]any{
		"root_page_id": rootPageID,
		"max_assets":   limits.MaxAssets,
		"max_blocks":   limits.MaxBlocks,
		"timeout_ms":   limits.TimeoutMS,
	})

	pageCtx, cancel := context.WithTimeout(ctx, time.Duration(limits.TimeoutMS)*time.Millisecond)
	defer cancel()
	pageCtx = fetchbudget.With(pageCtx, int64(limits.MaxResponseBytes))

	pageStartedAt := now()
	log("notion_page_fetch_started", map[string]any{"page_id": rootPageID, "depth": 0})
	recordMap, err := client.GetPage(pageCtx, rootPageID, notionapi.PageOptions{
		Concurrency:             2,
		FetchMissingBlocks:      true,
		FetchCollections:        true,
		FetchRelationPages:      false,
		SignFileURLs:            false,
		ChunkLimit:              100,
		CollectionReducerLimit:  collectionReducerLimit,
		ThrowOnCollectionErrors: false,
		MaxBlocks:               limits.MaxBlocks,
		MaxMissingBlocks:        limits.MaxMissingBlocks,
		UserTimeZone:            opts.UserTimeZone,
	})
	if err == nil {
		// Re-validate at the trust boundary: PageClient is an interface, so the
		// client's own MaxBlocks enforcement cannot be assumed. No post-repair
		// check is needed — repair guards every merge before performing it.
		err = rejectRecordMapBlockLimit(recordMap, limits.MaxBlocks)
	}
	var repairReport collectionRepairReport
	if err == nil {
		repairReport, err = repairCollectionQueries(pageCtx, client, recordMap, rootPageID, limits.MaxBlocks, opts.UserTimeZone, log)
		if loader, ok := client.(referencedRecordLoader); ok && err == nil && repairReport.RepairedViews > 0 {
			err = loader.LoadReferencedRecords(pageCtx, recordMap, notionapi.PageOptions{ChunkLimit: 100, MaxBlocks: limits.MaxBlocks})
		}
		if err == nil {
			repairReport.observeReducerLimit(recordMap, rootPageID, collectionReducerLimit, log)
		}
	}
	if err != nil {
		mapped := mapNotionError(err)
		log("notion_page_fetch_failed", map[string]any{
			"page_id":        rootPageID,
			"depth":          0,
			"status_code":    mapped.StatusCode,
			"error":          mapped.Code,
			"message":        mapped.Message,
			"retry_after_ms": mapped.RetryAfterMS,
		})
		return nil, mapped
	}

	// Asset URL signing is best-effort: a failure here does not abort the
	// fetch. We log it and surface it as a SnapshotError so the renderer can
	// emit a warning, while still returning a usable snapshot.
	snapshotErrors := []SnapshotError{}
	if err := client.AddSignedURLs(pageCtx, recordMap, recordMapBlockIDs(recordMap)); err != nil {
		log("notion_asset_signing_failed", map[string]any{
			"page_id": rootPageID,
			"error":   err.Error(),
		})
		snapshotErrors = append(snapshotErrors, SnapshotError{
			PageID:  rootPageID,
			Message: "asset URL signing failed: " + err.Error(),
		})
	}
	var missingContent, missingMentions []string
	if limits.MaxMissingBlocks > 0 {
		missingContent, missingMentions = notionapi.MissingBlockIDs(recordMap, rootPageID)
	}
	if missing := len(missingContent) + len(missingMentions); missing > 0 {
		log("notion_blocks_missing", map[string]any{
			"page_id":  rootPageID,
			"content":  missingContent,
			"mentions": missingMentions,
		})
	}
	if len(missingContent) > 0 {
		snapshotErrors = append(snapshotErrors, SnapshotError{
			PageID:  rootPageID,
			Message: fmt.Sprintf("notion omitted %d content block(s)", len(missingContent)),
		})
	}
	// Surface collection-repair diagnostics so a caller inspecting the Snapshot
	// (not just the logger, which defaults to a no-op) can detect missing rows.
	snapshotErrors = append(snapshotErrors, repairReport.Errors...)

	blockCount := recordMapBlockCount(recordMap)
	normalized := NormalizeRecordMap(recordMap)
	rootBlock := normalized.Block[rootPageID]
	if rootBlock == nil {
		rootBlock = normalized.Block[notionid.CompactID(rootPageID)]
	}

	pageAssets, assetCount := collectAssets(normalized, rootPageID)
	assets, truncatedAssets := capAssets(pageAssets, limits.MaxAssets)
	truncatedAssets = truncatedAssets || assetCount > len(pageAssets)
	page := PageSnapshot{
		PageID:     rootPageID,
		Title:      pageTitle(normalized, rootBlock),
		RecordMap:  normalized,
		AssetCount: assetCount,
	}

	log("notion_page_fetch_completed", map[string]any{
		"page_id":      rootPageID,
		"depth":        0,
		"blocks":       blockCount,
		"assets":       assetCount,
		"total_assets": len(assets),
		"total_blocks": blockCount,
		"duration_ms":  int(now().Sub(pageStartedAt) / time.Millisecond),
	})

	truncatedBlocks := false
	truncatedCollections := repairReport.BudgetExhausted || repairReport.PassesExhausted || repairReport.LimitReached || repairReport.FailedViews > 0
	log("notion_snapshot_completed", map[string]any{
		"root_page_id":          rootPageID,
		"assets":                len(assets),
		"errors":                len(snapshotErrors),
		"total_blocks":          blockCount,
		"truncated_assets":      truncatedAssets,
		"truncated_blocks":      truncatedBlocks,
		"truncated_collections": truncatedCollections,
		"duration_ms":           int(now().Sub(startedAt) / time.Millisecond),
	})

	return &Snapshot{
		SchemaVersion: SnapshotSchemaVersion,
		FetchedAt:     fetchedAt,
		RootPageID:    rootPageID,
		SourceURL:     request.URL,
		Limits: SnapshotLimits{
			MaxAssets: limits.MaxAssets,
			MaxBlocks: limits.MaxBlocks,
		},
		Page:   page,
		Assets: assets,
		Errors: snapshotErrors,
		Truncated: SnapshotFlags{
			Assets:      truncatedAssets,
			Blocks:      truncatedBlocks,
			Collections: truncatedCollections,
		},
		MissingBlocks:        len(missingContent) + len(missingMentions),
		MissingContentBlocks: len(missingContent),
		MissingMentions:      len(missingMentions),
	}, nil
}

// capAssets keeps at most limit assets, in their order, and reports whether a
// file was left out. The first reference to every file goes before further
// references, which can be served from the same copy: an icon that hundreds of
// database rows share must not take the places of the other files.
func capAssets(assets []AssetSnapshot, limit int) ([]AssetSnapshot, bool) {
	if len(assets) <= limit {
		return assets, false
	}
	files := map[string]bool{}
	repeated := make([]bool, len(assets))
	for i, asset := range assets {
		file := notionrecordmap.FirstNonEmpty(asset.Source, asset.SignedURL)
		repeated[i] = files[file]
		files[file] = true
	}
	kept := make([]AssetSnapshot, 0, limit)
	repeats := max(limit-len(files), 0)
	for i, asset := range assets {
		if len(kept) == limit {
			break
		}
		if repeated[i] {
			if repeats == 0 {
				continue
			}
			repeats--
		}
		kept = append(kept, asset)
	}
	return kept, len(files) > limit
}

func mapNotionError(cause error) *HTTPError {
	if cause == nil {
		return nil
	}
	if errors.Is(cause, context.DeadlineExceeded) {
		return NewHTTPError("Notion page fetch timed out", 504, ErrorCodeFetchTimeout)
	}
	if httpErr, ok := AsHTTPError(cause); ok {
		if httpErr.StatusCode == 429 {
			httpErr.Code = ErrorCodeRateLimited
		}
		return httpErr
	}
	var upstream *notionapi.HTTPError
	if errors.As(cause, &upstream) {
		switch upstream.Code {
		case notionapi.ErrorCodeMaxResponseBytesExceeded, notionapi.ErrorCodeMaxBlocksExceeded:
			return &HTTPError{
				StatusCode:   http.StatusRequestEntityTooLarge,
				Code:         upstream.Code,
				Message:      upstream.Message,
				RetryAfterMS: upstream.RetryAfterMS,
			}
		case notionapi.ErrorCodeUnexpectedContentType, notionapi.ErrorCodeMalformedResponse, notionapi.ErrorCodeMissingBlocks:
			return &HTTPError{
				StatusCode:   http.StatusBadGateway,
				Code:         upstream.Code,
				Message:      upstream.Message,
				RetryAfterMS: upstream.RetryAfterMS,
			}
		}
		switch upstream.StatusCode {
		case 401, 403:
			return &HTTPError{StatusCode: upstream.StatusCode, Code: ErrorCodeUpstreamError, Message: upstream.Message, RetryAfterMS: upstream.RetryAfterMS}
		case 404:
			return &HTTPError{StatusCode: 404, Code: ErrorCodePageNotFound, Message: upstream.Message, RetryAfterMS: upstream.RetryAfterMS}
		case 429:
			return &HTTPError{StatusCode: 429, Code: ErrorCodeRateLimited, Message: upstream.Message, RetryAfterMS: upstream.RetryAfterMS}
		default:
			if upstream.StatusCode >= 500 {
				return &HTTPError{StatusCode: 502, Code: ErrorCodeUpstreamError, Message: upstream.Message, RetryAfterMS: upstream.RetryAfterMS}
			}
			if upstream.StatusCode >= 400 {
				// Preserve the upstream 4xx (400/405/409/422, ...) rather than
				// masking a client-side problem as an internal 500.
				return &HTTPError{StatusCode: upstream.StatusCode, Code: ErrorCodeUpstreamError, Message: upstream.Message, RetryAfterMS: upstream.RetryAfterMS}
			}
		}
	}
	if strings.Contains(strings.ToLower(cause.Error()), "notion page not found") {
		return NewHTTPError(cause.Error(), 404, ErrorCodePageNotFound)
	}
	return &HTTPError{StatusCode: 500, Code: ErrorCodeInternal, Message: cause.Error()}
}

func recordMapBlockCount(recordMap map[string]any) int {
	return len(notionrecordmap.AsMap(recordMap["block"]))
}

func recordMapBlockIDs(recordMap map[string]any) []string {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	ids := make([]string, 0, len(blocks))
	for id := range blocks {
		ids = append(ids, id)
	}
	return ids
}

func rejectRecordMapBlockLimit(recordMap map[string]any, maxBlocks int) error {
	if maxBlocks > 0 && recordMapBlockCount(recordMap) > maxBlocks {
		return NewHTTPError("max block limit exceeded", http.StatusRequestEntityTooLarge, ErrorCodeMaxBlocksExceeded)
	}
	return nil
}
