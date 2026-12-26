package notion

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/jsonsize"
)

const limitsRootID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

// The length of a record map says little about the memory it takes once it is
// parsed: one made of empty values takes ten to twenty times its length. The
// size limit counts that memory, and counts it before the record map is parsed.
func TestRenderPageRefusesRecordMapsThatParseFarOverTheirSize(t *testing.T) {
	const size = 1 << 20
	var blocks strings.Builder
	for i := 0; blocks.Len() < size; i++ {
		blocks.WriteString(`,"` + strconv.FormatInt(int64(i), 36) + `":{}`)
	}
	for name, text := range map[string]string{
		"empty blocks":  `{"block":{"` + limitsRootID + `":{"type":"page"}` + blocks.String() + `}}`,
		"empty arrays":  `{"block":{"` + limitsRootID + `":{"type":"page","format":{"x":[[]` + strings.Repeat(`,[]`, size/3) + `]}}}}`,
		"empty objects": `{"block":{"` + limitsRootID + `":{"type":"page","format":{"x":[{}` + strings.Repeat(`,{}`, size/3) + `]}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			data := json.RawMessage(text)
			var err error
			allocated := allocatedBytes(func() {
				_, err = RenderPage(RenderInput{RecordMap: data, PageID: limitsRootID, MaxRecordMapBytes: len(data)})
			})
			if !errors.Is(err, ErrRecordMapTooLarge) {
				t.Fatalf("err = %v, want ErrRecordMapTooLarge", err)
			}
			if allocated > 256<<10 {
				t.Errorf("refusing a record map of %d KiB allocated %d KiB", len(data)>>10, allocated>>10)
			}
		})
	}
}

// Escaping makes text up to five times as long, and every style around it
// copies it. Text that alone would fill a quarter of the output is refused
// before either happens.
func TestRenderPageRefusesOversizedTextBeforeEscapingIt(t *testing.T) {
	const textID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	text := strings.Repeat("'", DefaultMaxOutputBytes/2)
	for name, part := range map[string][]any{
		"plain":  {text},
		"styled": {text, [][]any{{"c"}, {"b"}, {"i"}, {"s"}, {"_"}, {"h", "red"}, {"h", "red_background"}}},
	} {
		t.Run(name, func(t *testing.T) {
			recordMap := marshalRecordMap(t, map[string]any{
				limitsRootID: map[string]any{"id": limitsRootID, "type": "page", "content": []string{textID}},
				textID:       map[string]any{"id": textID, "type": "text", "properties": map[string]any{"title": []any{part}}},
			})
			var err error
			allocated := allocatedBytes(func() { _, err = RenderPage(RenderInput{RecordMap: recordMap, PageID: limitsRootID}) })
			if !errors.Is(err, ErrOutputTooLarge) {
				t.Fatalf("err = %v, want ErrOutputTooLarge", err)
			}
			if limit := uint64(4 * len(recordMap)); allocated > limit {
				t.Errorf("refusing a text of %d MiB allocated %d MiB, want at most %d", len(text)>>20, allocated>>20, limit>>20)
			}
		})
	}
}

// The helpers that read a record map before it is rendered refuse what
// RenderPage refuses.
func TestPagePathHelpersRefuseAnOversizedRecordMap(t *testing.T) {
	recordMap := json.RawMessage(`{"block":{"` + limitsRootID + `":{"type":"page"}}` + strings.Repeat(" ", DefaultMaxRecordMapBytes) + `}`)
	if _, err := RenderPage(RenderInput{RecordMap: recordMap, PageID: limitsRootID}); !errors.Is(err, ErrRecordMapTooLarge) {
		t.Fatalf("RenderPage: err = %v, want ErrRecordMapTooLarge", err)
	}
	if _, err := BuildPagePaths(recordMap, limitsRootID); !errors.Is(err, ErrRecordMapTooLarge) {
		t.Errorf("BuildPagePaths: err = %v, want ErrRecordMapTooLarge", err)
	}
	if _, err := DirectSubpageLinks(recordMap, limitsRootID); !errors.Is(err, ErrRecordMapTooLarge) {
		t.Errorf("DirectSubpageLinks: err = %v, want ErrRecordMapTooLarge", err)
	}
}

// nested wraps leaf in depth values, each made by wrap.
func nested(depth int, wrap func(any) any, leaf any) any {
	value := leaf
	for range depth {
		value = wrap(value)
	}
	return value
}

// Many readers of property values, formulas and aggregations call themselves
// for nested values. A record map is refused when it nests deeper than they
// can follow, and what is not refused is rendered whatever type it stands in
// for.
func TestRenderPageBoundsTheNestingOfValues(t *testing.T) {
	render := func(t *testing.T, depth int, wrap func(any) any, leaf any, propertyType string) error {
		value := nested(depth, wrap, leaf)
		formula := nested(min(depth, jsonsize.MaxDepth/2-8), func(v any) any { return formulaCall("not", v) }, formulaText("x"))
		page := collectionPage{
			schema: map[string]any{
				"p": map[string]any{"name": "P", "type": propertyType, "result_type": "date"},
				"f": map[string]any{"name": "F", "type": "formula", "formula": formula},
				"g": map[string]any{"name": "G", "type": "formula", "formula": formulaCall("format", value)},
			},
			view: map[string]any{"type": "list", "format": map[string]any{
				"list_properties":     []any{map[string]any{"property": "p", "visible": true}, map[string]any{"property": "f", "visible": true}, map[string]any{"property": "g", "visible": true}},
				"collection_group_by": "p",
				"collection_groups":   []any{map[string]any{"property": "p", "value": map[string]any{"type": "select", "value": value}}},
				"aggregations":        []any{map[string]any{"property": "p", "aggregator": "sum"}},
			}},
			query: map[string]any{"collection_group_results": map[string]any{
				"blockIds":           collectionPageRowIDs(1),
				"aggregationResults": []any{map[string]any{"type": "number", "value": value}},
			}},
			rows: []map[string]any{{"title": [][]any{{"Row"}}, "p": value}},
		}
		_, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID})
		return err
	}
	shapes := map[string]struct {
		levels int // of JSON that one wrap adds
		wrap   func(any) any
		leaf   any
	}{
		"rollups":  {1, func(v any) any { return map[string]any{"type": "rollup", "value": v} }, "x"},
		"formulas": {1, func(v any) any { return map[string]any{"type": "formula", "formula": v} }, map[string]any{"type": "date", "start_date": "2026-06-01"}},
		"arrays":   {1, func(v any) any { return []any{v} }, map[string]any{"type": "number", "number": 1}},
		"labels":   {1, func(v any) any { return map[string]any{"name": v, "type": "select"} }, "x"},
		"values":   {1, func(v any) any { return map[string]any{"value": v} }, "x"},
		"mixed": {3, func(v any) any {
			return map[string]any{"type": "array", "array": []any{map[string]any{"type": "rollup", "rollup": v}}}
		}, "x"},
	}
	for name, shape := range shapes {
		for _, propertyType := range []string{"rollup", "formula", "date", "person", "relation", "select", "file", "number", "text"} {
			t.Run(name+" as "+propertyType, func(t *testing.T) {
				// The value sits about ten levels deep in the record map.
				if err := render(t, (jsonsize.MaxDepth-16)/shape.levels, shape.wrap, shape.leaf, propertyType); err != nil {
					t.Errorf("nested as deep as a record map may be: %v", err)
				}
				if err := render(t, 2*jsonsize.MaxDepth, shape.wrap, shape.leaf, propertyType); !errors.Is(err, ErrRecordMapTooLarge) {
					t.Errorf("nested deeper: err = %v, want ErrRecordMapTooLarge", err)
				}
			})
		}
	}
}
