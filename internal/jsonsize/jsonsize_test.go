package jsonsize

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func decodedHeap(t *testing.T, data []byte) int64 {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var out any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(out)
	return int64(after.HeapAlloc) - int64(before.HeapAlloc)
}

func repeatJSON(open, item string, n int, close string) []byte {
	return []byte(open + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + close)
}

func TestDecodedSizeEstimateCoversTheHeap(t *testing.T) {
	keys := make([]string, 5000)
	for i := range keys {
		keys[i] = fmt.Sprintf(`"k%d":%d`, i, i)
	}
	block := `{"role":"reader","value":{"id":"11111111-1111-1111-1111-111111111111","version":12,"type":"text","properties":{"title":[["Some ordinary text of a paragraph. ",[["b"]]],["More of it",[["a","https://example.com/"]]]]},"content":["22222222-2222-2222-2222-222222222222"],"format":{"page_width":900,"block_color":"gray"},"created_time":1700000000000,"last_edited_time":1700000000000,"parent_id":"33333333-3333-3333-3333-333333333333","parent_table":"block","alive":true,"space_id":"44444444-4444-4444-4444-444444444444"}}`
	cases := map[string][]byte{
		"tiny objects":      repeatJSON(`{"a":[`, `{"":0}`, 200000, `]}`),
		"empty objects":     repeatJSON(`[`, `{}`, 200000, `]`),
		"empty arrays":      repeatJSON(`[`, `[]`, 200000, `]`),
		"empty strings":     repeatJSON(`[`, `""`, 200000, `]`),
		"numbers":           repeatJSON(`[`, `1`, 200000, `]`),
		"literals":          repeatJSON(`[`, `true,null`, 100000, `]`),
		"styled characters": repeatJSON(`{"title":[`, `["a",[["b"]]],["c"]`, 100000, `]}`),
		"nine keys":         repeatJSON(`[`, `{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9}`, 20000, `]`),
		"wide object":       []byte(`{` + strings.Join(keys, ",") + `}`),
		"blocks":            repeatJSON(`{"recordMap":{"block":[`, block, 5000, `]}}`),
		"long text":         repeatJSON(`[`, `"`+strings.Repeat("가나다 abc ", 400)+`"`, 500, `]`),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			estimate, ok := Estimate(data)
			if !ok {
				t.Fatal("estimate refused the data")
			}
			heap := decodedHeap(t, data)
			t.Logf("text %d, heap %d (%.1fx), estimate %d (%.2f of heap)", len(data), heap, float64(heap)/float64(len(data)), estimate, float64(estimate)/float64(heap))
			if estimate < int64(len(data)) {
				t.Fatalf("estimate %d is below the length of the text %d", estimate, len(data))
			}
			if float64(estimate) < 0.8*float64(heap) {
				t.Fatalf("estimate %d is far below the heap %d", estimate, heap)
			}
			if float64(estimate) > 2.5*float64(heap) && estimate > int64(len(data)) {
				t.Fatalf("estimate %d is far above the heap %d", estimate, heap)
			}
		})
	}
}

func TestDecodedSizeEstimateRefusesDeepNesting(t *testing.T) {
	if _, ok := Estimate([]byte(strings.Repeat("[", MaxDepth))); !ok {
		t.Fatal("refused nesting at the limit")
	}
	if _, ok := Estimate([]byte(strings.Repeat("[", MaxDepth+1))); ok {
		t.Fatal("accepted nesting over the limit")
	}
	if _, ok := Estimate([]byte(`]]]}}}"\`)); !ok {
		t.Fatal("refused text that is not JSON")
	}
}
