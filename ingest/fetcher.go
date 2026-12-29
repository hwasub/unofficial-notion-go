package ingest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hwasub/unofficial-notion-go/internal/fetchbudget"
	"github.com/hwasub/unofficial-notion-go/internal/notionasset"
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
	// LinkChildDatabases skips queries and files of nested full-page databases.
	// Their titles and icons link to the mapped destination or public Notion page.
	LinkChildDatabases bool
	// AllowMissingMentions accepts unavailable inline mentions without
	// charging them to MaxMissingBlocks. Snapshot.MissingMentions counts them.
	AllowMissingMentions bool

	Client PageClient                                // Notion client to use; defaults to a new notionapi client
	Now    func() time.Time                          // clock used for timestamps and durations; defaults to time.Now
	Log    func(event string, fields map[string]any) // structured event sink; defaults to a no-op

	// UserTimeZone is the IANA time zone, such as "Asia/Seoul", that database
	// filters such as "today" and "this week" use. It defaults to the client's
	// zone, which is "America/New_York" unless notionapi.WithUserTimeZone set it.
	UserTimeZone string
}

// FetchSnapshot uses only the supplied limits. Use Fetch to apply request overrides.
// It fetches a single public Notion page identified by request,
// repairs incomplete collection queries, normalizes the record map, and
// discovers its assets, returning a Snapshot bounded by limits. Asset URL
// signing is best-effort and reported via Snapshot.Errors rather than failing
// the call, and so is a database view that cannot be loaded. Validation and
// upstream failures are returned as an *HTTPError. That includes running into a
// rate limit or the timeout while databases are loaded, so that callers retry
// instead of keeping an incomplete page.
func FetchSnapshot(ctx context.Context, request FetchRequest, limits RequestLimits, opts FetchOptions) (*Snapshot, error) {
	rootPageID := notionid.ParsePageID(request.PageID)
	if rootPageID == "" {
		rootPageID = notionid.ParsePageID(request.URL)
	}
	if rootPageID == "" {
		return nil, &HTTPError{StatusCode: 400, Code: ErrorCodeInvalidPageID, Message: "valid Notion page_id or URL is required; it must contain the 32-character ID of the page"}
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
	var warnings notionapi.PageWarnings
	recordMap, err := client.GetPage(pageCtx, rootPageID, notionapi.PageOptions{
		Warnings:                &warnings,
		Concurrency:             2,
		FetchMissingBlocks:      true,
		FetchCollections:        true,
		AllowMissingMentions:    opts.AllowMissingMentions,
		LinkChildDatabases:      opts.LinkChildDatabases,
		SignFileURLs:            false,
		ChunkLimit:              100,
		CollectionReducerLimit:  limits.collectionLimit(),
		ThrowOnCollectionErrors: false,
		MaxBlocks:               limits.MaxBlocks,
		MaxMissingBlocks:        limits.MaxMissingBlocks,
		UserTimeZone:            opts.UserTimeZone,
	})
	if err == nil {
		// Re-validate at the trust boundary: PageClient is an interface, so the
		// client's own MaxBlocks enforcement cannot be assumed. No post-repair
		// check is needed — repair guards every merge before performing it.
		if opts.LinkChildDatabases {
			notionrecordmap.LinkChildDatabases(recordMap, rootPageID, true)
		}
		err = rejectRecordMapBlockLimit(recordMap, limits.MaxBlocks)
	}
	var repairReport collectionRepairReport
	if err == nil {
		repairReport, err = repairCollectionQueries(pageCtx, client, recordMap, rootPageID, limits.MaxBlocks, limits.collectionLimit(), opts.UserTimeZone, log)
		if loader, ok := client.(referencedRecordLoader); ok && err == nil && len(repairReport.repaired) > 0 {
			err = loader.LoadReferencedRecords(pageCtx, recordMap, notionapi.PageOptions{LinkChildDatabases: opts.LinkChildDatabases, Warnings: &warnings, ReferenceRootID: rootPageID, ChunkLimit: 100, MaxBlocks: limits.MaxBlocks})
		}
		if err == nil {
			if opts.LinkChildDatabases {
				notionrecordmap.LinkChildDatabases(recordMap, rootPageID, true)
			}
			repairReport.observeReducerLimit(recordMap, rootPageID, limits.collectionLimit(), log)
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

	snapshotErrors := []SnapshotError{}
	for _, warning := range warnings.Collections {
		if failure, ok := errors.AsType[*notionrecordmap.QueryFailure](warning); ok && repairReport.recovered(recordMap, failure) {
			continue
		}
		if errors.Is(warning, notionrecordmap.ErrDatabasePrivate) {
			continue
		}
		repairReport.FailedViews++
		snapshotErrors = append(snapshotErrors, SnapshotError{PageID: rootPageID, Message: "collection record load failed: " + clientErrorText(warning)})
	}
	if repairReport.FailedViews == 0 && !repairReport.BudgetExhausted && incompleteView(recordMap, rootPageID) {
		repairReport.FailedViews++
		snapshotErrors = append(snapshotErrors, SnapshotError{PageID: rootPageID, Message: "Notion omitted database view or row records. Retry the fetch."})
	}
	for _, warning := range warnings.Optional {
		snapshotErrors = append(snapshotErrors, SnapshotError{PageID: rootPageID, Message: "optional record load failed: " + clientErrorText(warning)})
	}
	// Asset URL signing is best-effort: a failure here does not abort the
	// fetch. We log it and surface it as a SnapshotError so the renderer can
	// emit a warning, while still returning a usable snapshot.
	assetMap, ids := notionrecordmap.PageAssets(recordMap, rootPageID)
	notionrecordmap.DropHiddenRows(recordMap, ids)
	if err := client.AddSignedURLs(pageCtx, assetMap, ids); err != nil {
		log("notion_asset_signing_failed", map[string]any{
			"page_id": rootPageID,
			"error":   clientErrorText(err),
		})
		snapshotErrors = append(snapshotErrors, SnapshotError{
			PageID:  rootPageID,
			Message: "asset URL signing failed: " + clientErrorText(err),
		})
	}
	recordMap["signed_urls"] = assetMap["signed_urls"]
	deniedContent := 0
	blocks := notionrecordmap.AsMap(recordMap["block"])
	for _, id := range notionrecordmap.WalkPage(recordMap, rootPageID).Content {
		if notionrecordmap.AccessDenied(blocks[id]) {
			deniedContent++
		}
	}
	var missingContent, missingMentions []string
	if limits.MaxMissingBlocks > 0 || opts.AllowMissingMentions {
		missingContent, missingMentions = notionapi.MissingBlockIDs(recordMap, rootPageID)
	}
	if missing := len(missingContent) + len(missingMentions); missing > 0 {
		content, mentions := loggableIDs(missingContent), loggableIDs(missingMentions)
		log("notion_blocks_missing", map[string]any{
			"page_id":     rootPageID,
			"content":     content,
			"mentions":    mentions,
			"invalid_ids": missing - len(content) - len(mentions),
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
	dropParentViews(recordMap, rootPageID)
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
		DeniedContentBlocks:  deniedContent,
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

func clientErrorText(err error) string {
	return notionasset.StripURLQueries(err.Error())
}

func mapNotionError(cause error) *HTTPError {
	if cause == nil {
		return nil
	}
	if httpErr, ok := AsHTTPError(cause); ok {
		mapped := *httpErr
		mapped.Message = notionasset.StripURLQueries(mapped.Message)
		if mapped.StatusCode == 429 {
			mapped.Code = ErrorCodeRateLimited
		}
		return &mapped
	}
	mapped := &HTTPError{cause: cause, StatusCode: 500, Code: ErrorCodeInternal, Message: cause.Error()}
	var upstream *notionapi.HTTPError
	switch {
	case errors.Is(cause, context.Canceled):
		mapped.StatusCode, mapped.Code, mapped.Message = 499, ErrorCodeCanceled, context.Canceled.Error()
	case errors.Is(cause, context.DeadlineExceeded):
		mapped.StatusCode, mapped.Code, mapped.Message = 504, ErrorCodeFetchTimeout, "Notion page fetch timed out"
	case errors.As(cause, &upstream):
		mapped.Message, mapped.RetryAfterMS = upstream.Message, upstream.RetryAfterMS
		mapped.StatusCode, mapped.Code = http.StatusBadGateway, ErrorCodeUpstreamError
		switch upstream.Code {
		case notionapi.ErrorCodeMaxResponseBytesExceeded, notionapi.ErrorCodeMaxBlocksExceeded:
			mapped.StatusCode, mapped.Code = http.StatusRequestEntityTooLarge, upstream.Code
		case notionapi.ErrorCodeUnexpectedContentType, notionapi.ErrorCodeMalformedResponse, notionapi.ErrorCodeMissingBlocks:
			mapped.Code = upstream.Code
		case notionapi.ErrorCodeInvalidPageID:
			mapped.StatusCode, mapped.Code = http.StatusBadRequest, upstream.Code
		default:
			if upstream.StatusCode >= 400 && upstream.StatusCode < 500 {
				mapped.StatusCode = upstream.StatusCode
			}
			switch upstream.StatusCode {
			case 404:
				mapped.Code = ErrorCodePageNotFound
			case 429:
				mapped.Code = ErrorCodeRateLimited
			}
		}
	case notionapi.IsTransportError(cause):
		mapped.StatusCode, mapped.Code = http.StatusBadGateway, ErrorCodeUpstreamError
	case strings.Contains(strings.ToLower(cause.Error()), "notion page not found"):
		mapped.StatusCode, mapped.Code = http.StatusNotFound, ErrorCodePageNotFound
	}
	mapped.Message = notionasset.StripURLQueries(mapped.Message)
	return mapped
}

func recordMapBlockCount(recordMap map[string]any) int {
	return len(notionrecordmap.AsMap(recordMap["block"]))
}

func rejectRecordMapBlockLimit(recordMap map[string]any, maxBlocks int) error {
	if maxBlocks > 0 && recordMapBlockCount(recordMap) > maxBlocks {
		return NewHTTPError("max block limit exceeded", http.StatusRequestEntityTooLarge, ErrorCodeMaxBlocksExceeded)
	}
	return nil
}

func loggableIDs(ids []string) []string {
	var valid []string
	for _, id := range ids {
		if len(id) != 32 && len(id) != 36 {
			continue
		}
		if canonical := notionid.HyphenatePageID(id); canonical != "" && (len(id) == 32 || canonical == strings.ToLower(id)) {
			valid = append(valid, id)
		}
	}
	return valid
}
