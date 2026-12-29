package notion

import (
	"testing"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

func TestRoleSpelling(t *testing.T) {
	for role, denied := range map[string]bool{" none ": true, "NONE": true, "\tNoNe\n": true, "": false, "unknown": false, "none-other": false} {
		value := map[string]any{"role": role, "id": "item", "type": "page", "name": "item"}
		if closed := notionrecordmap.Unbox(map[string]any{"role": role, "value": value}) == nil; closed != denied {
			t.Errorf("envelope %q closed=%v", role, closed)
		}
		table := map[string]any{"item": value}
		raw := marshalRecordMapObject(t, map[string]any{"block": table, "collection": table, "collection_view": table, "notion_user": table})
		rm, err := parseRecordMap(raw, DefaultMaxRecordMapBytes)
		if err != nil {
			t.Fatal(err)
		}
		if (len(rm.Block) == 0) != denied || (len(rm.Collection) == 0) != denied || (rm.CollectionView["item"].Role == "none") != denied || (len(rm.NotionUser) == 0) != denied {
			t.Errorf("role %q, expected denied=%v", role, denied)
		}
	}
}

func TestDeniedRecordAliases(t *testing.T) {
	const id = "abcdef01-2345-6789-abcd-ef0123456789"
	for _, alias := range []string{"abcdef0123456789abcdef0123456789", "ABCDEF01-2345-6789-ABCD-EF0123456789", "ABCDEF0123456789ABCDEF0123456789"} {
		for _, denied := range []string{alias, id} {
			other := id
			if denied == id {
				other = alias
			}
			table := map[string]any{denied: map[string]any{"role": "none"}, other: map[string]any{"id": id, "type": "page", "name": "private"}}
			raw := marshalRecordMapObject(t, map[string]any{"block": table, "collection": table, "collection_view": table, "notion_user": table, "automation": table, "automation_action": table, "collection_query": map[string]any{id: map[string]any{id: map[string]any{}}, "other": map[string]any{id: map[string]any{}}}})
			rm, err := parseRecordMap(raw, DefaultMaxRecordMapBytes)
			if err != nil {
				t.Fatal(err)
			}
			if !rm.deniedBlocks[id] || len(rm.Block)+len(rm.Collection)+len(rm.NotionUser)+len(rm.Automation)+len(rm.AutomationAction) != 0 || len(rm.CollectionView) != 1 || rm.CollectionView[id].Role != "none" || rm.CollectionQuery[id] != nil || len(rm.CollectionQuery["other"]) > 0 {
				t.Errorf("denial under %q left data under %q", denied, other)
			}
		}
	}
}
