// Package notionrecordmap provides helpers for navigating the loosely typed
// record map that Notion's private API returns. Values arrive as nested
// map[string]any and []any structures, so these helpers safely coerce, unbox,
// and walk them to extract block values, collection IDs, and content trees.
package notionrecordmap

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionid"
)

// AsMap returns value as a map[string]any, or nil when it is not one.
func AsMap(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return nil
}

// AsSlice returns value as a []any, or nil when it is not one.
func AsSlice(value any) []any {
	if typed, ok := value.([]any); ok {
		return typed
	}
	return nil
}

// StringValue returns value formatted as a trimmed string, or the empty string
// when value is nil.
func StringValue(value any) string {
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text)
	}
	if value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// LooseStringValue returns value formatted as a string without trimming
// whitespace, or the empty string when value is nil.
func LooseStringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

// Unbox returns the innermost value of a readable record.
func Unbox(value any) any {
	record, _ := recordValue(value)
	return record
}

// DeniedRole treats an unreadable role as a denial. Omitted roles are
// handled by callers because normalized records need not carry a role.
func DeniedRole(role any) bool {
	name, ok := role.(string)
	return !ok || strings.EqualFold(strings.TrimSpace(name), "none")
}

// Role none on any envelope is final, even if Notion included a value.
func recordValue(value any) (any, bool) {
	for range 64 {
		record := AsMap(value)
		if role, exists := record["role"]; exists && DeniedRole(role) {
			return nil, true
		}
		child, ok := record["value"]
		if !ok {
			return value, false
		}
		value = child
	}
	return nil, true
}

// Known reports whether the record is available or explicitly denied.
// Neither outcome needs another lookup.
func Known(raw any) bool {
	value, denied := recordValue(raw)
	_, ok := AsMap(value)["id"]
	return denied || ok
}

// GetBlockValue unboxes value and returns it as a block map, requiring an "id"
// field to be present. It returns nil when value is not a block.
func GetBlockValue(value any) map[string]any {
	unboxed := Unbox(value)
	record := AsMap(unboxed)
	if record == nil {
		return nil
	}
	if _, ok := record["id"]; !ok {
		return nil
	}
	return record
}

// GetBlockCollectionID resolves the collection ID for block, checking its
// collection_id and format pointer first. A linked database may name its
// collection only in its views, so the first pointer found in the views
// referenced by the block's view_ids within recordMap comes next. It returns
// the empty string when no collection ID can be determined.
func GetBlockCollectionID(block map[string]any, recordMap map[string]any) string {
	if id := IDValue(block["collection_id"]); id != "" {
		return id
	}
	if id := collectionPointerID(block); id != "" {
		return id
	}
	collectionViews := AsMap(recordMap["collection_view"])
	for _, viewID := range AsSlice(block["view_ids"]) {
		if id := collectionPointerID(GetBlockValue(collectionViews[IDValue(viewID)])); id != "" {
			return id
		}
	}
	return ""
}

func ViewCollectionID(view map[string]any, fallback string) string {
	return FirstNonEmpty(collectionPointerID(view), fallback)
}

func collectionPointerID(record map[string]any) string {
	return IDValue(AsMap(AsMap(record["format"])["collection_pointer"])["id"])
}

// IDValue returns the text of value when it may be an ID, and the empty string
// when it is longer than notionid.MaxLen.
func IDValue(value any) string {
	switch value.(type) {
	case map[string]any, []any:
		return ""
	}
	return notionid.Short(StringValue(value))
}

// MaxContentDepth bounds how deep content traversals follow nested blocks and
// pointers. It is twice the renderer's block depth cap: alias and pointer hops
// add levels that rendering does not, and deeper chains only come from
// malformed or hostile record maps.
const MaxContentDepth = 64

// GetPageContentBlockIDs walks recordMap starting at blockID (or the smallest
// block ID when blockID is empty) and returns the IDs of all reachable content
// blocks in traversal order, following content, property pointers (in property
// name order), and alias/transclusion references while stopping at nested
// pages and at MaxContentDepth.
func GetPageContentBlockIDs(recordMap map[string]any, blockID string) []string {
	return WalkPage(recordMap, blockID).All
}

// PageBlocks separates structural references from inline mentions. A block
// reached both ways is content even if a mention was encountered first.
type PageBlocks struct {
	All     []string // all references including mentions, in first-seen order
	Content []string // children, aliases and synced blocks in display order
}

// WalkPage follows the page body, recording mentions without expanding them.
func WalkPage(recordMap map[string]any, root string) PageBlocks {
	blocks := AsMap(recordMap["block"])
	var page PageBlocks
	if len(blocks) == 0 {
		return page
	}
	if root == "" {
		for id := range blocks {
			if root == "" || id < root {
				root = id
			}
		}
	}
	seen := map[string]bool{}
	var walk func(string, int, bool)
	walk = func(id string, depth int, mention bool) {
		if id == "" || depth > MaxContentDepth {
			return
		}
		id = RecordKey(blocks, id)
		expanded, listed := seen[id]
		if expanded || listed && mention {
			return
		}
		if !listed {
			page.All = append(page.All, id)
		}
		seen[id] = !mention
		if mention {
			return
		}
		page.Content = append(page.Content, id)
		block := GetBlockValue(blocks[id])
		if block == nil {
			return
		}
		if depth > 0 && (block["type"] == "page" || block["type"] == "collection_view_page") {
			return
		}
		properties := pageFields(recordMap, block)
		names := MapKeys(properties)
		sort.Strings(names)
		for _, name := range names {
			for _, ref := range richTextPointers(properties[name], "p") {
				walk(ref, depth+1, true)
			}
		}
		for _, ref := range StructuralBlockRefs(block) {
			walk(ref, depth+1, false)
		}
	}
	walk(root, 0, false)
	return page
}

// RecordKey resolves a compact or hyphenated ID in a record map table.
func RecordKey(table map[string]any, id string) string {
	if _, ok := table[id]; !ok {
		if uuid := notionid.HyphenatePageID(id); uuid != "" {
			if _, ok := table[uuid]; ok {
				return uuid
			}
			if compact := notionid.UUIDToID(uuid); table[compact] != nil {
				return compact
			}
		}
	}
	return id
}

// StructuralBlockRefs returns the IDs of the blocks that value, a block record,
// includes as content: its children, its link-to-page target, and its synced
// block source. Inline page mentions are not content and are left out.
func StructuralBlockRefs(value any) []string {
	block := GetBlockValue(value)
	if block == nil {
		return nil
	}
	out := formatPointers(block)
	for _, child := range AsSlice(block["content"]) {
		if id := StringValue(child); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func formatPointers(block map[string]any) []string {
	format := AsMap(block["format"])
	if format == nil {
		return nil
	}
	var out []string
	for _, key := range []string{"alias_pointer", "transclusion_reference_pointer"} {
		if value := StringValue(AsMap(format[key])["id"]); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// richTextPointers returns each matching pointer decoration in a Notion
// rich-text property. A property contains multiple text parts and each part
// may contain multiple decorations, so looking only at the first of either can
// silently omit blocks that GetPage must hydrate.
func richTextPointers(value any, kind string) []string {
	var out []string
	for _, rawPart := range AsSlice(value) {
		part := AsSlice(rawPart)
		if len(part) < 2 {
			continue
		}
		for _, rawDecoration := range AsSlice(part[1]) {
			decoration := AsSlice(rawDecoration)
			if len(decoration) > 1 && StringValue(decoration[0]) == kind {
				if id := StringValue(decoration[1]); id != "" {
					out = append(out, id)
				}
			}
		}
	}
	return out
}

// MapKeys returns the keys of value in unspecified order.
func MapKeys(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	return keys
}

// UntrimmedText joins the text of rich-text runs without their marks.
func UntrimmedText(value any) string {
	return joinText(value, false)
}

func DisplayText(value any) string {
	return joinText(value, true)
}

func Suggested(part []any) bool {
	if len(part) < 2 {
		return false
	}
	for _, raw := range AsSlice(part[1]) {
		if mark := AsSlice(raw); len(mark) > 0 && mark[0] == "si" {
			return true
		}
	}
	return false
}

func joinText(value any, display bool) string {
	if value == nil {
		return ""
	}
	raw, ok := value.([]any)
	if !ok {
		return fmt.Sprint(value)
	}
	var b strings.Builder
	for _, part := range raw {
		arr, ok := part.([]any)
		if !ok || len(arr) == 0 || display && Suggested(arr) {
			continue
		}
		if text, ok := arr[0].(string); ok {
			if len(raw) == 1 {
				return text
			}
			b.WriteString(text)
		}
	}
	return b.String()
}

// MaxCellValues is the number of values of one cell that are shown:
// options, files, people, or the items of a rollup. Each takes some hundred
// bytes of markup, which a cell of "a,a,a,…" would turn into gigabytes before
// the output limit is looked at.
const MaxCellValues = 1000

// SplitValues returns the bounded list of labels in a select cell.
func SplitValues(text string) []string {
	if text == "" {
		return nil
	}
	var out []string
	for part := range strings.SplitSeq(text, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			if len(out) == MaxCellValues {
				break
			}
			out = append(out, part)
		}
	}
	if len(out) == 0 && strings.TrimSpace(text) != "" {
		out = append(out, strings.TrimSpace(text))
	}
	return out
}
