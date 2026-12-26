package notion

import "testing"

// "/%20" is a path that is not empty and has no segments.
func TestMapsAddressesWithoutPathSegmentsAreNotEmbedded(t *testing.T) {
	const rootID, embedID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	for _, source := range []string{
		"https://maps.google.com/%20",
		"https://maps.google.com/%20?q=x",
		"http://MAPS.GOOGLE.COM:443/%09%20/",
		"https://maps.google.com/%20/%20",
	} {
		for _, blockType := range []string{"embed", "maps", "video", "drive", "external_object_instance"} {
			recordMap := marshalRecordMap(t, map[string]any{
				rootID:  map[string]any{"id": rootID, "type": "page", "content": []string{embedID}},
				embedID: map[string]any{"id": embedID, "type": blockType, "properties": map[string]any{"source": [][]any{{source}}}},
			})
			out, err := RenderPage(RenderInput{RecordMap: recordMap, PageID: rootID})
			if err != nil {
				t.Errorf("%s block with source %q: %v", blockType, source, err)
			}
			assertNotContains(t, out, "<iframe")
		}
	}
}
