package notionrecordmap

import (
	"fmt"
	"reflect"
	"testing"
)

func TestGetPageContentBlockIDsFollowsPointersInEveryRichTextPartAndDecoration(t *testing.T) {
	const (
		rootID    = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		firstID   = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		secondID  = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		thirdID   = "dddddddd-dddd-dddd-dddd-dddddddddddd"
		contentID = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
		nestedID  = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	)
	recordMap := map[string]any{
		"block": map[string]any{
			rootID: map[string]any{"value": map[string]any{
				"id":   rootID,
				"type": "page",
				"properties": map[string]any{
					"title": []any{
						[]any{"plain", []any{[]any{"b"}}},
						[]any{"two pointers", []any{
							[]any{"i"},
							[]any{"p", firstID},
							[]any{"p", secondID},
						}},
						[]any{"later part", []any{[]any{"p", thirdID}}},
					},
				},
				"content": []any{contentID},
			}},
			firstID:  map[string]any{"value": map[string]any{"id": firstID, "type": "text"}},
			secondID: map[string]any{"value": map[string]any{"id": secondID, "type": "text"}},
			thirdID: map[string]any{"value": map[string]any{
				"id":      thirdID,
				"type":    "page",
				"content": []any{nestedID},
			}},
			contentID: map[string]any{"value": map[string]any{"id": contentID, "type": "text"}},
			nestedID:  map[string]any{"value": map[string]any{"id": nestedID, "type": "text"}},
		},
	}

	got := GetPageContentBlockIDs(recordMap, rootID)
	want := []string{rootID, firstID, secondID, thirdID, contentID}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GetPageContentBlockIDs() = %#v, want %#v", got, want)
	}
}

func TestGetPageContentBlockIDsFollowsAliasPointersWithoutCycling(t *testing.T) {
	const (
		rootID      = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		aliasID     = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		targetID    = "cccccccc-cccc-cccc-cccc-cccccccccccc"
		targetChild = "dddddddd-dddd-dddd-dddd-dddddddddddd"
		ordinaryID  = "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
	)
	recordMap := map[string]any{
		"block": map[string]any{
			rootID: map[string]any{"value": map[string]any{
				"id":      rootID,
				"type":    "page",
				"content": []any{aliasID, ordinaryID},
			}},
			aliasID: map[string]any{"value": map[string]any{
				"id":   aliasID,
				"type": "alias",
				"format": map[string]any{
					"alias_pointer": map[string]any{"id": targetID},
				},
			}},
			targetID: map[string]any{"value": map[string]any{
				"id":      targetID,
				"type":    "text",
				"content": []any{targetChild},
				"format": map[string]any{
					"alias_pointer": map[string]any{"id": aliasID},
				},
			}},
			targetChild: map[string]any{"value": map[string]any{
				"id":   targetChild,
				"type": "text",
			}},
			ordinaryID: map[string]any{"value": map[string]any{
				"id":   ordinaryID,
				"type": "text",
			}},
		},
	}

	got := GetPageContentBlockIDs(recordMap, rootID)
	want := []string{rootID, aliasID, targetID, targetChild, ordinaryID}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GetPageContentBlockIDs() = %#v, want %#v", got, want)
	}
}

func TestStructuralBlockRefsLeavesOutMentions(t *testing.T) {
	block := map[string]any{"value": map[string]any{
		"id":      "block",
		"content": []any{"child", ""},
		"format": map[string]any{
			"alias_pointer":                  map[string]any{"id": "alias"},
			"transclusion_reference_pointer": map[string]any{"id": "synced"},
		},
		"properties": map[string]any{"title": []any{[]any{"‣", []any{[]any{"p", "mention"}}}}},
	}}
	if got, want := StructuralBlockRefs(block), []string{"alias", "synced", "child"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("refs = %v, want %v", got, want)
	}
	if got := StructuralBlockRefs(map[string]any{"role": "none"}); got != nil {
		t.Fatalf("refs of an empty record = %v", got)
	}
}

func TestGetPageContentBlockIDsIsDeterministicAndDepthBounded(t *testing.T) {
	blocks := map[string]any{
		"root": map[string]any{"value": map[string]any{"id": "root", "type": "page", "content": []any{"chain-0"}, "properties": map[string]any{
			"zeta":  []any{[]any{"‣", []any{[]any{"p", "page-z"}}}},
			"alpha": []any{[]any{"‣", []any{[]any{"p", "page-a"}}}},
			"mid":   []any{[]any{"‣", []any{[]any{"p", "page-m"}}}},
		}}},
	}
	for i := 0; i <= MaxContentDepth+5; i++ {
		blocks[fmt.Sprintf("chain-%d", i)] = map[string]any{"value": map[string]any{"id": fmt.Sprintf("chain-%d", i), "type": "toggle", "content": []any{fmt.Sprintf("chain-%d", i+1)}}}
	}
	recordMap := map[string]any{"block": blocks}

	ids := GetPageContentBlockIDs(recordMap, "root")
	if !reflect.DeepEqual(ids[:4], []string{"root", "page-a", "page-m", "page-z"}) {
		t.Fatalf("property pointers = %v, want them in property name order", ids[:4])
	}
	if got, want := ids[len(ids)-1], fmt.Sprintf("chain-%d", MaxContentDepth-1); got != want {
		t.Fatalf("deepest id = %q, want %q at MaxContentDepth", got, want)
	}
	for i := 0; i < 20; i++ {
		if again := GetPageContentBlockIDs(recordMap, "root"); !reflect.DeepEqual(again, ids) {
			t.Fatalf("traversal order changed between runs: %v vs %v", again, ids)
		}
	}
	if got := GetPageContentBlockIDs(recordMap, "")[0]; got != "chain-0" {
		t.Fatalf("empty root starts at %q, want the smallest block ID", got)
	}
}

func TestGetBlockCollectionIDFallsBackToTheViews(t *testing.T) {
	pointer := func(id string) map[string]any {
		return map[string]any{"collection_pointer": map[string]any{"id": id, "table": "collection"}}
	}
	recordMap := map[string]any{"collection_view": map[string]any{
		"view-1": map[string]any{"value": map[string]any{"id": "view-1", "type": "table"}},
		"view-2": map[string]any{"value": map[string]any{"id": "view-2", "format": pointer("collection-2")}},
		"view-3": map[string]any{"value": map[string]any{"id": "view-3", "format": pointer("collection-3")}},
	}}
	tests := []struct {
		name  string
		block map[string]any
		want  string
	}{
		{"ID of the block", map[string]any{"collection_id": "collection-1", "format": pointer("collection-2")}, "collection-1"},
		{"pointer of the block", map[string]any{"format": pointer("collection-1"), "view_ids": []any{"view-2"}}, "collection-1"},
		{"pointer of the first view", map[string]any{"view_ids": []any{"view-3", "view-2"}}, "collection-3"},
		{"pointer of a later view", map[string]any{"view_ids": []any{"missing", "view-1", "view-2", "view-3"}}, "collection-2"},
		{"no pointer", map[string]any{"view_ids": []any{"view-1"}}, ""},
		{"no block", nil, ""},
	}
	for _, tc := range tests {
		if got := GetBlockCollectionID(tc.block, recordMap); got != tc.want {
			t.Errorf("%s: collection ID = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestChildPageStopsBeforeProperties(t *testing.T) {
	rm := map[string]any{"block": map[string]any{"root": map[string]any{"id": "root", "type": "page", "content": []any{"child"}}, "child": map[string]any{"id": "child", "type": "page", "properties": map[string]any{"title": []any{[]any{"‣", []any{[]any{"p", "private"}}}}}}}}
	if got := WalkPage(rm, "root").All; len(got) != 2 {
		t.Error(got)
	}
}
func TestUngroupedContinuation(t *testing.T) {
	if !HasMoreRows(map[string]any{"hasMore": true}) {
		t.Error("missing continuation")
	}
}
