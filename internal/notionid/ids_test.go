package notionid

import "testing"

func TestParsePageID(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"compact", "1ad6e61cf82480c9a6c4d251043457d3", "1ad6e61c-f824-80c9-a6c4-d251043457d3"},
		{"hyphenated", "1AD6E61C-F824-80C9-A6C4-D251043457D3", "1ad6e61c-f824-80c9-a6c4-d251043457d3"},
		{"url last id", "https://example.notion.site/Parent-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/Child-1ad6e61cf82480c9a6c4d251043457d3", "1ad6e61c-f824-80c9-a6c4-d251043457d3"},
		{"query contains ID", "https://notion.so?foo=1ad6e61cf82480c9a6c4d251043457d3", ""},
		{"fragment contains ID", "#1ad6e61cf82480c9a6c4d251043457d3", ""},
		{"malformed UUID groups", "1ad6-e61cf82480c9a6c4d251043457d3", ""},
		{"invalid", "foo", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParsePageID(tt.in); got != tt.want {
				t.Fatalf("ParsePageID(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// Fixtures and expected values from react-notion-x dd4c891, packages/notion-utils/src/parse-page-id.test.ts and its snapshot.
func TestReactNotionXPageIDGoldens(t *testing.T) {
	success := []struct{ input, uuid, compact string }{
		{"267c0d1f1df8457f9b5c8f7efca16d83", "267c0d1f-1df8-457f-9b5c-8f7efca16d83", "267c0d1f1df8457f9b5c8f7efca16d83"},
		{"Twitter-Automation-Tool-267c0d1f1df8457f9b5c8f7efca16d83", "267c0d1f-1df8-457f-9b5c-8f7efca16d83", "267c0d1f1df8457f9b5c8f7efca16d83"},
		{"www.notion.so/saasifysh/Twitter-Automation-Tool-267c0d1f1df8457f9b5c8f7efca16d83", "267c0d1f-1df8-457f-9b5c-8f7efca16d83", "267c0d1f1df8457f9b5c8f7efca16d83"},
		{"www.notion.so/saasifysh/Twitter-Automation-Tool-267c0d1f1df8457f9b5c8f7efca16d83?foo=bar&bar=foo", "267c0d1f-1df8-457f-9b5c-8f7efca16d83", "267c0d1f1df8457f9b5c8f7efca16d83"},
		{"https://www.notion.so/saasifysh/Standalone-Notion-Hosting-717a3608b1874cc5bafb5b9680b53395", "717a3608-b187-4cc5-bafb-5b9680b53395", "717a3608b1874cc5bafb5b9680b53395"},
		{"Standalone-Notion-Hosting-717a3608b1874cc5bafb5b9680b53395", "717a3608-b187-4cc5-bafb-5b9680b53395", "717a3608b1874cc5bafb5b9680b53395"},
		{"Standalone-Notion-Hosting-717a3608b1874cc5bafb5b9680b53395?foo", "717a3608-b187-4cc5-bafb-5b9680b53395", "717a3608b1874cc5bafb5b9680b53395"},
		{"-717a3608b1874cc5bafb5b9680b53395", "717a3608-b187-4cc5-bafb-5b9680b53395", "717a3608b1874cc5bafb5b9680b53395"},
		{"717a3608b1874cc5bafb5b9680b53395", "717a3608-b187-4cc5-bafb-5b9680b53395", "717a3608b1874cc5bafb5b9680b53395"},
		{"717a3608b1874cc5bafb5b9680b53395?", "717a3608-b187-4cc5-bafb-5b9680b53395", "717a3608b1874cc5bafb5b9680b53395"},
		{"e5a735e3-3baa-458b-9889-93b55a54ee54", "e5a735e3-3baa-458b-9889-93b55a54ee54", "e5a735e33baa458b988993b55a54ee54"},
		{"fde5ac74-eea3-4527-8f00-4482710e1af3", "fde5ac74-eea3-4527-8f00-4482710e1af3", "fde5ac74eea345278f004482710e1af3"},
		{"about-e5a735e3-3baa-458b-9889-93b55a54ee54", "e5a735e3-3baa-458b-9889-93b55a54ee54", "e5a735e33baa458b988993b55a54ee54"},
		{".com/about-e5a735e3-3baa-458b-9889-93b55a54ee54", "e5a735e3-3baa-458b-9889-93b55a54ee54", "e5a735e33baa458b988993b55a54ee54"},
		{"About-d9ae0c6e7cad49a78e21d240cf2e3d04", "d9ae0c6e-7cad-49a7-8e21-d240cf2e3d04", "d9ae0c6e7cad49a78e21d240cf2e3d04"},
	}
	for _, tc := range success {
		if got := ParsePageID(tc.input); got != tc.uuid {
			t.Errorf("ParsePageID(%q) = %q, want %q", tc.input, got, tc.uuid)
		}
		if got := ParsePageIDForAPI(tc.input, true); got != tc.uuid {
			t.Errorf("ParsePageIDForAPI(%q, true) = %q, want %q", tc.input, got, tc.uuid)
		}
		if got := ParsePageIDForAPI(tc.input, false); got != tc.compact {
			t.Errorf("ParsePageIDForAPI(%q, false) = %q, want %q", tc.input, got, tc.compact)
		}
	}
	for _, input := range []string{
		"717A3608b1874CC5bafb5b9680b53395",
		"717A36",
		"",
		"notion.so/saasifysh/Twitter-Automation-Tool-267c0d1f1df8457f9b5c8f7efca16d83abc",
		"a267c0d1f1df8457f9b5c8f7efca16d83",
		"267c0d1f1df8457f9b5c8f7efca16d83a",
		"267c0d1f1%f8457f9b5c8f7efca16d83",
		"Twitter-Automation-Tool",
		"fde5ac74-eea3-4527-8f00-4482710e1af",
	} {
		if got := ParsePageID(input); got != "" {
			t.Errorf("ParsePageID(%q) = %q, want empty", input, got)
		}
		if got := ParsePageIDForAPI(input, true); got != "" {
			t.Errorf("ParsePageIDForAPI(%q, true) = %q, want empty", input, got)
		}
	}
	if got := ParsePageID(nil); got != "" {
		t.Errorf("ParsePageID(nil) = %q, want empty", got)
	}
}

func TestNormalizeBlockID(t *testing.T) {
	if got := NormalizeBlockID("1ad6e61cf82480c9a6c4d251043457d3"); got != "1ad6e61c-f824-80c9-a6c4-d251043457d3" {
		t.Fatalf("NormalizeBlockID compact = %q", got)
	}
	if got := NormalizeBlockID("block:icon"); got != "block:icon" {
		t.Fatalf("NormalizeBlockID fallback = %q", got)
	}
}
