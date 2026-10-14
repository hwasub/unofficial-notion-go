package ingest

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionid"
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
	RepairedViews   int
	FailedViews     int
	BudgetExhausted bool
	PassesExhausted bool
	LimitReached    bool
	Errors          []SnapshotError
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
	if len(notionrecordmap.AsSlice(query["blockIds"])) >= limit {
		return true
	}
	for key, rawResult := range query {
		if key != "collection_group_results" && !strings.HasPrefix(key, "results:") {
			continue
		}
		result := notionrecordmap.AsMap(rawResult)
		if len(notionrecordmap.AsSlice(result["blockIds"])) >= limit {
			return true
		}
	}
	return false
}

func repairCollectionQueries(ctx context.Context, client PageClient, recordMap map[string]any, maxBlocks int, log func(string, map[string]any)) (collectionRepairReport, error) {
	var report collectionRepairReport
	blocks := notionrecordmap.AsMap(recordMap["block"])
	if blocks == nil {
		return report, nil
	}
	collectionQueries := ensureRecordMap(recordMap, "collection_query")
	// Each (collection, view) pair is decided at most once per call: a pair is
	// marked processed when its repair succeeds, fails (no retry storms), or
	// turns out not to be needed.
	processed := map[string]struct{}{}
	calls := 0
	for pass := 0; pass < maxCollectionRepairPasses; pass++ {
		// Re-snapshot the block keys every pass: repair merges can add new
		// collection_view blocks that earlier passes have not seen.
		keys := make([]string, 0, len(blocks))
		for key := range blocks {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		progressed := false
		for _, key := range keys {
			block := notionrecordmap.AsMap(notionrecordmap.Unbox(blocks[key]))
			if block == nil {
				continue
			}
			blockType := notionrecordmap.StringValue(block["type"])
			if blockType != "collection_view" && blockType != "collection_view_page" {
				continue
			}
			collectionID := firstNonEmpty(notionrecordmap.StringValue(block["collection_id"]), collectionPointerID(block["format"]))
			viewIDs := dedupeStrings(arrayStrings(block["view_ids"]))
			if collectionID == "" || len(viewIDs) == 0 {
				continue
			}
			for _, viewID := range viewIDs {
				pairKey := collectionID + "\x00" + viewID
				if _, done := processed[pairKey]; done {
					continue
				}
				collectionView := notionrecordmap.AsMap(notionrecordmap.Unbox(notionrecordmap.AsMap(recordMap["collection_view"])[viewID]))
				if !isRepairableCollectionView(collectionView) {
					continue
				}
				existing := notionrecordmap.AsMap(collectionQueries[collectionID])
				existingViewQuery := any(nil)
				if existing != nil {
					existingViewQuery = existing[viewID]
				}
				if !collectionQueryNeedsRepair(existingViewQuery, collectionView, recordMap) {
					processed[pairKey] = struct{}{}
					continue
				}
				if calls >= maxCollectionRepairCalls {
					log("notion_collection_repair_budget_exhausted", map[string]any{
						"page_id": recordMapRootPageID(recordMap),
						"calls":   calls,
					})
					report.BudgetExhausted = true
					report.Errors = append(report.Errors, SnapshotError{
						PageID:  recordMapRootPageID(recordMap),
						Message: "collection query repair budget exhausted; some database views may be missing rows",
					})
					return report, nil
				}
				calls++
				progressed = true
				processed[pairKey] = struct{}{}
				collectionData, err := client.GetCollectionData(ctx, collectionID, viewID, collectionView, notionapi.CollectionOptions{
					Limit: collectionReducerLimit,
					SpaceID: firstNonEmpty(
						notionrecordmap.StringValue(block["space_id"]),
						collectionPointerSpaceID(block["format"]),
						collectionPointerSpaceID(collectionView["format"]),
					),
				})
				if err != nil {
					log("notion_collection_query_repair_failed", map[string]any{
						"page_id":       recordMapRootPageID(recordMap),
						"collection_id": collectionID,
						"view_id":       viewID,
						"view_type":     notionrecordmap.StringValue(collectionView["type"]),
						"message":       err.Error(),
					})
					report.FailedViews++
					report.Errors = append(report.Errors, SnapshotError{
						PageID:  recordMapRootPageID(recordMap),
						Message: "collection query repair failed (collection " + collectionID + ", view " + viewID + "): " + err.Error(),
					})
					continue
				}
				sourceRecordMap := notionrecordmap.AsMap(collectionData["recordMap"])
				if err := rejectMergedRecordMapBlockLimit(recordMap, sourceRecordMap, maxBlocks); err != nil {
					return report, err
				}
				mergeRawRecordMap(recordMap, sourceRecordMap)
				reducerResults := notionrecordmap.AsMap(notionrecordmap.AsMap(collectionData["result"])["reducerResults"])
				if reducerResults == nil {
					if raw := notionrecordmap.AsMap(collectionData["result"])["reducerResults"]; raw != nil {
						byCollection := existingOrNew(collectionQueries, collectionID)
						// Never clobber an existing (possibly usable) query with
						// a value we could not interpret as a map.
						if byCollection[viewID] == nil {
							byCollection[viewID] = raw
						}
					}
					continue
				}
				byCollection := existingOrNew(collectionQueries, collectionID)
				previousQuery := notionrecordmap.AsMap(byCollection[viewID])
				if previousQuery == nil {
					previousQuery = map[string]any{}
				}
				for key, value := range reducerResults {
					previousQuery[key] = value
				}
				byCollection[viewID] = previousQuery
				report.RepairedViews++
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
				PageID:  recordMapRootPageID(recordMap),
				Message: "collection query repair did not converge within the pass limit; some database views may be incomplete",
			})
		}
	}
	return report, nil
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func rejectMergedRecordMapBlockLimit(target map[string]any, source map[string]any, maxBlocks int) error {
	if maxBlocks <= 0 || source == nil {
		return nil
	}
	targetBlocks := notionrecordmap.AsMap(target["block"])
	count := len(targetBlocks)
	for key := range notionrecordmap.AsMap(source["block"]) {
		if targetBlocks == nil || targetBlocks[key] == nil {
			count++
		}
		if count > maxBlocks {
			return NewHTTPError("max block limit exceeded", http.StatusRequestEntityTooLarge, ErrorCodeMaxBlocksExceeded)
		}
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

func collectionQueryNeedsRepair(query any, collectionView map[string]any, recordMap map[string]any) bool {
	queryMap := notionrecordmap.AsMap(query)
	if queryMap == nil {
		return true
	}
	if notionrecordmap.StringValue(collectionView["type"]) == "board" && notionrecordmap.AsMap(queryMap["board_columns"]) == nil {
		return true
	}
	groupResults := notionrecordmap.AsMap(queryMap["collection_group_results"])
	blockIDs := arrayStrings(groupResults["blockIds"])
	if len(blockIDs) == 0 {
		return true
	}
	for _, id := range blockIDs {
		if !recordMapHasBlock(recordMap, id) {
			return true
		}
	}
	if collectionViewHasAggregations(collectionView) && !collectionQueryHasAggregationResults(queryMap) {
		return true
	}
	if collectionViewHasGrouping(collectionView) && !collectionQueryHasGroupedResults(queryMap) {
		return true
	}
	return false
}

func collectionViewHasAggregations(collectionView map[string]any) bool {
	for _, source := range []map[string]any{
		notionrecordmap.AsMap(collectionView["format"]),
		notionrecordmap.AsMap(collectionView["query"]),
		notionrecordmap.AsMap(collectionView["query2"]),
	} {
		if source == nil {
			continue
		}
		if collectionAggregationConfigPresent(source["aggregations"]) || collectionAggregationConfigPresent(source["aggregate"]) {
			return true
		}
	}
	return false
}

func collectionAggregationConfigPresent(value any) bool {
	if items := notionrecordmap.AsSlice(value); len(items) > 0 {
		return true
	}
	return len(notionrecordmap.AsMap(value)) > 0
}

func collectionQueryHasAggregationResults(query map[string]any) bool {
	groupResults := notionrecordmap.AsMap(query["collection_group_results"])
	return len(notionrecordmap.AsSlice(groupResults["aggregationResults"])) > 0
}

func collectionViewHasGrouping(collectionView map[string]any) bool {
	for _, source := range []map[string]any{
		notionrecordmap.AsMap(collectionView["format"]),
		notionrecordmap.AsMap(collectionView["query"]),
		notionrecordmap.AsMap(collectionView["query2"]),
	} {
		for key, value := range source {
			if strings.Contains(strings.ToLower(key), "group") && notionrecordmap.LooseStringValue(value) != "" {
				return true
			}
		}
	}
	return false
}

func collectionQueryHasGroupedResults(query map[string]any) bool {
	for key := range query {
		if strings.HasPrefix(key, "results:") {
			return true
		}
	}
	return false
}

func recordMapHasBlock(recordMap map[string]any, id string) bool {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	if blocks == nil {
		return false
	}
	if blocks[id] != nil {
		return true
	}
	return blocks[notionid.CompactID(id)] != nil
}

func arrayStrings(value any) []string {
	out := []string{}
	for _, item := range notionrecordmap.AsSlice(value) {
		if text := notionrecordmap.StringValue(item); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func ensureRecordMap(recordMap map[string]any, key string) map[string]any {
	current := notionrecordmap.AsMap(recordMap[key])
	if current != nil {
		return current
	}
	current = map[string]any{}
	recordMap[key] = current
	return current
}

func mergeRawRecordMap(target map[string]any, source map[string]any) {
	if source == nil {
		return
	}
	for _, key := range []string{"block", "collection", "collection_view", "notion_user"} {
		sourceMap := notionrecordmap.AsMap(source[key])
		if sourceMap == nil {
			continue
		}
		targetMap := ensureRecordMap(target, key)
		for id, value := range sourceMap {
			targetMap[id] = value
		}
	}
}

func collectionPointerID(value any) string {
	pointer := collectionPointer(value)
	if pointer == nil {
		return ""
	}
	return notionrecordmap.StringValue(pointer["id"])
}

func collectionPointerSpaceID(value any) string {
	pointer := collectionPointer(value)
	if pointer == nil {
		return ""
	}
	return firstNonEmpty(notionrecordmap.StringValue(pointer["spaceId"]), notionrecordmap.StringValue(pointer["space_id"]))
}

func collectionPointer(value any) map[string]any {
	record := notionrecordmap.AsMap(value)
	if record == nil {
		return nil
	}
	return notionrecordmap.AsMap(record["collection_pointer"])
}

func recordMapRootPageID(recordMap map[string]any) string {
	blocks := notionrecordmap.AsMap(recordMap["block"])
	keys := make([]string, 0, len(blocks))
	for key := range blocks {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		block := notionrecordmap.AsMap(notionrecordmap.Unbox(blocks[key]))
		if notionrecordmap.StringValue(block["type"]) == "page" {
			return notionrecordmap.StringValue(block["id"])
		}
	}
	return ""
}

func existingOrNew(parent map[string]any, key string) map[string]any {
	value := notionrecordmap.AsMap(parent[key])
	if value == nil {
		value = map[string]any{}
		parent[key] = value
	}
	return value
}
