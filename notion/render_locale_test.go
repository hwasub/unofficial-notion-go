package notion

import (
	"strings"
	"testing"
)

const unknownPersonID = "aaaaaaaa-2222-4222-8222-aaaaaaaaaaaa"

var koreanTexts = map[string]string{
	"notion.view_unsupported":     "지원하지 않는 보기입니다.",
	"notion.button":               "버튼",
	"notion.calc_count":           "개수",
	"notion.calc_latest":          "가장 늦은 날짜",
	"notion.calc_percent_checked": "선택됨 %",
	"notion.checked":              "선택됨",
	"notion.database_view":        "데이터베이스",
	"notion.database_views":       "데이터베이스 보기",
	"notion.date_layout":          "2006년 1월 2일",
	"notion.datetime_layout":      "2006년 1월 2일 15:04",
	"notion.no":                   "아니요",
	"notion.no_status":            "상태 없음",
	"notion.no_value":             "값 없음",
	"notion.person":               "사용자",
	"notion.short_date_layout":    "1월 2일",
	"notion.tab":                  "탭",
	"notion.view":                 "보기",
	"notion.view_board":           "보드",
	"notion.view_calendar":        "캘린더",
	"notion.view_gallery":         "갤러리",
	"notion.view_list":            "리스트",
	"notion.view_table":           "표",
	"notion.view_timeline":        "타임라인",
	"notion.yes":                  "예",
}

func korean(key, fallback string) string {
	if text, ok := koreanTexts[key]; ok {
		return text
	}
	return fallback
}

// localizedRecordMap returns a page with dates, a person, and a button next to
// a database that has one unnamed view of every type. The last one has no rows.
func localizedRecordMap() map[string]any {
	const textID, buttonID, tabsID, tabID = "11111111-aaaa-4aaa-8aaa-111111111111", "22222222-aaaa-4aaa-8aaa-222222222222", "33333333-aaaa-4aaa-8aaa-333333333333", "44444444-aaaa-4aaa-8aaa-444444444444"
	date := func(fields map[string]any) []any {
		return []any{"‣", []any{[]any{"d", fields}}}
	}
	views, replies, viewIDs := map[string]any{}, map[string]any{}, []string{}
	for i, viewType := range []string{"table", "list", "gallery", "board", "calendar", "timeline", "form"} {
		id := strings.Repeat(string(rune('1'+i)), 8) + "-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		viewIDs = append(viewIDs, id)
		views[id] = map[string]any{"id": id, "type": viewType, "query2": map[string]any{"aggregations": []any{
			map[string]any{"property": "title", "aggregator": "count"},
			map[string]any{"property": "due", "aggregator": "latest_date"},
			map[string]any{"property": "done", "aggregator": "percent_checked"},
		}}}
		if viewType == "form" {
			continue
		}
		replies[id] = map[string]any{"collection_group_results": map[string]any{
			"blockIds": []string{databaseRowID},
			"aggregationResults": []any{
				map[string]any{"type": "number", "value": 1},
				map[string]any{"type": "date", "value": "2026-06-01"},
				map[string]any{"type": "number", "value": 100},
			},
		}}
	}
	return map[string]any{
		"block": map[string]any{
			databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{textID, buttonID, tabsID, databaseBlockID}},
			textID: map[string]any{"id": textID, "type": "text", "properties": map[string]any{"title": []any{
				date(map[string]any{"type": "date", "start_date": "2026-06-05"}),
				[]any{" "},
				date(map[string]any{"type": "datetimerange", "start_date": "2026-06-06", "start_time": "09:30", "end_date": "2026-06-06", "end_time": "14:00"}),
				[]any{" "},
				[]any{"‣", []any{[]any{"u", unknownPersonID}}},
			}}},
			buttonID: map[string]any{"id": buttonID, "type": "button"},
			tabsID:   map[string]any{"id": tabsID, "type": "tab", "content": []string{tabID}},
			tabID:    map[string]any{"id": tabID, "type": "text"},
			databaseBlockID: map[string]any{
				"id":            databaseBlockID,
				"type":          "collection_view",
				"collection_id": databaseCollectionID,
				"view_ids":      viewIDs,
			},
			databaseRowID: map[string]any{"id": databaseRowID, "type": "page", "properties": map[string]any{
				"title": [][]string{{"회의"}},
				"due":   []any{date(map[string]any{"type": "date", "start_date": "2026-06-01"})},
				"done":  [][]string{{"Yes"}},
			}},
		},
		"collection": map[string]any{databaseCollectionID: map[string]any{
			"id": databaseCollectionID,
			"schema": map[string]any{
				"title": map[string]any{"name": "이름", "type": "title"},
				"due":   map[string]any{"name": "날짜", "type": "date"},
				"done":  map[string]any{"name": "완료", "type": "checkbox"},
			},
		}},
		"collection_view":  views,
		"collection_query": map[string]any{databaseCollectionID: replies},
	}
}

func TestRenderPageLocalizesDatesAndLabels(t *testing.T) {
	input := RenderInput{RecordMap: marshalRecordMapObject(t, localizedRecordMap()), PageID: databasePageID, T: korean}
	html, err := RenderPage(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<time datetime="2026-06-05">2026년 6월 5일</time>`,
		`<time datetime="2026-06-06T09:30">2026년 6월 6일 09:30 → 14:00</time>`,
		`<span class="notion-mention">@사용자</span>`,
		`>버튼</span>`,
		`>탭 1</`,
		`aria-label="데이터베이스 보기">`,
		`<span class="notion-tab-button__label">표</span>`,
		`<span class="notion-tab-button__label">리스트</span>`,
		`<span class="notion-tab-button__label">갤러리</span>`,
		`<span class="notion-tab-button__label">보드</span>`,
		`<span class="notion-tab-button__label">캘린더</span>`,
		`<span class="notion-tab-button__label">타임라인</span>`,
		`<span class="notion-tab-button__label">보기 7</span>`,
		`<div class="notion-collection-placeholder">지원하지 않는 보기입니다.</div>`,
		`aria-label="선택됨" checked>`,
		`<strong>이름 개수</strong> 1`,
		`<strong>날짜 가장 늦은 날짜</strong>`,
		`<strong>완료 선택됨 %</strong>`,
		`<span>6월 1일</span>`,
	} {
		assertContains(t, html, want)
	}
	for _, english := range []string{"Jun ", "@Person", ">Button", ">Tab ", ">Table<", ">View ", "Database view", "Checked", "Count"} {
		assertNotContains(t, html, english)
	}
}

func TestRenderPageLocalizesGroupHeadings(t *testing.T) {
	for _, tc := range []struct {
		name string
		view groupedView
		want string
	}{
		{
			name: "dates and rows without one",
			view: groupedView{
				viewType: "list", schemaType: "date",
				listed: []any{groupOf("date", dateGroup("month", "2026-06-01", "2026-06-30")), groupOf("date", dateGroup("day", "2026-07-03", "2026-07-04")), groupOf("date", nil)},
				rows:   map[string][]string{"results:date:2026-06-01": {"계획"}, "results:date:2026-07-03": {"초안"}, "results:date:uncategorized": {"생각"}},
			},
			want: "2026년 6월 1일 → 2026년 6월 30일 | 1 | 계획 | 2026년 7월 3일 | 1 | 초안 | 값 없음 | 1 | 생각",
		},
		{
			name: "checkboxes",
			view: groupedView{
				viewType: "list", schemaType: "checkbox",
				listed: []any{groupOf("checkbox", true), groupOf("checkbox", false)},
				rows:   map[string][]string{"results:checkbox:true": {"계획"}, "results:checkbox:false": {"초안"}},
			},
			want: "예 | 1 | 계획 | 아니요 | 1 | 초안",
		},
		{
			name: "status board",
			view: groupedView{
				viewType: "board", schemaType: "status",
				reported: []any{groupOf("status", nil)},
				rows:     map[string][]string{"results:status:uncategorized": {"생각"}},
			},
			want: "상태 없음 | 생각",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, tc.view.recordMap()), PageID: databasePageID, T: korean})
			if err != nil {
				t.Fatal(err)
			}
			if got := visibleText(page); got != tc.want {
				t.Fatalf("visible text = %q, want %q", got, tc.want)
			}
		})
	}
}

// A layout that is not one for time.Format would print the same date for every
// row, so it must not replace the English one.
func TestRenderPageIgnoresUnusableDateLayouts(t *testing.T) {
	raw := marshalRecordMapObject(t, localizedRecordMap())
	want, err := RenderPage(RenderInput{RecordMap: raw, PageID: databasePageID})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, want, "Jun 6, 2026 9:30 AM → 2:00 PM")
	for _, layout := range []string{"", "YYYY-MM-DD HH:mm", "2006년", "1월 15:04", "15:04", `<b>&"x`} {
		got, err := RenderPage(RenderInput{RecordMap: raw, PageID: databasePageID, T: func(key, fallback string) string {
			if strings.HasSuffix(key, "_layout") {
				return layout
			}
			return fallback
		}})
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("layout %q changed the page: %s", layout, got)
		}
	}
}

func TestRenderPageEscapesLocalizedLabels(t *testing.T) {
	personView := groupedView{
		viewType: "list", schemaType: "person",
		listed: []any{groupOf("person", personGroup(unknownPersonID)), groupOf("person", nil)},
		rows:   map[string][]string{"results:person:" + unknownPersonID: {"Plan"}, "results:person:uncategorized": {"Idea"}},
	}
	statusView := groupedView{
		viewType: "board", schemaType: "status",
		reported: []any{groupOf("status", nil)},
		rows:     map[string][]string{"results:status:uncategorized": {"Idea"}},
	}
	checkboxView := groupedView{
		viewType: "list", schemaType: "checkbox",
		rows: map[string][]string{"results:checkbox:true": {"Plan"}, "results:checkbox:false": {"Idea"}},
	}
	labels := map[string]bool{}
	for _, recordMap := range []map[string]any{localizedRecordMap(), personView.recordMap(), statusView.recordMap(), checkboxView.recordMap()} {
		page, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, recordMap), PageID: databasePageID, T: func(key, fallback string) string {
			labels[key] = true
			return `<b>&"` + key
		}})
		if err != nil {
			t.Fatal(err)
		}
		assertNotContains(t, page, "<b>")
		assertNotContains(t, page, `&"`)
	}
	for key := range koreanTexts {
		if !labels[key] {
			t.Errorf("no page asked for %s", key)
		}
	}
}

func TestLocalizerCanPositionEmptyGroupProperty(t *testing.T) {
	input := RenderInput{T: func(key, fallback string) string {
		if key == "notion.no_property" {
			return "{property} 없음"
		}
		return korean(key, fallback)
	}}
	g := collectionGroup{Label: noGroupValue, PropertyName: "분류"}
	if got := collectionGroupHeading(recordMap{}, g, input); got != "분류 없음" {
		t.Error(got)
	}
}

func TestWarningCountsAndLocalization(t *testing.T) {
	for _, tc := range []struct{ kind, key, singular, plural string }{
		{RenderWarningFetchErrors, "notion.warn_fetch", "1 fetch warning", "2 fetch warnings"},
		{RenderWarningAssetDownloadErrors, "notion.warn_asset_download", "1 asset download warning", "2 asset download warnings"},
	} {
		for i, want := range []string{tc.singular, tc.plural} {
			w := RenderWarning{Kind: tc.kind, Count: i + 1}
			if got := renderWarningText(w, RenderInput{}); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			loc := RenderInput{T: func(key, fallback string) string {
				if key != tc.key {
					t.Errorf("got key %q, want %q", key, tc.key)
				}
				return "건의 경고"
			}}
			if got := renderWarningText(w, loc); got != []string{"1 건의 경고", "2 건의 경고"}[i] {
				t.Errorf("localized warning = %q", got)
			}
		}
	}
}
