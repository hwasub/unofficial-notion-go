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

// Unbox unwraps record-map envelopes by repeatedly following the "value" key
// until it reaches a non-map or a map without one. It returns the unwrapped
// value, or nil if the nesting exceeds the depth limit.
func Unbox(value any) any {
	current := value
	for depth := 0; depth < 64; depth++ {
		record, ok := current.(map[string]any)
		if !ok {
			return current
		}
		child, ok := record["value"]
		if !ok {
			return current
		}
		current = child
	}
	return nil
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
	blocks := AsMap(recordMap["block"])
	if len(blocks) == 0 {
		return nil
	}
	rootBlockID := blockID
	if rootBlockID == "" {
		for id := range blocks {
			if rootBlockID == "" || id < rootBlockID {
				rootBlockID = id
			}
		}
	}
	seen := map[string]struct{}{}
	out := []string{}

	var addContentBlocks func(string, int)
	addContentBlocks = func(id string, depth int) {
		if id == "" || depth > MaxContentDepth {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)

		block := GetBlockValue(blocks[id])
		if block == nil {
			return
		}
		if properties := AsMap(block["properties"]); properties != nil {
			names := MapKeys(properties)
			sort.Strings(names)
			for _, name := range names {
				for _, value := range richTextPagePointers(properties[name]) {
					addContentBlocks(value, depth+1)
				}
			}
		}
		for _, value := range formatPointers(block) {
			addContentBlocks(value, depth+1)
		}

		content := AsSlice(block["content"])
		if len(content) == 0 {
			return
		}
		if id != rootBlockID {
			switch StringValue(block["type"]) {
			case "page", "collection_view_page":
				return
			}
		}
		for _, child := range content {
			addContentBlocks(StringValue(child), depth+1)
		}
	}

	addContentBlocks(rootBlockID, 0)
	return out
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

// richTextPagePointers returns every page-pointer decoration in a Notion
// rich-text property. A property contains multiple text parts and each part
// may contain multiple decorations, so looking only at the first of either can
// silently omit blocks that GetPage must hydrate.
func richTextPagePointers(value any) []string {
	var out []string
	for _, rawPart := range AsSlice(value) {
		part := AsSlice(rawPart)
		if len(part) < 2 {
			continue
		}
		for _, rawDecoration := range AsSlice(part[1]) {
			decoration := AsSlice(rawDecoration)
			if len(decoration) > 1 && StringValue(decoration[0]) == "p" {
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
