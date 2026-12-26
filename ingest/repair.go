package ingest

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/fetchbudget"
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

func repairCollectionQueries(ctx context.Context, client PageClient, recordMap map[string]any, rootPageID string, maxBlocks int, userTimeZone string, log func(string, map[string]any)) (collectionRepairReport, error) {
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
			// A page can hold any number of database blocks that need no
			// request, so the deadline is also checked here.
			if err := ctx.Err(); err != nil {
				return report, err
			}
			collectionID := notionrecordmap.GetBlockCollectionID(block, recordMap)
			if collectionID == "" {
				continue
			}
			for _, viewID := range notionrecordmap.DedupeStrings(arrayStrings(block["view_ids"])) {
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
					collectionView = withUnlistedGroups(collectionView, notionrecordmap.AsMap(existingViewQuery))
					if collectionView == nil {
						processed[pairKey] = struct{}{}
						continue
					}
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
				collectionData, err := client.GetCollectionData(ctx, collectionID, viewID, collectionView, notionapi.CollectionOptions{
					Limit:        collectionReducerLimit,
					UserTimeZone: userTimeZone,
					SpaceID: notionrecordmap.FirstNonEmpty(
						notionrecordmap.IDValue(block["space_id"]),
						collectionPointerSpaceID(block["format"]),
						collectionPointerSpaceID(collectionView["format"]),
					),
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
						"message":       err.Error(),
					})
					report.FailedViews++
					report.Errors = append(report.Errors, SnapshotError{
						PageID:  rootPageID,
						Message: "collection query repair failed (collection " + collectionID + ", view " + viewID + "): " + err.Error(),
					})
					continue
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

// collectionQueryNeedsRepair reports whether a view has to be queried again: it
// has no answer in the form that suits its grouping, or the answer lists rows
// that the record map lacks. A view without rows is complete.
func collectionQueryNeedsRepair(query any, collectionView map[string]any, recordMap map[string]any) bool {
	results := notionrecordmap.AsMap(query)
	answer := "collection_group_results"
	if grouping := notionrecordmap.ViewGrouping(collectionView); grouping != nil {
		answer = grouping.ResultKey
	}
	if notionrecordmap.AsMap(results[answer]) == nil {
		return true
	}
	for _, id := range notionrecordmap.ReducerRowIDs(results) {
		if !recordMapHasBlock(recordMap, id) {
			return true
		}
	}
	return false
}

// withUnlistedGroups returns a copy of view that also lists the groups Notion
// reported for it but the view does not name, such as an option added after the
// view was last edited. Rows are requested group by group, so the rows of these
// groups are still missing. It returns nil when there are no such groups.
func withUnlistedGroups(view map[string]any, results map[string]any) map[string]any {
	grouping := notionrecordmap.ViewGrouping(view)
	if grouping == nil {
		return nil
	}
	groups := []any{}
	listed, hidden := map[string]bool{}, map[string]bool{}
	for _, group := range grouping.Groups {
		groups = append(groups, map[string]any{"property": group.Property, "value": group.Value, "hidden": group.Hidden})
		listed[group.Key] = true
		if group.Hidden {
			// By label, so that a group stays hidden when its property was
			// converted to another type.
			hidden[group.Label] = true
		}
	}
	property := grouping.By
	if settings := notionrecordmap.AsMap(grouping.By); settings != nil {
		property = settings["property"]
	}
	for _, entry := range notionrecordmap.AsSlice(notionrecordmap.AsMap(results[grouping.ResultKey])["results"]) {
		group := notionrecordmap.ParseCollectionGroup(entry)
		if listed[group.Key] || group.Hidden || hidden[group.Label] || group.Filter == nil || len(groups) >= collectionReducerLimit {
			continue
		}
		groups = append(groups, map[string]any{"property": property, "value": group.Value})
		listed[group.Key] = true
	}
	if len(groups) == len(grouping.Groups) {
		return nil
	}
	format := maps.Clone(notionrecordmap.AsMap(view["format"]))
	if grouping.ResultKey == "board_columns" {
		format["board_columns"] = groups
	} else {
		format["collection_groups"] = groups
	}
	view = maps.Clone(view)
	view["format"] = format
	return view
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
		if text := notionrecordmap.IDValue(item); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func collectionPointerSpaceID(value any) string {
	pointer := collectionPointer(value)
	if pointer == nil {
		return ""
	}
	return notionrecordmap.FirstNonEmpty(notionrecordmap.IDValue(pointer["spaceId"]), notionrecordmap.IDValue(pointer["space_id"]))
}

func collectionPointer(value any) map[string]any {
	record := notionrecordmap.AsMap(value)
	if record == nil {
		return nil
	}
	return notionrecordmap.AsMap(record["collection_pointer"])
}
