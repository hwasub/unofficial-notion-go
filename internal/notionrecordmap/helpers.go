package notionrecordmap

import (
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionid"
)

// mergedTables are the record map tables that MergeRecordMap combines.
var mergedTables = []string{"block", "collection", "collection_view", "notion_user", "custom_emoji"}

// EnsureMap returns parent[key] as a map, first storing an empty map there when
// the value is missing or not a map.
func EnsureMap(parent map[string]any, key string) map[string]any {
	current := AsMap(parent[key])
	if current == nil {
		current = map[string]any{}
		parent[key] = current
	}
	return current
}

// MergeRecordMap copies the block, collection, collection_view, and
// notion_user and custom_emoji records of source into target, replacing records with the same
// key.
func MergeRecordMap(target map[string]any, source map[string]any) {
	if source == nil {
		return
	}
	for _, table := range mergedTables {
		sourceTable := AsMap(source[table])
		if sourceTable == nil {
			continue
		}
		targetTable := EnsureMap(target, table)
		for id, value := range sourceTable {
			if !AccessDenied(targetTable[RecordKey(targetTable, id)]) {
				targetTable[id] = value
			}
		}
	}
}

// MergedCountExceeds reports whether adding the records of source to target
// would leave more than limit records. Keys already in target do not count
// twice. A limit of zero or less means no limit.
func MergedCountExceeds(target map[string]any, source map[string]any, limit int) bool {
	if limit <= 0 || source == nil {
		return false
	}
	count := len(target)
	for key := range source {
		if target == nil || target[key] == nil {
			count++
		}
		if count > limit {
			return true
		}
	}
	return false
}

func reducerIDs(result any) []string {
	var ids []string
	for _, raw := range AsSlice(AsMap(result)["blockIds"]) {
		if id := IDValue(raw); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func ReducerRowIDs(results map[string]any) []string {
	return reducerRowIDs(results, nil)
}

func reducerRowIDs(results map[string]any, hidden map[string]bool) []string {
	ids := append(reducerIDs(results), reducerIDs(results["collection_group_results"])...)
	hiddenRows := map[string]bool{}
	keys := make([]string, 0, len(results))
	for key, value := range results {
		if !strings.HasPrefix(key, "results:") {
			continue
		}
		if !hidden[key] {
			keys = append(keys, key)
		} else if len(ids) != 0 {
			for _, id := range reducerIDs(value) {
				hiddenRows[notionid.NormalizeBlockID(id)] = true
			}
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		rows := reducerIDs(results[key])
		if len(hiddenRows) != 0 {
			for _, id := range rows {
				delete(hiddenRows, notionid.NormalizeBlockID(id))
			}
		}
		ids = append(ids, rows...)
	}
	if len(hiddenRows) != 0 {
		ids = slices.DeleteFunc(ids, func(id string) bool { return hiddenRows[notionid.NormalizeBlockID(id)] })
	}
	return DedupeStrings(ids)
}

// FirstNonEmpty returns the first value that is not the empty string.
func FirstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// FirstPropertyText returns the text of the first part of a rich-text
// property value, or "" when there is none.
func FirstPropertyText(value any) string {
	parts := AsSlice(value)
	if len(parts) == 0 {
		return ""
	}
	first := AsSlice(parts[0])
	if len(first) == 0 {
		return ""
	}
	return StringValue(first[0])
}

// DedupeStrings returns values without empty strings and repeats, keeping the
// first occurrence of each.
func DedupeStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

// NormalizeAssetKey normalizes the block ID part of an asset key, which is
// either a block ID or a block ID followed by ":<role>"; other keys, such as
// URLs, keep everything after their first colon unchanged.
func NormalizeAssetKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	base, suffix, ok := strings.Cut(key, ":")
	base = notionid.NormalizeBlockID(base)
	if !ok {
		return base
	}
	return base + ":" + suffix
}

// HasMoreRows checks the explicit continuation flags of grouped and
// ungrouped row reducers. Older responses can omit them.
func HasMoreRows(query map[string]any) bool {
	if query["hasMore"] == true {
		return true
	}
	for key, raw := range query {
		if (key == "collection_group_results" || strings.HasPrefix(key, "results:") || key == "board_columns" || strings.HasSuffix(key, "_groups")) && AsMap(raw)["hasMore"] == true {
			return true
		}
	}
	return false
}

// AccessDenied reports an explicit role of none on either record envelope.
func AccessDenied(raw any) bool {
	_, denied := recordValue(raw)
	return denied
}

// DeniedViews returns the view keys of explicitly denied databases.
// The view itself may have arrived before its database's access decision.
func DeniedViews(rm map[string]any) map[string]bool {
	collections := AsMap(rm["collection"])
	views := AsMap(rm["collection_view"])
	var denied map[string]bool
	for _, raw := range collections {
		if AccessDenied(raw) {
			denied = map[string]bool{}
			break
		}
	}
	if denied == nil {
		return nil
	}
	for _, raw := range AsMap(rm["block"]) {
		block := GetBlockValue(raw)
		if len(AsSlice(block["view_ids"])) == 0 {
			continue
		}
		fallback := GetBlockCollectionID(block, rm)
		for _, id := range AsSlice(block["view_ids"]) {
			key := RecordKey(views, IDValue(id))
			cid := ViewCollectionID(GetBlockValue(views[key]), fallback)
			if AccessDenied(collections[RecordKey(collections, cid)]) {
				denied[key] = true
			}
		}
	}
	return denied
}

// RedactDenied preserves final denials for later lookups without exposing
// payloads that arrived alongside them.
func RedactDenied(rm map[string]any) {
	views := AsMap(rm["collection_view"])
	for id := range DeniedViews(rm) {
		if views[id] != nil {
			views[id] = map[string]any{"role": "none"}
		}
	}
	for _, name := range []string{"block", "collection", "collection_view", "notion_user", "custom_emoji", "automation", "automation_action"} {
		table := AsMap(rm[name])
		for key, raw := range table {
			if AccessDenied(raw) {
				table[key] = map[string]any{"role": "none"}
			}
		}
	}
}

// ErrDatabasePrivate identifies an explicit denial already reported by repair.
var ErrDatabasePrivate = errors.New("database or view is not public")

// DatabaseDenied reports an explicit denial of a collection or one of its views.
func DatabaseDenied(rm map[string]any, cid, vid string) bool {
	collections := AsMap(rm["collection"])
	views := AsMap(rm["collection_view"])
	return AccessDenied(collections[RecordKey(collections, cid)]) || vid != "" && AccessDenied(views[RecordKey(views, vid)])
}

// DropDeniedQueries prevents preloaded rows from triggering further hydration.
func DropDeniedQueries(rm map[string]any) {
	queries := AsMap(rm["collection_query"])
	for cid, raw := range queries {
		if DatabaseDenied(rm, cid, "") {
			delete(queries, cid)
			continue
		}
		byView := AsMap(raw)
		for vid := range byView {
			if DatabaseDenied(rm, cid, vid) {
				delete(byView, vid)
			}
		}
	}
}

// QueryFailure identifies the reducer request that ingest can repair.
type QueryFailure struct {
	CollectionID, ViewID string
	Err                  error
}

func (e *QueryFailure) Error() string { return e.Err.Error() }
func (e *QueryFailure) Unwrap() error { return e.Err }
