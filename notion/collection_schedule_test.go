package notion

import (
	"strings"
	"testing"
)

func TestScheduleUsesViewDates(t *testing.T) {
	schema := map[string]any{"a": map[string]any{"type": "date"}, "start": map[string]any{"type": "date", "name": "Start"}, "end": map[string]any{"type": "date"}, "next": map[string]any{"type": "formula", "formula": map[string]any{"type": "function", "name": "dateAdd", "result_type": "date", "args": []any{formulaPropertyValue("start", "date"), 1, "days"}}}}
	for _, tc := range []struct{ kind, property, want string }{
		{"calendar", "start", `<h3><time datetime="2026-01-05">Jan 5, 2026</time></h3>`},
		{"calendar", "next", `<h3><time datetime="2026-01-06">Jan 6, 2026</time></h3>`},
		{"calendar", "removed", "No date"},
		{"timeline", "start", "--notion-timeline-span:4"},
	} {
		page := collectionPage{schema: schema, view: map[string]any{"type": tc.kind, "query2": map[string]any{tc.kind + "_by": tc.property, "timeline_by_end": "end"}, "format": map[string]any{tc.kind + "_by": "a"}}, rows: []map[string]any{
			{"a": timedProperty("2020-03-01", "", "", "", ""), "start": timedProperty("2026-01-05", "13:30", "2026-01-06", "17:30", ""), "end": timedProperty("2026-01-08", "", "", "", "")},
			{"start": timedProperty("2026-01-05", "", "", "", "")},
		}}
		got, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID})
		if err != nil || !strings.Contains(got, tc.want) {
			t.Errorf("%s/%s = %v %s", tc.kind, tc.property, err, got)
			continue
		}
		if tc.kind == "calendar" && tc.property == "start" {
			assertContains(t, got, "Jan 5, 2026 1:30 PM → Jan 6, 2026 5:30 PM")
		}
	}
}

func TestCollectionDateFormats(t *testing.T) {
	for _, tc := range []struct{ date, clock, want string }{
		{"YYYY/MM/DD", "HH:mm", "2026/01/05 14:30"},
		{"MM/DD/YYYY", "LT", "01/05/2026 2:30 PM"},
		{"DD/MM/YYYY", "HH:mm", "05/01/2026 14:30"},
		{"ll", "LT", "Jan 5, 2026 2:30 PM"},
		{"relative", "", "Jan 5, 2026 2:30 PM"},
	} {
		fields := map[string]any{"start_date": "2026-01-05", "start_time": "14:30"}
		for _, source := range []string{"schema", "value"} {
			schema := map[string]any{"type": "date", "name": "Due"}
			target := schema
			if source == "value" {
				target = fields
			}
			target["date_format"], target["time_format"] = tc.date, tc.clock
			page := collectionPage{view: map[string]any{"type": "table"}, schema: map[string]any{"d": schema}, rows: []map[string]any{{"d": []any{[]any{"‣", []any{[]any{"d", fields}}}}}}}
			got, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID})
			if err != nil || !strings.Contains(got, `datetime="2026-01-05T14:30">`+tc.want+`</time>`) {
				t.Errorf("%s %s got %s, %v", source, tc.date, visibleText(got), err)
			}
		}
	}
}

func TestTimelinePreservesMachineTime(t *testing.T) {
	entry, ok := collectionTimelineEntryForRow(databaseRowID, timedProperty("2026-01-04", "14:45", "", "", ""), englishDateLayouts)
	if !ok || entry.StartKey != "2026-01-04T14:45" {
		t.Errorf("entry = %+v", entry)
	}
}

func TestComputedDateFormats(t *testing.T) {
	page := collectionPage{
		schema: map[string]any{"next": map[string]any{
			"type": "formula", "date_format": "YYYY/MM/DD", "time_format": "HH:mm",
			"formula": formulaCall("fromTimestamp", 1681082108000),
		}},
		view: map[string]any{"type": "table"},
		rows: []map[string]any{{}},
	}
	got, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID})
	if err != nil || !strings.Contains(got, "2023/04/09 23:15") {
		t.Errorf("got %s, %v", visibleText(got), err)
	}
}
