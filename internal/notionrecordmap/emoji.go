package notionrecordmap

import (
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionid"
)

// EmojiReferences maps visible custom emoji IDs to the workspace required
// for record lookup. The workspace may be empty for an already loaded emoji.
func EmojiReferences(rm map[string]any) map[string]string {
	refs := map[string]string{}
	add := func(id, space string) {
		if id == "" {
			return
		}
		id = notionid.NormalizeBlockID(id)
		if known, ok := refs[id]; !ok || space != "" && (known == "" || space < known) {
			refs[id] = space
		}
	}
	for _, raw := range AsMap(rm["block"]) {
		block := GetBlockValue(raw)
		for _, visual := range Visuals(rm, block) {
			if path, ok := strings.CutPrefix(visual.Source, "notion://custom_emoji/"); ok {
				space, id, ok := strings.Cut(path, "/")
				if ok && !strings.Contains(id, "/") {
					add(notionid.Short(id), notionid.Short(space))
				}
			}
		}
		space := IDValue(block["space_id"])
		for _, value := range AsMap(block["properties"]) {
			for _, part := range AsSlice(value) {
				text := AsSlice(part)
				if len(text) < 2 {
					continue
				}
				for _, rawDecoration := range AsSlice(text[1]) {
					d := AsSlice(rawDecoration)
					if len(d) > 1 && d[0] == "ce" {
						add(IDValue(d[1]), space)
					}
				}
			}
		}
	}
	return refs
}
