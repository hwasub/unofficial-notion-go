package notion

import (
	"math"
	"testing"
	"time"
)

func timedProperty(start, clock, end, finish, zone string) []any {
	return []any{[]any{"‣", []any{[]any{"d", map[string]any{"start_date": start, "start_time": clock, "end_date": end, "end_time": finish, "time_zone": zone}}}}}
}

func TestCollectionExpressions(t *testing.T) {
	row := block{ID: databaseRowID, Properties: map[string]any{
		"work":   timedProperty("2023-04-09", "13:00", "2023-04-09", "16:30", "Asia/Seoul"),
		"ny":     timedProperty("2023-03-12", "01:30", "2023-03-12", "03:30", "America/New_York"),
		"london": timedProperty("2023-03-12", "07:30", "", "", "Europe/London"),
		"bad":    timedProperty("2023-04-09", "35:99", "", "", ""),
		"zone":   timedProperty("2023-04-09", "13:00", "", "", "../invalid"),
	}}
	prop := func(id string) map[string]any { return formulaPropertyValue(id, "") }
	fn := formulaCall
	coll := collection{Schema: map[string]collectionProperty{
		"done":    {Type: "checkbox"},
		"state":   {Type: "formula", Formula: fn("if", prop("done"), "완료", "대기")},
		"caption": {Type: "formula", Formula: fn("concat", prop("state"), " 중")},
		"outer":   {Type: "formula", Formula: prop("caption")},
		"cycle":   {Type: "formula", Formula: fn("add", prop("cycle"), prop("cycle"))},
	}}
	for k := range row.Properties {
		coll.Schema[k] = collectionProperty{Type: "date"}
	}
	for _, tc := range []struct {
		node map[string]any
		want any
	}{
		{prop("outer"), "대기 중"}, {prop("done"), false}, {prop("cycle"), nil},
		{fn("hour", prop("work")), 13.0}, {fn("minute", fn("end", prop("work"))), 30.0},
		{fn("dateBetween", fn("end", prop("work")), prop("work"), "minutes"), 210.0},
		{fn("dateBetween", fn("end", prop("ny")), prop("ny"), "hours"), 1.0},
		{fn("dateBetween", prop("london"), prop("ny"), "minutes"), 60.0},
		{fn("dateBetween", fn("dateAdd", prop("ny"), 1.0, "days"), prop("ny"), "days"), 1.0},
		{fn("dateBetween", prop("ny"), prop("work"), "invalid"), nil},
		{fn("formatDate", prop("work"), "YYYY년 M월 D일 LT"), "2023년 4월 9일 1:00 PM"},
		{fn("formatDate", prop("work"), "YYYY unknown"), nil},
		{fn("hour", prop("bad")), nil}, {fn("hour", prop("zone")), nil},
		{fn("month", prop("work")), 3.0}, {fn("day", prop("work")), 0.0},
		{fn("id"), "ffffffffffff4fff8fffffffffffffff"},
		{map[string]any{"type": "symbol", "name": "e"}, math.E}, {map[string]any{"type": "symbol", "name": "pi"}, math.Pi},
		{map[string]any{"type": "conditional", "condition": prop("done"), "true": prop("cycle"), "false": "열림"}, "열림"},
	} {
		got, ok := evalCollectionFormula(tc.node, row, coll, &renderScratch{})
		if ok != (tc.want != nil) || ok && got != tc.want {
			t.Errorf("%v = %v (%v), want %v", tc.node, got, ok, tc.want)
		}
	}
}

func TestNotionDateTokens(t *testing.T) {
	date := time.Date(2023, 4, 9, 23, 15, 8, 0, time.UTC)
	for pattern, want := range map[string]string{
		"LT": "11:15 PM", "LTS": "11:15:08 PM", "L": "04/09/2023", "LL": "April 9, 2023", "LLL": "April 9, 2023 11:15 PM", "LLLL": "Sunday, April 9, 2023 11:15 PM",
		"l": "4/9/2023", "ll": "Apr 9, 2023", "lll": "Apr 9, 2023 11:15 PM", "llll": "Sun, Apr 9, 2023 11:15 PM",
		"Do DDD DDDD": "9th 99 099", "W WW w ww Q E": "14 14 15 15 2 7", "X x": "1681082108 1681082108000", "[at] H:mm": "at 23:15", "[broken": "", "ZZZ": "",
	} {
		if got := formulaFormatDate(date, pattern); got != want {
			t.Errorf("%s = %q want %q", pattern, got, want)
		}
	}
}

func TestFormulaClockAndCache(t *testing.T) {
	page := collectionPage{view: map[string]any{"type": "table"}, schema: map[string]any{"time": map[string]any{"type": "formula", "formula": formulaCall("now")}}, rows: []map[string]any{{}}}
	in := RenderInput{PageID: collectionPageRootID, RecordMap: page.marshal(t)}
	in.Now = time.Date(2026, 7, 1, 3, 4, 5, 0, time.UTC)
	key := RenderCacheKey(in, "")
	got, err := RenderPage(in)
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, got, "2026-07-01T03:04:00Z")
	in.Now = in.Now.Add(time.Second)
	if key != RenderCacheKey(in, "") {
		t.Fatal("same minute changed cache key")
	}
	in.Now = in.Now.Add(time.Minute)
	if key == RenderCacheKey(in, "") {
		t.Fatal("now() was cached past this minute")
	}
	in.RecordMap = []byte(`{"block":{}}`)
	key = RenderCacheKey(in, "")
	in.Now = in.Now.AddDate(0, 0, 1)
	if key != RenderCacheKey(in, "") {
		t.Fatal("static page cache depends on the clock")
	}
}

func evalCollectionFormula(formula map[string]any, row block, coll collection, scratch *renderScratch) (any, bool) {
	if scratch == nil {
		scratch = &renderScratch{}
	}
	return evalCollectionFormulaNode(formula, newFormulaContext(row, coll, recordMap{scratch: scratch}, RenderInput{}))
}

func TestDecisiveBooleanArguments(t *testing.T) {
	bad := formulaCall("larger", formulaCall("divide", 2.0, 0.0), 0.0)
	for name, decisive := range map[string]bool{"and": false, "or": true} {
		for _, args := range [][]any{{decisive, bad}, {bad, decisive}, {bad, !decisive, decisive}, {bad, formulaCall(name, bad, decisive)}} {
			value, ok := evalCollectionFormula(formulaCall(name, args...), block{}, collection{}, nil)
			if !ok || value != decisive {
				t.Errorf("%s %v = %v, %t", name, args, value, ok)
			}
		}
		if _, ok := evalCollectionFormula(formulaCall(name, !decisive, bad), block{}, collection{}, nil); ok {
			t.Errorf("%s ignored an unknown result", name)
		}
	}
}
