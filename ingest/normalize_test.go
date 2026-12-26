package ingest

import (
	"context"
	"reflect"
	"testing"
)

func TestNormalizeRecordMapScrubsPrivateMetadata(t *testing.T) {
	pageID := "1ad6e61c-f824-80c9-a6c4-d251043457d3"
	childID := "878d7114-b59d-453e-adbb-d56faf9c66d4"
	normalized := NormalizeRecordMap(map[string]any{
		"block": map[string]any{
			"1ad6e61cf82480c9a6c4d251043457d3": map[string]any{
				"value": map[string]any{
					"value": map[string]any{
						"id":            pageID,
						"type":          "page",
						"properties":    map[string]any{"title": []any{[]any{"Root"}}},
						"content":       []any{childID},
						"permissions":   []any{map[string]any{"role": "reader"}},
						"created_by_id": "user-id",
					},
				},
			},
			"878d7114b59d453eadbbd56faf9c66d4": map[string]any{
				"value": map[string]any{
					"id":           childID,
					"type":         "page",
					"parent_id":    pageID,
					"parent_table": "block",
					"properties":   map[string]any{"title": []any{[]any{"Child"}}},
				},
			},
		},
	})
	root := normalized.Block[pageID]
	if root["permissions"] != nil || root["created_by_id"] != nil {
		t.Fatalf("private metadata was not scrubbed: %#v", root)
	}
	if title := GetTitle(root); title != "Root" {
		t.Fatalf("GetTitle = %q", title)
	}
	links := SubpageLinks(normalized, pageID)
	want := []SubpageLink{{PageID: childID, Title: "Child"}}
	if !reflect.DeepEqual(links, want) {
		t.Fatalf("SubpageLinks = %#v, want %#v", links, want)
	}
}

func TestNormalizeRecordMapKeepsOnlyUserNames(t *testing.T) {
	userID := "3a828f9b-5a82-4ecc-9fa9-a2c27700797c"
	normalized := NormalizeRecordMap(map[string]any{
		"notion_user": map[string]any{
			"3a828f9b5a824ecc9fa9a2c27700797c": map[string]any{"value": map[string]any{"value": map[string]any{
				"id":                   userID,
				"name":                 "  Mina Park  ",
				"email":                "mina@example.com",
				"profile_photo":        "https://s3-us-west-2.amazonaws.com/public.notion-static.com/photo.png",
				"onboarding_completed": true,
				"version":              12,
			}, "role": "reader"}},
			"44444444-4444-4444-4444-444444444444": map[string]any{"value": map[string]any{"id": "44444444-4444-4444-4444-444444444444", "email": "nameless@example.com"}},
		},
	})
	want := map[string]map[string]any{userID: {"id": userID, "name": "Mina Park"}}
	if !reflect.DeepEqual(normalized.NotionUser, want) {
		t.Fatalf("notion_user = %#v, want %#v", normalized.NotionUser, want)
	}
	if empty := NormalizeRecordMap(map[string]any{}); empty.NotionUser != nil {
		t.Fatalf("notion_user without users = %#v, want nil so the wire field is omitted", empty.NotionUser)
	}
}

func TestNormalizeRecordMapKeepsOnlySafeAutomationData(t *testing.T) {
	automationID := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	actionID := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	normalized := NormalizeRecordMap(map[string]any{
		"automation": map[string]any{
			automationID: map[string]any{
				"value": map[string]any{
					"value": map[string]any{
						"id":         automationID,
						"action_ids": []any{actionID},
						"properties": map[string]any{"name": "Open docs", "icon": "link", "secret": "drop"},
						"permissions": []any{
							map[string]any{"role": "reader"},
						},
					},
				},
			},
		},
		"automation_action": map[string]any{
			actionID: map[string]any{
				"value": map[string]any{
					"value": map[string]any{
						"id":   actionID,
						"type": "open_page",
						"config": map[string]any{
							"target":        map[string]any{"type": "url", "url": "https://example.com/docs"},
							"customHeaders": []any{map[string]any{"key": "Authorization", "value": "secret"}},
						},
					},
				},
			},
		},
	})
	if got := normalized.Automation[automationID]["properties"]; !reflect.DeepEqual(got, map[string]any{"name": "Open docs", "icon": "link"}) {
		t.Fatalf("automation properties = %#v", got)
	}
	wantAction := map[string]any{
		"id":   actionID,
		"type": "open_page",
		"config": map[string]any{
			"target": map[string]any{"type": "url", "url": "https://example.com/docs"},
		},
	}
	if !reflect.DeepEqual(normalized.AutomationAction[actionID], wantAction) {
		t.Fatalf("automation action = %#v", normalized.AutomationAction[actionID])
	}
}

func TestNormalizeRecordMapNormalizesSignedURLRoleKeys(t *testing.T) {
	blockID := "cccccccc-cccc-cccc-cccc-cccccccccccc"
	normalized := NormalizeRecordMap(map[string]any{
		"signed_urls": map[string]any{
			"CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC:icon": "https://file.notion.so/icon.png?signature=test",
			"https://file.notion.so/source.png":     "https://file.notion.so/source.png?signature=test",
		},
	})
	if got := normalized.SignedURLs[blockID+":icon"]; got == "" {
		t.Fatalf("role signed URL key was not normalized: %#v", normalized.SignedURLs)
	}
	if got := normalized.SignedURLs["https://file.notion.so/source.png"]; got == "" {
		t.Fatalf("source signed URL key was not preserved: %#v", normalized.SignedURLs)
	}
}

func TestFetchSnapshotNamesDatabasesByTheirCollection(t *testing.T) {
	pointer := map[string]any{"collection_pointer": map[string]any{"id": databaseID}}
	leftover := map[string]any{"title": []any{[]any{"Leftover"}}}
	named := []any{[]any{"Reading "}, []any{"list", []any{[]any{"b"}}}}
	tests := []struct {
		name string
		root map[string]any
		want string
	}{
		{"full page", map[string]any{"type": "collection_view_page", "collection_id": databaseID}, "Reading list"},
		{"leftover title", map[string]any{"type": "collection_view_page", "format": pointer, "properties": leftover}, "Reading list"},
		{"inline database", map[string]any{"type": "collection_view", "collection_id": databaseID}, "Reading list"},
		{"collection named by the view", map[string]any{"type": "collection_view", "view_ids": []any{databaseViewID}}, "Reading list"},
		{"unknown collection", map[string]any{"type": "collection_view_page", "collection_id": "missing", "properties": leftover}, "Leftover"},
		{"ordinary page", map[string]any{"type": "page", "properties": leftover}, "Leftover"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.root["id"] = databasePageID
			page := recordMap([2]any{databasePageID, boxed(tc.root)})
			page["collection"] = map[string]any{databaseID: boxed(map[string]any{"id": databaseID, "name": named})}
			page["collection_view"] = map[string]any{databaseViewID: boxed(map[string]any{"id": databaseViewID, "format": pointer})}
			client := &fakePageClient{getPageRecordMap: page}
			snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: databasePageID}, testLimits(), FetchOptions{Client: client, Now: fixedNow})
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.Page.Title != tc.want {
				t.Fatalf("title = %q, want %q", snapshot.Page.Title, tc.want)
			}
		})
	}
}

func TestFetchSnapshotWritesOutMentionsInTheTitle(t *testing.T) {
	const (
		userID    = "3a828f9b-5a82-4ecc-9fa9-a2c27700797c"
		roadmapID = "878d7114-b59d-453e-adbb-d56faf9c66d4"
		missingID = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	)
	title := func(kind string, target any) []any {
		return []any{[]any{"Notes "}, []any{"‣", []any{[]any{"b"}, []any{kind, target}}}, []any{" (draft)"}}
	}
	tests := []struct {
		name  string
		title []any
		want  string
	}{
		{"date", title("d", map[string]any{"type": "date", "start_date": "2026-12-24"}), "Notes 2026-12-24 (draft)"},
		{"days", title("d", map[string]any{"type": "daterange", "start_date": "2026-12-24", "end_date": "2026-12-26"}), "Notes 2026-12-24 → 2026-12-26 (draft)"},
		{"hours", title("d", map[string]any{"type": "datetimerange", "start_date": "2026-12-24", "start_time": "09:00", "end_date": "2026-12-24", "end_time": "10:00"}), "Notes 2026-12-24 09:00 → 10:00 (draft)"},
		{"person", title("u", userID), "Notes Mina Park (draft)"},
		{"page", title("p", roadmapID), "Notes Roadmap (draft)"},
		{"page that mentions this page", title("p", databaseBlockID), "Notes See also (draft)"},
		{"link", title("lm", map[string]any{"href": "https://example.com/report", "title": "Example report"}), "Notes Example report (draft)"},
		{"missing person", title("u", missingID), "Notes  (draft)"},
		{"missing page", title("p", missingID), "Notes  (draft)"},
		{"other mention", title("ce", missingID), "Notes  (draft)"},
		{"typed character", []any{[]any{"‣ Notes "}, []any{"‣", []any{[]any{"b"}}}}, "‣ Notes ‣"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			page := recordMap(pageBlock(roadmapID, "Roadmap", nil),
				[2]any{databasePageID, boxed(map[string]any{"id": databasePageID, "type": "page", "properties": map[string]any{"title": tc.title}})},
				[2]any{databaseBlockID, boxed(map[string]any{"id": databaseBlockID, "type": "page", "properties": map[string]any{
					"title": []any{[]any{"See also "}, []any{"‣", []any{[]any{"p", databasePageID}}}},
				}})})
			page["notion_user"] = map[string]any{userID: boxed(map[string]any{"id": userID, "name": "Mina Park"})}
			client := &fakePageClient{getPageRecordMap: page}
			snapshot, err := FetchSnapshot(context.Background(), FetchRequest{PageID: databasePageID}, testLimits(), FetchOptions{Client: client, Now: fixedNow})
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.Page.Title != tc.want {
				t.Fatalf("title = %q, want %q", snapshot.Page.Title, tc.want)
			}
		})
	}
}

func TestPageTitleSkipsMalformedTextSegments(t *testing.T) {
	title := []any{[]any{"Reports "}, []any{map[string]any{"private": "unrelated"}}, map[string]any{"private": "unrelated"}, []any{"and notes"}}
	page := map[string]any{"type": "page", "properties": map[string]any{"title": title}}
	if got := pageTitle(NormalizedRecordMap{}, page); got != "Reports and notes" {
		t.Fatalf("title=%q", got)
	}
	if got := GetTitle(page); got != "Reports and notes" {
		t.Fatalf("GetTitle=%q", got)
	}
}
