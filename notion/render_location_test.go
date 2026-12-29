package notion

import (
	"testing"
	"time"
)

func TestRenderPageShowsBlockTimesInCallerLocation(t *testing.T) {
	recordMap := localizedRecordMap()
	collection := recordMap["collection"].(map[string]any)[databaseCollectionID].(map[string]any)
	collection["schema"] = map[string]any{
		"title":   map[string]any{"name": "Name", "type": "title"},
		"due":     map[string]any{"name": "Due", "type": "date"},
		"created": map[string]any{"name": "Created", "type": "created_time"},
		"edited":  map[string]any{"name": "Edited", "type": "last_edited_time"},
		"hour": map[string]any{"name": "Hour", "type": "formula", "formula": map[string]any{
			"type": "function", "name": "hour", "result_type": "number",
			"args": []any{map[string]any{"type": "property", "id": "created", "result_type": "date"}},
		}},
	}
	row := recordMap["block"].(map[string]any)[databaseRowID].(map[string]any)
	row["created_time"] = time.Date(2026, time.June, 1, 16, 0, 0, 0, time.UTC).UnixMilli()
	row["last_edited_time"] = "2026-06-01T23:30:00.000Z"
	row["properties"].(map[string]any)["due"] = []any{[]any{"‣", []any{[]any{"d", map[string]any{
		"type": "datetime", "start_date": "2026-06-01", "start_time": "16:00", "time_zone": "America/New_York",
	}}}}}
	raw := marshalRecordMapObject(t, recordMap)

	for _, tc := range []struct {
		name     string
		location *time.Location
		want     []string
	}{
		{
			name: "marked as UTC without a location",
			want: []string{
				`<span class="notion-date-mention"><time datetime="2026-06-01T16:00:00Z">Jun 1, 2026 4:00 PM UTC</time></span>`,
				`<span class="notion-date-mention"><time datetime="2026-06-01T23:30:00Z">Jun 1, 2026 11:30 PM UTC</time></span>`,
				`<span class="notion-property-number">16</span>`,
			},
		},
		{
			name:     "on the next day in Seoul",
			location: time.FixedZone("Asia/Seoul", 9*60*60),
			want: []string{
				`<span class="notion-date-mention"><time datetime="2026-06-02T01:00:00+09:00">Jun 2, 2026 1:00 AM</time></span>`,
				`<span class="notion-date-mention"><time datetime="2026-06-02T08:30:00+09:00">Jun 2, 2026 8:30 AM</time></span>`,
				`<span class="notion-property-number">1</span>`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			html, err := RenderPage(RenderInput{RecordMap: raw, PageID: databasePageID, Location: tc.location})
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				assertContains(t, html, `<td>`+want+`</td>`)
			}
			// The author wrote this one down, so it is not converted.
			assertContains(t, html, `<time datetime="2026-06-01T16:00">Jun 1, 2026 4:00 PM</time>`)
			if tc.location != nil {
				assertNotContains(t, html, "UTC")
			}
		})
	}
}
