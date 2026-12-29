package ingest

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/fetchbudget"
	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
	"github.com/hwasub/unofficial-notion-go/notionapi"
)

// Bounds on collection repair work per page. Repair is already double-bounded
// by the request timeout (the ctx deadline) and MaxBlocks (checked before every
// merge); these constants additionally cap the upstream call fan-out and the
// fixpoint iteration count for pathologically self-referencing pages.
const (
	maxCollectionRepairPasses = 8
	maxCollectionRepairCalls  = 100
	collectionReducerLimit    = 999
)

// collectionRepairReport records why collection-query repair may have left the
// record map incomplete, so FetchSnapshot can surface it on the Snapshot rather
// than relying on the (default no-op) logger. A zero value means repair
// completed cleanly.
type collectionRepairReport struct {
	repaired        map[[2]string]bool
	FailedViews     int
	BudgetExhausted bool
	PassesExhausted bool
	LimitReached    bool
	Errors          []SnapshotError
}

func (r *collectionRepairReport) recovered(rm map[string]any, failure *notionrecordmap.QueryFailure) bool {
	cid, vid := failure.CollectionID, failure.ViewID
	if !r.repaired[[2]string{cid, vid}] {
		return false
	}
	views := notionrecordmap.AsMap(rm["collection_view"])
	view := notionrecordmap.GetBlockValue(views[notionrecordmap.RecordKey(views, vid)])
	queries := notionrecordmap.AsMap(notionrecordmap.AsMap(rm["collection_query"])[cid])
	return view != nil && collectionAnswerComplete(queries[vid], view, rm)
}

func (r *collectionRepairReport) observeReducerLimit(recordMap map[string]any, pageID string, limit int, log func(string, map[string]any)) {
	views := collectionQueryViewsAtLimit(recordMap, limit)
	if views == 0 {
		return
	}
	r.LimitReached = true
	r.Errors = append(r.Errors, SnapshotError{
		PageID:  pageID,
		Message: fmt.Sprintf("collection query reached the reducer row limit (%d); additional database rows may be missing", limit),
	})
	log("notion_collection_reducer_limit_reached", map[string]any{
		"page_id": pageID,
		"limit":   limit,
		"views":   views,
	})
}

func collectionQueryViewsAtLimit(recordMap map[string]any, limit int) int {
	if limit <= 0 {
		return 0
	}
	count := 0
	collections := notionrecordmap.AsMap(recordMap["collection_query"])
	for _, rawViews := range collections {
		views := notionrecordmap.AsMap(rawViews)
		for _, rawQuery := range views {
			query := notionrecordmap.AsMap(rawQuery)
			if collectionQueryAtLimit(query, limit) {
				count++
			}
		}
	}
	return count
}

func collectionQueryAtLimit(query map[string]any, limit int) bool {
	if notionrecordmap.HasMoreRows(query) || atRowLimit(query, limit) {
		return true
	}
	for key, rawResult := range query {
		if key != "collection_group_results" && !strings.HasPrefix(key, "results:") {
			continue
		}
		result := notionrecordmap.AsMap(rawResult)
		if atRowLimit(result, limit) {
			return true
		}
	}
	return false
}

func atRowLimit(result map[string]any, limit int) bool {
	_, explicit := result["hasMore"].(bool)
	return !explicit && len(notionrecordmap.AsSlice(result["blockIds"])) >= limit
}

func repairCollectionQueries(ctx context.Context, client PageClient, recordMap map[string]any, rootPageID string, maxBlocks int, rowLimit int, userTimeZone string, log func(string, map[string]any)) (collectionRepairReport, error) {
	var report collectionRepairReport
	blocks := notionrecordmap.AsMap(recordMap["block"])
	if blocks == nil {
		return report, nil
	}
	collectionQueries := notionrecordmap.EnsureMap(recordMap, "collection_query")
	// Each (collection, view) pair is decided at most once per call: a pair is
	// marked processed when its repair succeeds, fails (no retry storms), or
	// turns out not to be needed.
	processed := map[string]struct{}{}
	unreadable := map[string]bool{}
	calls := 0
	for pass := 0; pass < maxCollectionRepairPasses; pass++ {
		// Re-snapshot the block keys every pass: repair merges can add new
		// collection_view blocks that earlier passes have not seen.
		keys := notionrecordmap.WalkPage(recordMap, rootPageID).Content
		if rootPageID == "" {
			keys = notionrecordmap.MapKeys(blocks)
			sort.Strings(keys)
		}
		progressed := false
		for _, key := range keys {
			if notionrecordmap.AccessDenied(blocks[key]) {
				continue
			}
			block := notionrecordmap.AsMap(notionrecordmap.Unbox(blocks[key]))
			if block == nil {
				continue
			}
			blockType := notionrecordmap.StringValue(block["type"])
			if block["link_only"] == true || blockType != "collection_view" && blockType != "collection_view_page" {
				continue
			}
			// A page can hold any number of database blocks that need no
			// request, so the deadline is also checked here.
			if err := ctx.Err(); err != nil {
				return report, err
			}
			fallback := notionrecordmap.GetBlockCollectionID(block, recordMap)
			viewIDs := notionrecordmap.DedupeStrings(arrayStrings(block["view_ids"]))
			if len(viewIDs) == 0 && !unreadable[fallback] && notionrecordmap.DatabaseDenied(recordMap, fallback, "") {
				report.Errors = append(report.Errors, SnapshotError{PageID: rootPageID, Message: "database is not public"})
				unreadable[fallback] = true
			}
			for _, viewID := range viewIDs {
				views := notionrecordmap.AsMap(recordMap["collection_view"])
				raw := views[notionrecordmap.RecordKey(views, viewID)]
				collectionView := notionrecordmap.AsMap(notionrecordmap.Unbox(raw))
				collectionID := notionrecordmap.ViewCollectionID(collectionView, fallback)
				pairKey := collectionID + "\x00" + viewID
				if _, done := processed[pairKey]; done {
					continue
				}
				if notionrecordmap.DatabaseDenied(recordMap, collectionID, viewID) {
					report.Errors = append(report.Errors, SnapshotError{PageID: rootPageID, Message: "database view is not public"})
					processed[pairKey] = struct{}{}
					continue
				}
				if collectionID == "" || !isRepairableCollectionView(collectionView) {
					continue
				}
				existing := notionrecordmap.AsMap(collectionQueries[collectionID])
				existingViewQuery := existing[viewID]
				if !collectionQueryNeedsRepair(existingViewQuery, collectionView, recordMap) {
					processed[pairKey] = struct{}{}
					continue
				}
				if calls >= maxCollectionRepairCalls {
					log("notion_collection_repair_budget_exhausted", map[string]any{
						"page_id": rootPageID,
						"calls":   calls,
					})
					report.BudgetExhausted = true
					report.Errors = append(report.Errors, SnapshotError{
						PageID:  rootPageID,
						Message: "collection query repair budget exhausted; some database views may be missing rows",
					})
					return report, nil
				}
				calls++
				progressed = true
				processed[pairKey] = struct{}{}
				queryView, spaceID := notionrecordmap.QueryView(recordMap, collectionID, collectionView, block)
				if expanded := withUnlistedGroups(collectionView, notionrecordmap.AsMap(existingViewQuery)); expanded != nil {
					collectionView = expanded
				}
				queryCtx := context.WithValue(ctx, notionrecordmap.QueryViewKey{CollectionID: collectionID, ViewID: viewID}, queryView)
				collectionData, err := client.GetCollectionData(queryCtx, collectionID, viewID, collectionView, notionapi.CollectionOptions{
					Limit:        rowLimit,
					UserTimeZone: userTimeZone,
					SpaceID:      spaceID,
				})
				if err != nil {
					// Running out of time or into the rate limit concerns the whole
					// fetch, so the caller has to know about it to retry later. Any
					// other failure costs only this view.
					if ctxErr := ctx.Err(); ctxErr != nil {
						return report, ctxErr
					}
					if mapNotionError(err).StatusCode == http.StatusTooManyRequests || fetchbudget.From(ctx).Exhausted() {
						return report, err
					}
					log("notion_collection_query_repair_failed", map[string]any{
						"page_id":       rootPageID,
						"collection_id": collectionID,
						"view_id":       viewID,
						"view_type":     notionrecordmap.StringValue(collectionView["type"]),
						"message":       clientErrorText(err),
					})
					report.FailedViews++
					report.Errors = append(report.Errors, SnapshotError{
						PageID:  rootPageID,
						Message: "collection query repair failed (collection " + collectionID + ", view " + viewID + "): " + clientErrorText(err),
					})
					if collectionData == nil {
						continue
					}
				}
				sourceRecordMap := notionrecordmap.AsMap(collectionData["recordMap"])
				if err := rejectMergedRecordMapBlockLimit(recordMap, sourceRecordMap, maxBlocks); err != nil {
					return report, err
				}
				notionrecordmap.MergeRecordMap(recordMap, sourceRecordMap)
				reducerResults := notionrecordmap.AsMap(notionrecordmap.AsMap(collectionData["result"])["reducerResults"])
				if reducerResults == nil {
					if raw := notionrecordmap.AsMap(collectionData["result"])["reducerResults"]; raw != nil {
						byCollection := notionrecordmap.EnsureMap(collectionQueries, collectionID)
						// Never clobber an existing (possibly usable) query with
						// a value we could not interpret as a map.
						if byCollection[viewID] == nil {
							byCollection[viewID] = raw
						}
					}
					continue
				}
				byCollection := notionrecordmap.EnsureMap(collectionQueries, collectionID)
				if grouping := notionrecordmap.ViewGrouping(collectionView); grouping != nil && grouping.Answered(reducerResults) {
					byCollection[viewID] = reducerResults
				} else {
					maps.Copy(notionrecordmap.EnsureMap(byCollection, viewID), reducerResults)
				}
				if report.repaired == nil {
					report.repaired = make(map[[2]string]bool)
				}
				report.repaired[[2]string{collectionID, viewID}] = true
			}
		}
		if !progressed {
			break
		}
		// Reaching the final pass while still progressing means the fixpoint was
		// not found within the pass budget, so the result may be incomplete.
		if pass == maxCollectionRepairPasses-1 {
			report.PassesExhausted = true
			report.Errors = append(report.Errors, SnapshotError{
				PageID:  rootPageID,
				Message: "collection query repair did not converge within the pass limit; some database views may be incomplete",
			})
		}
	}
	return report, nil
}

func rejectMergedRecordMapBlockLimit(target map[string]any, source map[string]any, maxBlocks int) error {
	if maxBlocks <= 0 || source == nil {
		return nil
	}
	if notionrecordmap.MergedCountExceeds(notionrecordmap.AsMap(target["block"]), notionrecordmap.AsMap(source["block"]), maxBlocks) {
		return NewHTTPError("max block limit exceeded", http.StatusRequestEntityTooLarge, ErrorCodeMaxBlocksExceeded)
	}
	return nil
}

func isRepairableCollectionView(value map[string]any) bool {
	switch notionrecordmap.StringValue(value["type"]) {
	case "board", "table", "list", "gallery", "calendar", "timeline":
		return true
	default:
		return false
	}
}

// Request the group index once when a grouped view supplied only a flat
// result. If the server still returns a complete list, use it without a
// missing-record warning.
func collectionQueryNeedsRepair(query any, view, recordMap map[string]any) bool {
	results := notionrecordmap.AsMap(query)
	if results["collection_group_results"] != nil {
		grouping := notionrecordmap.ViewGrouping(view)
		if by, _ := notionrecordmap.LegacyGrouping(view); by != nil && grouping != nil && results[grouping.ResultKey] == nil {
			return true
		}
	}
	return !collectionAnswerComplete(query, view, recordMap)
}

func collectionAnswerComplete(query any, view, recordMap map[string]any) bool {
	results := notionrecordmap.AsMap(query)
	if !notionrecordmap.ViewGrouping(view).Answered(results) {
		return false
	}
	for _, id := range notionrecordmap.GroupRowIDs(view, results) {
		if !recordMapHasBlock(recordMap, id) {
			return false
		}
	}
	return true
}

// withUnlistedGroups returns a copy of view that also lists the groups Notion
// reported for it but the view does not name, such as an option added after the
// view was last edited. Rows are requested group by group, so the rows of these
// groups are still missing. It returns nil when there are no such groups.
func withUnlistedGroups(view map[string]any, results map[string]any) map[string]any {
	grouping := notionrecordmap.ViewGrouping(view)
	if by, _ := notionrecordmap.LegacyGrouping(view); grouping == nil || by == nil {
		return nil
	}
	format := notionrecordmap.AsMap(view["format"])
	listed := notionrecordmap.ListedGroups(notionrecordmap.StringValue(view["type"]), format)
	groups := slices.Clone(listed)
	reported := notionrecordmap.AsSlice(notionrecordmap.AsMap(results[grouping.ResultKey])["results"])
	hidden := notionrecordmap.HiddenGroups(listed, reported)
	known := map[string]bool{}
	for _, group := range grouping.Groups {
		known[group.Key] = true
	}
	property := grouping.By["property"]
	for _, entry := range reported {
		group := notionrecordmap.ParseCollectionGroup(entry)
		if known[group.Key] || hidden["results:"+group.Key] || group.Filter() == nil || len(groups) >= collectionReducerLimit {
			continue
		}
		groups = append(groups, map[string]any{"property": property, "value": group.Value})
		known[group.Key] = true
	}
	if len(groups) == len(grouping.Groups) {
		return nil
	}
	view = maps.Clone(view)
	view["format"] = maps.Clone(format)
	format = notionrecordmap.EnsureMap(view, "format")
	if grouping.ResultKey == "board_columns" {
		format["board_columns"] = groups
	} else {
		format["collection_groups"] = groups
	}
	return view
}

func recordMapHasBlock(recordMap map[string]any, id string) bool {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	if blocks == nil {
		return false
	}
	return notionrecordmap.Known(blocks[notionrecordmap.RecordKey(blocks, id)])
}

func arrayStrings(value any) []string {
	out := []string{}
	for _, item := range notionrecordmap.AsSlice(value) {
		if text := notionrecordmap.IDValue(item); text != "" {
			out = append(out, text)
		}
	}
	return out
}

// A row needs its parent's schema, but only views used in its own body.
func dropParentViews(recordMap map[string]any, root string) {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	row := notionrecordmap.GetBlockValue(blocks[notionrecordmap.RecordKey(blocks, root)])
	if row["parent_table"] != "collection" {
		return
	}
	views := notionrecordmap.AsMap(recordMap["collection_view"])
	keep := map[string]any{}
	for _, id := range notionrecordmap.WalkPage(recordMap, root).Content {
		for _, viewID := range arrayStrings(notionrecordmap.GetBlockValue(blocks[id])["view_ids"]) {
			key := notionrecordmap.RecordKey(views, viewID)
			if view := views[key]; view != nil {
				keep[key] = view
			}
		}
	}
	recordMap["collection_view"] = keep
}

// A successful HTTP response can still omit the view or some listed rows.
// Check after repair and row hydration so recovered gaps do not count.
func incompleteView(recordMap map[string]any, root string) bool {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	views := notionrecordmap.AsMap(recordMap["collection_view"])
	queries := notionrecordmap.AsMap(recordMap["collection_query"])
	seen := map[[2]string]bool{}
	for _, id := range notionrecordmap.WalkPage(recordMap, root).Content {
		block := notionrecordmap.GetBlockValue(blocks[id])
		if block["type"] != "collection_view" && block["type"] != "collection_view_page" {
			continue
		}
		fallback := notionrecordmap.GetBlockCollectionID(block, recordMap)
		for _, vid := range arrayStrings(block["view_ids"]) {
			view := notionrecordmap.GetBlockValue(views[notionrecordmap.RecordKey(views, vid)])
			cid := notionrecordmap.ViewCollectionID(view, fallback)
			byView := notionrecordmap.AsMap(queries[notionrecordmap.RecordKey(queries, cid)])
			key := [2]string{cid, vid}
			if seen[key] {
				continue
			}
			seen[key] = true
			if notionrecordmap.DatabaseDenied(recordMap, cid, vid) {
				continue
			}
			if notionrecordmap.StringValue(view["type"]) == "" {
				return true
			}
			if isRepairableCollectionView(view) && !collectionAnswerComplete(byView[vid], view, recordMap) {
				return true
			}
		}
	}
	return false
}
