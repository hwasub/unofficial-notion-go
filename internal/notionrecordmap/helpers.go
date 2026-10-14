package notionrecordmap

import (
	"sort"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionid"
)

// mergedTables are the record map tables that MergeRecordMap combines.
var mergedTables = []string{"block", "collection", "collection_view", "notion_user"}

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
// notion_user records of source into target, replacing records with the same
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
			targetTable[id] = value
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

// ReducerRowIDs returns the row IDs listed by one view's reducer results in
// display order: the ungrouped collection_group_results, then every grouped
// "results:*" reducer by key. Empty and repeated IDs are skipped; IDs are
// returned as stored.
func ReducerRowIDs(results map[string]any) []string {
	ids := []string{}
	seen := map[string]struct{}{}
	add := func(value any) {
		for _, rawID := range AsSlice(AsMap(value)["blockIds"]) {
			id := StringValue(rawID)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	add(results["collection_group_results"])
	keys := make([]string, 0, len(results))
	for key := range results {
		if strings.HasPrefix(key, "results:") {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		add(results[key])
	}
	return ids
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
