package notion

import (
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const groupedPersonID = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"

// groupedView is a database view that groups its rows by the property "group".
type groupedView struct {
	viewType   string
	schemaType string
	listed     []any               // groups the saved view lists
	reported   []any               // groups the query reply lists
	rows       map[string][]string // row titles by key of the query reply
	values     map[string]string   // "group" property by row title
}

func groupOf(valueType string, value any) map[string]any {
	group := map[string]any{"type": valueType}
	if value != nil {
		group["value"] = value
	}
	return map[string]any{"property": "group", "value": group}
}

func hiddenGroupOf(valueType string, value any) map[string]any {
	group := groupOf(valueType, value)
	group["hidden"] = true
	return group
}

func statusOption(name string) map[string]any {
	return map[string]any{"type": "by_option", "option": name}
}

func statusGroup(name string) map[string]any {
	return map[string]any{"type": "by_group", "group": name}
}

func personGroup(id string) map[string]any {
	return map[string]any{"id": id, "table": "notion_user"}
}

func dateGroup(unit string, start string, end string) map[string]any {
	return map[string]any{"type": unit, "range": map[string]any{"type": "daterange", "start_date": start, "end_date": end}}
}

// recordMap returns a page that holds only the view. Rows show only their title.
func (view groupedView) recordMap() map[string]any {
	blocks := map[string]any{
		databasePageID: map[string]any{"id": databasePageID, "type": "page", "content": []string{databaseBlockID}},
		databaseBlockID: map[string]any{
			"id":            databaseBlockID,
			"type":          "collection_view",
			"collection_id": databaseCollectionID,
			"view_ids":      []string{databaseListViewID},
			"format":        map[string]any{"hide_inline_collection_name": true},
		},
	}
	rowIDs := map[string]string{}
	reply := map[string]any{}
	for key, titles := range view.rows {
		ids := []string{}
		for _, title := range titles {
			if rowIDs[title] == "" {
				rowIDs[title] = fmt.Sprintf("%08d-0000-4000-8000-000000000000", len(rowIDs)+1)
				blocks[rowIDs[title]] = map[string]any{
					"id":   rowIDs[title],
					"type": "page",
					"properties": map[string]any{
						"title": [][]string{{title}},
						"group": [][]string{{view.values[title]}},
					},
				}
			}
			ids = append(ids, rowIDs[title])
		}
		reply[key] = map[string]any{"blockIds": ids}
	}
	groupBy, groups, replyKey := "collection_group_by", "collection_groups", view.viewType+"_groups"
	if view.viewType == "board" {
		groupBy, groups, replyKey = "board_columns_by", "board_columns", "board_columns"
	}
	if view.reported != nil {
		reply[replyKey] = map[string]any{"type": "groups", "results": view.reported}
	}
	return map[string]any{
		"block": blocks,
		"collection": map[string]any{databaseCollectionID: map[string]any{
			"id": databaseCollectionID,
			"schema": map[string]any{
				"title": map[string]any{"name": "Name", "type": "title"},
				"group": map[string]any{"name": "Group", "type": view.schemaType},
			},
		}},
		"collection_view": map[string]any{databaseListViewID: map[string]any{
			"id":   databaseListViewID,
			"type": view.viewType,
			"format": map[string]any{
				groupBy:                       map[string]any{"property": "group", "type": view.schemaType},
				groups:                        view.listed,
				view.viewType + "_properties": []any{map[string]any{"property": "title", "visible": true}},
			},
		}},
		"collection_query": map[string]any{databaseCollectionID: map[string]any{databaseListViewID: reply}},
		"notion_user":      map[string]any{groupedPersonID: map[string]any{"id": groupedPersonID, "name": "Ada"}},
	}
}

var htmlTags = regexp.MustCompile(`<[^>]*>`)

// visibleText returns the texts of a rendered page in reading order.
func visibleText(page string) string {
	texts := htmlTags.Split(page, -1)
	for i, text := range texts {
		texts[i] = strings.TrimSpace(html.UnescapeString(text))
	}
	return strings.Join(slices.DeleteFunc(texts, func(text string) bool { return text == "" }), " | ")
}

func TestRenderPageGroupsRowsByEveryKindOfValue(t *testing.T) {
	for _, tc := range []struct {
		name string
		view groupedView
		want string
	}{
		{
			name: "board by status group",
			view: groupedView{
				viewType: "board", schemaType: "status",
				listed:   []any{groupOf("status", statusGroup("To-do")), groupOf("status", statusGroup("In progress")), groupOf("status", statusGroup("Complete"))},
				reported: []any{groupOf("status", statusGroup("To-do")), groupOf("status", statusGroup("In progress")), groupOf("status", statusGroup("Complete"))},
				rows:     map[string][]string{"results:status:To-do": {"Plan", "Write"}, "results:status:In progress": {"Review"}, "results:status:Complete": {}},
			},
			want: "To-do | Plan | Write | In progress | Review | Complete",
		},
		{
			name: "board by status option",
			view: groupedView{
				viewType: "board", schemaType: "status",
				reported: []any{groupOf("status", statusOption("Not started")), groupOf("status", statusOption("Done")), groupOf("status", nil)},
				rows:     map[string][]string{"results:status:Not started": {"Plan"}, "results:status:Done": {"Ship"}, "results:status:uncategorized": {"Idea"}},
			},
			want: "Not started | Plan | Done | Ship | No status | Idea",
		},
		{
			name: "board by person",
			view: groupedView{
				viewType: "board", schemaType: "person",
				reported: []any{groupOf("person", personGroup(groupedPersonID)), groupOf("person", personGroup(unknownPersonID)), groupOf("person", nil)},
				rows: map[string][]string{
					"results:person:" + groupedPersonID: {"Plan"},
					"results:person:" + unknownPersonID: {"Write"},
					"results:person:uncategorized":      {"Idea"},
				},
			},
			want: "Ada | Plan | Person | Write | No value | Idea",
		},
		{
			name: "board with an option named like the group without a value",
			view: groupedView{
				viewType: "board", schemaType: "select",
				reported: []any{groupOf("select", "No value"), groupOf("select", nil)},
				rows:     map[string][]string{"results:select:No value": {"Named"}, "results:select:uncategorized": {"Empty"}},
			},
			want: "No value | Named | No status | Empty",
		},
		{
			name: "board with a column whose cards were not loaded",
			view: groupedView{
				viewType: "board", schemaType: "status",
				reported: []any{groupOf("status", statusOption("Done")), groupOf("status", statusOption("New"))},
				rows:     map[string][]string{"results:status:Done": {"Ship"}},
			},
			want: "Done | Ship",
		},
		{
			name: "board of a type that is not queried by group",
			view: groupedView{
				viewType: "board", schemaType: "relation",
				reported: []any{groupOf("relation", map[string]any{"id": databaseRowID, "table": "block"})},
				rows:     map[string][]string{"collection_group_results": {"Plan", "Write"}},
			},
			want: "Plan | Write",
		},
		{
			name: "list by person",
			view: groupedView{
				viewType: "list", schemaType: "person",
				listed: []any{groupOf("person", personGroup(groupedPersonID)), groupOf("person", personGroup(unknownPersonID)), groupOf("person", nil)},
				rows: map[string][]string{
					"results:person:" + groupedPersonID: {"Plan"},
					"results:person:" + unknownPersonID: {"Write"},
					"results:person:uncategorized":      {"Idea"},
				},
			},
			want: "Ada | 1 | Plan | Person | 1 | Write | No value | 1 | Idea",
		},
		{
			name: "list by month with a month that the view does not list",
			view: groupedView{
				viewType: "list", schemaType: "date",
				listed:   []any{groupOf("date", dateGroup("month", "2026-06-01", "2026-06-30"))},
				reported: []any{groupOf("date", dateGroup("month", "2026-06-01", "2026-06-30")), groupOf("date", dateGroup("month", "2026-07-01", "2026-07-31"))},
				rows:     map[string][]string{"results:date:2026-06-01": {"Plan"}, "results:date:2026-07-01": {"Write"}},
			},
			want: "Jun 1, 2026 → Jun 30, 2026 | 1 | Plan | Jul 1, 2026 → Jul 31, 2026 | 1 | Write",
		},
		{
			name: "list by day",
			view: groupedView{
				viewType: "list", schemaType: "date",
				listed: []any{groupOf("date", dateGroup("day", "2026-06-03", "2026-06-04"))},
				rows:   map[string][]string{"results:date:2026-06-03": {"Plan"}},
			},
			want: "Jun 3, 2026 | 1 | Plan",
		},
		{
			name: "list by checkbox",
			view: groupedView{
				viewType: "list", schemaType: "checkbox",
				listed: []any{groupOf("checkbox", true), groupOf("checkbox", false)},
				rows:   map[string][]string{"results:checkbox:true": {"Plan"}, "results:checkbox:false": {"Write"}},
			},
			want: "Yes | 1 | Plan | No | 1 | Write",
		},
		{
			name: "list by option with a colon",
			view: groupedView{
				viewType: "list", schemaType: "select",
				listed: []any{groupOf("select", "Phase: one")},
				rows:   map[string][]string{"results:select:Phase: one": {"Plan"}, "results:select:Phase: two": {"Write"}},
			},
			want: "Phase: one | 1 | Plan | Phase: two | 1 | Write",
		},
		{
			name: "list of a type that is not queried by group",
			view: groupedView{
				viewType: "list", schemaType: "created_time",
				listed: []any{groupOf("created_time", dateGroup("month", "2026-06-01", "2026-06-30"))},
				rows:   map[string][]string{"collection_group_results": {"Plan", "Write"}},
			},
			want: "Plan | Write",
		},
		{
			name: "list in an older snapshot, whose person groups hold the rows without a person",
			view: groupedView{
				viewType: "list", schemaType: "person",
				listed: []any{groupOf("person", personGroup(groupedPersonID)), groupOf("person", nil)},
				rows: map[string][]string{
					"results:person:map[id:" + groupedPersonID + " table:notion_user]": {"Idea"},
					"results:person:uncategorized":                                     {"Idea", "Note"},
				},
			},
			want: "No value | 2 | Idea | Note",
		},
		{
			name: "board in an older snapshot, whose status columns are empty",
			view: groupedView{
				viewType: "board", schemaType: "status",
				reported: []any{groupOf("status", statusGroup("To-do"))},
				rows:     map[string][]string{"results:status:map[group:To-do type:by_group]": {}},
			},
			want: "Database view",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, tc.view.recordMap()), PageID: databasePageID})
			if err != nil {
				t.Fatal(err)
			}
			if got := visibleText(page); got != tc.want {
				t.Fatalf("visible text = %q, want %q", got, tc.want)
			}
		})
	}
}

// Rows of a group that the author hid must stay off the page, whether or not
// the query reply repeats that the group is hidden.
func TestRenderPageKeepsHiddenGroupsHidden(t *testing.T) {
	done, archived := statusOption("Done"), statusOption("Archived")
	rows := map[string][]string{"results:status:Done": {"Ship"}, "results:status:Archived": {"Secret"}}
	for _, tc := range []struct {
		name string
		view groupedView
		want string
	}{
		{
			name: "board column that the reply calls visible",
			view: groupedView{
				viewType: "board", schemaType: "status", rows: rows,
				listed:   []any{groupOf("status", done), hiddenGroupOf("status", archived)},
				reported: []any{groupOf("status", done), groupOf("status", archived)},
			},
			want: "Done | Ship",
		},
		{
			name: "board column that the reply does not list",
			view: groupedView{
				viewType: "board", schemaType: "status", rows: rows,
				listed:   []any{groupOf("status", done), hiddenGroupOf("status", archived)},
				reported: []any{groupOf("status", done)},
			},
			want: "Done | Ship",
		},
		{
			name: "board column that only the reply hides",
			view: groupedView{
				viewType: "board", schemaType: "status", rows: rows,
				reported: []any{groupOf("status", done), hiddenGroupOf("status", archived)},
			},
			want: "Done | Ship",
		},
		{
			name: "board column hidden before its property became a status",
			view: groupedView{
				viewType: "board", schemaType: "status", rows: rows,
				listed:   []any{hiddenGroupOf("select", "Archived")},
				reported: []any{groupOf("status", done), groupOf("status", archived)},
			},
			want: "Done | Ship",
		},
		{
			name: "board column shown again after its property became a status",
			view: groupedView{
				viewType: "board", schemaType: "status", rows: rows,
				listed:   []any{hiddenGroupOf("select", "Done"), groupOf("status", done), hiddenGroupOf("status", archived)},
				reported: []any{groupOf("status", done), groupOf("status", archived)},
			},
			want: "Done | Ship",
		},
		{
			name: "list group by status option",
			view: groupedView{
				viewType: "list", schemaType: "status", rows: rows,
				listed: []any{groupOf("status", done), hiddenGroupOf("status", archived)},
			},
			want: "Done | 1 | Ship",
		},
		{
			name: "list group by status group",
			view: groupedView{
				viewType: "list", schemaType: "status",
				listed: []any{groupOf("status", statusGroup("To-do")), hiddenGroupOf("status", statusGroup("Complete"))},
				rows:   map[string][]string{"results:status:To-do": {"Plan"}, "results:status:Complete": {"Secret"}},
			},
			want: "To-do | 1 | Plan",
		},
		{
			name: "list group of a person",
			view: groupedView{
				viewType: "list", schemaType: "person",
				listed: []any{groupOf("person", personGroup(groupedPersonID)), hiddenGroupOf("person", personGroup(unknownPersonID))},
				rows:   map[string][]string{"results:person:" + groupedPersonID: {"Plan"}, "results:person:" + unknownPersonID: {"Secret"}},
			},
			want: "Ada | 1 | Plan",
		},
		{
			name: "list group of a month",
			view: groupedView{
				viewType: "list", schemaType: "date",
				listed: []any{groupOf("date", dateGroup("month", "2026-06-01", "2026-06-30")), hiddenGroupOf("date", dateGroup("month", "2026-07-01", "2026-07-31"))},
				rows:   map[string][]string{"results:date:2026-06-01": {"Plan"}, "results:date:2026-07-01": {"Secret"}},
			},
			want: "Jun 1, 2026 → Jun 30, 2026 | 1 | Plan",
		},
		{
			name: "list group of unchecked rows that arrive ungrouped",
			view: groupedView{
				viewType: "list", schemaType: "checkbox",
				listed: []any{groupOf("checkbox", true), hiddenGroupOf("checkbox", false)},
				rows:   map[string][]string{"collection_group_results": {"Plan", "Secret"}},
				values: map[string]string{"Plan": "Yes", "Secret": "No"},
			},
			want: "Yes | 1 | Plan",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := RenderPage(RenderInput{RecordMap: marshalRecordMapObject(t, tc.view.recordMap()), PageID: databasePageID})
			if err != nil {
				t.Fatal(err)
			}
			if got := visibleText(page); got != tc.want {
				t.Fatalf("visible text = %q, want %q", got, tc.want)
			}
		})
	}
}
