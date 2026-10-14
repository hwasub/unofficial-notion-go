package notionrecordmap

import (
	"reflect"
	"testing"
)

func TestMergeRecordMapAndMergedCountExceeds(t *testing.T) {
	target := map[string]any{"block": map[string]any{"a": 1}}
	source := map[string]any{
		"block":       map[string]any{"a": 2, "b": 3},
		"notion_user": map[string]any{"u": 4},
		"signed_urls": map[string]any{"x": "ignored"},
	}
	if !MergedCountExceeds(AsMap(target["block"]), AsMap(source["block"]), 1) {
		t.Fatal("MergedCountExceeds(limit 1) = false, want true for 2 distinct blocks")
	}
	if MergedCountExceeds(AsMap(target["block"]), AsMap(source["block"]), 2) || MergedCountExceeds(nil, AsMap(source["block"]), 0) {
		t.Fatal("MergedCountExceeds counted an existing key twice or ignored a disabled limit")
	}
	MergeRecordMap(target, source)
	want := map[string]any{"block": map[string]any{"a": 2, "b": 3}, "notion_user": map[string]any{"u": 4}}
	if !reflect.DeepEqual(target, want) {
		t.Fatalf("merged = %#v, want %#v", target, want)
	}
}

func TestReducerRowIDsOrdersAndDedupes(t *testing.T) {
	results := map[string]any{
		"results:status:b":         map[string]any{"blockIds": []any{"r3", "r1"}},
		"collection_group_results": map[string]any{"blockIds": []any{"r1", "", "r2"}},
		"results:status:a":         map[string]any{"blockIds": []any{"r4"}},
		"aggregationResults":       map[string]any{"blockIds": []any{"ignored"}},
	}
	if got, want := ReducerRowIDs(results), []string{"r1", "r2", "r4", "r3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ReducerRowIDs = %v, want %v", got, want)
	}
}

func TestSmallHelpers(t *testing.T) {
	if got := DedupeStrings([]string{"a", "", "b", "a"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("DedupeStrings = %v", got)
	}
	if got := FirstNonEmpty("", " ", "x"); got != " " {
		t.Fatalf("FirstNonEmpty = %q, want the first non-empty value", got)
	}
	if got := FirstPropertyText([]any{[]any{"title", []any{}}, []any{"rest"}}); got != "title" {
		t.Fatalf("FirstPropertyText = %q", got)
	}
	for key, want := range map[string]string{
		"AAAAAAAABBBBCCCCDDDDEEEEEEEEEEEE:icon": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee:icon",
		" https://example.com/a.png ":           "https://example.com/a.png",
		"":                                      "",
	} {
		if got := NormalizeAssetKey(key); got != want {
			t.Errorf("NormalizeAssetKey(%q) = %q, want %q", key, got, want)
		}
	}
	parent := map[string]any{"bad": "string"}
	if m := EnsureMap(parent, "bad"); m == nil || AsMap(parent["bad"]) == nil {
		t.Fatal("EnsureMap did not replace a non-map value")
	}
}
