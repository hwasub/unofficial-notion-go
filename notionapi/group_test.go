package notionapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func TestGroupedBlockResults(t *testing.T) {
	tests := []struct {
		kind          string
		payload       any
		bucket, label string
	}{
		{"title", map[string]any{"type": "alphabet_prefix", "value": "A"}, "A", "A"},
		{"status", map[string]any{"type": "by_group", "group": "To-do"}, "by_group-To-do", "To-do"},
		{"status", map[string]any{"type": "by_option", "option": "Done"}, "by_option-Done", "Done"},
		{"formula", map[string]any{"type": "text", "value": map[string]any{"type": "exact", "value": "Part: 1"}}, "text:Part: 1", "Part: 1"},
		{"formula", map[string]any{"type": "text"}, "text:uncategorized", "uncategorized"},
		{"date", map[string]any{"range": map[string]any{"start_date": "2026-01-01"}}, "2026-01-01", "2026-01-01"},
		{"created_time", map[string]any{"type": "today"}, "today", "today"},
		{"date", map[string]any{"type": "yesterday"}, "yesterday", "yesterday"},
		{"created_by", map[string]any{"id": "user"}, "user", "user"},
		{"rollup", map[string]any{"value": "Open"}, "Open", "Open"},
		{"select", "Uncategorized", "Uncategorized", "Uncategorized"},
		{"relation", map[string]any{"id": "page"}, "page", "page"},
		{"person", map[string]any{"id": "user"}, "user", "user"},
		{"checkbox", false, "uncategorized", "false"},
		{"checkbox", true, "true", "true"},
		{"select", nil, "uncategorized", "uncategorized"},
	}
	for _, tc := range tests {
		t.Run(tc.kind+"/"+tc.bucket, func(t *testing.T) {
			group := groupEntry(tc.kind, tc.payload)
			hidden := groupEntry("select", "Hidden")
			hidden["visible"] = false
			index := map[string]any{"results": []any{group, hidden}, "blockResults": map[string]any{
				tc.kind + ":" + tc.bucket: map[string]any{"blockIds": []any{"row"}, "hasMore": true},
			}}
			results := map[string]any{"table_groups": index}
			if !storeGroupRows(results, "table_groups") || index["blockResults"] != nil || len(results) != 2 {
				t.Fatalf("unexpected conversion: %v", results)
			}
			key := "results:" + tc.kind + ":" + tc.label
			if !reflect.DeepEqual(results[key], map[string]any{"type": "results", "blockIds": []any{"row"}, "hasMore": true}) {
				t.Errorf("%s = %v", key, results[key])
			}
		})
	}
}

func TestGroupedRequestFallbackAndLimits(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"400", []string{"groups", "legacy", "legacy"}},
		{"missing bucket", []string{"groups", "legacy", "legacy"}},
		{"missing row list", []string{"groups", "legacy", "legacy"}},
		{"no space", []string{"legacy", "legacy"}},
		{"more rows", []string{"groups", "groups"}},
		{"more groups", []string{"groups", "groups"}},
		{"forbidden", []string{"groups"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			group := groupEntry("select", "Ready")
			view := groupedBoard(group)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
				red := notionrecordmap.AsMap(reducers["board_columns"])
				query := notionrecordmap.AsMap(red["blockResults"])
				more := red["limit"] == 999.0
				rows := map[string]any{"blockIds": []any{"row"}, "hasMore": more}
				report := map[string]any{"type": "groups", "results": []any{group}}
				results := map[string]any{"board_columns": report}
				if query != nil {
					calls = append(calls, "groups")
					if len(reducers) != 1 || query["type"] != "independent" || query["defaultLimit"] != red["limit"] || query["loadContentCover"] != true || notionrecordmap.AsMap(query["groupOverrides"]) == nil {
						t.Errorf("reducers = %v", reducers)
					}
					for _, key := range []string{"source", "collectionView"} {
						if notionrecordmap.AsMap(body[key])["spaceId"] != "space" {
							t.Errorf("space missing from %s", key)
						}
					}
					buckets := map[string]any{"select:Ready": rows}
					report["blockResults"] = buckets
					switch tc.name {
					case "400":
						w.WriteHeader(http.StatusBadRequest)
						return
					case "forbidden":
						w.WriteHeader(http.StatusForbidden)
						return
					case "missing bucket":
						delete(buckets, "select:Ready")
					case "missing row list":
						delete(rows, "blockIds")
					case "more groups":
						report["hasMore"] = more
						rows["hasMore"] = false
					}
				} else {
					calls = append(calls, "legacy")
					if reducers["results:select:Ready"] == nil || reducers["board:select:Ready"] == nil {
						t.Errorf("legacy reducers = %v", reducers)
					}
					results["results:select:Ready"] = rows
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"reducerResults": results}})
			}))
			defer server.Close()
			opts := CollectionOptions{SpaceID: "space", Limit: 1200, LoadContentCover: true}
			if tc.name == "no space" {
				opts.SpaceID = ""
			}
			_, err := New(WithAPIBaseURL(server.URL)).GetCollectionData(context.Background(), "db", "view", view, opts)
			if (err != nil) != (tc.name == "forbidden") || !reflect.DeepEqual(calls, tc.want) {
				t.Fatalf("calls %v, want %v, err %v", calls, tc.want, err)
			}
		})
	}
}

func TestGetCollectionDataCorrectsStaleGroupType(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"current", []string{"status"}},
		{"page schema", []string{"formula"}},
		{"listed", []string{"select", "status"}},
		{"reported", []string{"select", "status"}},
		{"group", []string{"select", "status"}},
		{"legacy", []string{"select", "status", "legacy"}},
		{"incomplete", []string{"select", "status", "legacy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, kind, field := "option", "by_option", "option"
			if tc.name == "group" {
				mode, kind, field = "group", "by_group", "group"
			}
			group := groupEntry("status", map[string]any{"type": kind, field: "Ready"})
			view := groupedBoard(group)
			if tc.name == "reported" {
				view = groupedBoard()
			}
			by := notionrecordmap.AsMap(notionrecordmap.AsMap(view["format"])["board_columns_by"])
			by["type"] = tc.want[0]
			if mode == "group" || tc.name == "current" {
				by["groupBy"] = mode
			}
			view["space_id"] = "space"
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				reducers := notionrecordmap.AsMap(notionrecordmap.AsMap(body["loader"])["reducers"])
				index := notionrecordmap.AsMap(reducers["board_columns"])
				request := notionrecordmap.AsMap(index["groupBy"])
				typ := notionrecordmap.StringValue(request["type"])
				rows := map[string]any{"blockIds": []any{"row"}}
				report := map[string]any{"results": []any{group}}
				results := map[string]any{"board_columns": report}
				switch {
				case index["blockResults"] == nil:
					typ = "legacy"
					if reducers["results:status:Ready"] == nil || request["type"] != by["type"] {
						t.Error("missing legacy reducer")
					}
					if tc.name != "incomplete" {
						results["results:status:Ready"] = rows
					}
				case typ == "select":
					report["results"] = []any{groupEntry("status", nil)}
					if tc.name == "listed" {
						report["results"] = []any{}
					}
					report["blockResults"] = map[string]any{"status:uncategorized": map[string]any{"blockIds": []any{}}}
				default:
					if typ == "status" && request["groupBy"] != mode {
						t.Errorf("groupBy = %v, want %s", request, mode)
					}
					if tc.name == "legacy" || tc.name == "incomplete" {
						rows["blockIds"] = []any{}
					}
					report["blockResults"] = map[string]any{"status:" + kind + "-Ready": rows}
				}
				calls = append(calls, typ)
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"reducerResults": results}})
			}))
			defer server.Close()
			client := New(WithAPIBaseURL(server.URL))
			var data map[string]any
			var err error
			if tc.name == "page schema" {
				instances := []collectionInstance{{CollectionID: "db", ViewID: "view", View: view, QueryView: view}}
				result := client.fetchCollections(t.Context(), instances, PageOptions{})[0]
				data, err = result.Data, result.Err
			} else {
				data, err = client.GetCollectionData(t.Context(), "db", "view", view, CollectionOptions{})
			}
			if !reflect.DeepEqual(calls, tc.want) || by["type"] != tc.want[0] {
				t.Fatalf("calls %v, saved settings %v", calls, by)
			}
			if tc.name == "incomplete" {
				if err == nil {
					t.Fatal("missing rows accepted")
				}
				return
			}
			results := notionrecordmap.AsMap(notionrecordmap.AsMap(data["result"])["reducerResults"])
			if err != nil || !reflect.DeepEqual(notionrecordmap.AsMap(results["results:status:Ready"])["blockIds"], []any{"row"}) {
				t.Fatalf("rows %v, error %v", results, err)
			}
		})
	}
}

func TestOriginalViewFallbackRequests(t *testing.T) {
	type obj = map[string]any
	flat := obj{"type": "results", "limit": 999.0, "loadContentCover": true}
	index := func(by any, groups ...any) obj {
		return obj{"type": "groups", "version": "v2", "groupBy": by, "groupSortPreference": append([]any{}, groups...), "limit": 999.0}
	}
	check := func(name string, view obj, want obj, space string) {
		t.Run(name, func(t *testing.T) {
			loader := obj{"type": "reducer", "searchQuery": "", "userTimeZone": "UTC", "filter": obj{"filters": []any{}, "operator": "and"}, "sort": []any{}, "reducers": want}
			if view["query2"] != nil {
				loader["group_by"] = "prop"
			}
			expected := obj{"collection": obj{"id": "db"}, "collectionView": obj{"id": "view"}, "source": obj{"type": "collection", "id": "db"}, "loader": loader}
			calls := 0
			client := referenceServer(t, func(_ string, body obj, _ *http.Request) (int, any) {
				calls++
				if space != "" && calls == 1 {
					return http.StatusBadRequest, nil
				}
				if !reflect.DeepEqual(body, expected) {
					t.Errorf("request = %#v, want %#v", body, expected)
				}
				return 200, obj{"result": obj{"reducerResults": obj{}}}
			})
			_, err := client.GetCollectionData(t.Context(), "db", "view", view, CollectionOptions{UserTimeZone: "UTC", SpaceID: space})
			if err != nil || space == "" && calls != 1 || space != "" && calls != 2 {
				t.Fatalf("%d calls, %v", calls, err)
			}
		})
	}
	for _, typ := range []string{"formula", "date", "person", "status"} {
		view := obj{"type": "board", "query2": obj{"group_by": "prop"}, "format": obj{"board_groups2": []any{groupEntry(typ, nil)}}}
		check("query2 "+typ, view, obj{"collection_group_results": flat}, "space")
	}
	check("listed only", obj{"type": "board", "format": obj{"board_columns": []any{groupEntry("select", "A")}}}, obj{"collection_group_results": flat}, "space")
	check("board_groups2", obj{"type": "board", "format": obj{"board_columns_by": "prop", "board_groups2": []any{groupEntry("select", "A")}}}, obj{"collection_group_results": flat, "board_columns": index("prop")}, "space")
	for _, typ := range []string{"created_by", "rollup", "date"} {
		by := obj{"type": typ, "property": "prop"}
		value := obj{"id": "one"}
		if typ == "date" {
			by["groupBy"] = "relative"
			value = obj{"type": "today"}
		}
		visible, hidden := groupEntry(typ, value), groupEntry(typ, nil)
		hidden["hidden"] = true
		view := func(groups ...any) obj {
			return obj{"type": "table", "format": obj{"collection_group_by": by, "collection_groups": groups}}
		}
		check(typ, view(visible), obj{"collection_group_results": flat}, "space")
		check(typ+" hidden", view(visible, hidden), obj{"table_groups": index(by, visible, hidden)}, "space")
	}
	by := obj{"type": "select", "property": "prop"}
	column := groupEntry("status", obj{"type": "by_option", "option": "Ready"})
	view := obj{"type": "board", "format": obj{"board_columns_by": by, "board_columns": []any{column}}}
	filter := obj{"operator": "and", "filters": []any{obj{"property": "prop", "filter": obj{"operator": "status_is", "value": obj{"type": "is_option", "value": "Ready"}}}}}
	want := obj{"board_columns": index(by, column), "board:status:Ready": obj{"type": "aggregation", "aggregation": obj{"aggregator": "count"}, "filter": filter}, "results:status:Ready": obj{"type": "results", "filter": filter, "limit": 999.0}}
	check("stale type", view, want, "space")
	check("no space", view, want, "")
}
