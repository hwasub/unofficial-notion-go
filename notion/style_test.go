package notion

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestStyleCSSIsSelfContained(t *testing.T) {
	css := StyleCSS()
	if strings.TrimSpace(css) == "" {
		t.Fatal("StyleCSS returned empty stylesheet")
	}
	// The embedded stylesheet must never reach out to the network.
	if strings.Contains(css, "@import") {
		t.Fatal("StyleCSS must not contain @import rules")
	}
	for _, selector := range []string{
		".notion-body",
		":root[data-theme='dark']",
		"@media (prefers-color-scheme: dark)",
		"@media print",
		".notion-embed--youtube iframe",
		".notion-embed--spotify iframe",
	} {
		if !strings.Contains(css, selector) {
			t.Fatalf("StyleCSS missing %q", selector)
		}
	}
	// Long code lines must scroll inside the pre, not the whole block (which
	// would drag the header bar and caption along).
	if !strings.Contains(css, ".notion-code pre {\n  overflow-x: auto;") {
		t.Fatal("StyleCSS: .notion-code pre must be the horizontal scroll container")
	}
}

func TestStyleLayout(t *testing.T) {
	css := StyleCSS()
	for name, pattern := range map[string]string{
		"nested synced block": `\.notion-synced-block\s*\{[^}]*grid-template-columns: minmax\(0, 1fr\);`,
		"lane width":          `\.notion-collection-board__lane\s*\{[^}]*min-width: 0;`,
		"divider":             `\.notion-body hr\s*\{[^}]*width: 100%;[^}]*border-top:`,
		"stacked columns":     `(?s)@media \(max-width: 640px\).*?\.notion-column-list\s*\{[^}]*flex-direction: column;`,
		"narrow lists":        `(?s)@media \(max-width: 640px\).*?\.notion-collection-list__item\s*\{[^}]*grid-template-columns: 1fr;`,
		"border box":          `\.notion-body \*[^{}]*\{[^}]*box-sizing: border-box;`,
		"title direction":     `\.notion-body h1\.notion-page-title\s*\{[^}]*unicode-bidi: plaintext;`,
		"list gutter":         `\.notion-body li\[dir="auto"\]\s*\{[^}]*margin-inline-start: var\(--space-6\);`,
		"marker":              `\.notion-toggle-heading > summary\s*\{[^}]*list-style-position: inside;`,
		"contained database":  `\.notion-collection \.notion-table-wrap\s*\{[^}]*width: var\(--notion-table-width, 100%\);`,
		"inline code":         `\.notion-body :not\(pre\) > code\s*\{[^}]*background:`,
		"media link":          `\.notion-body \.notion-media__link[^{}]*\{[^}]*border-bottom: 0;`,
		"hidden tabs":         `\.notion-tab-panel\[hidden\]\s*\{\s*display: none;`,
		"hidden viewer":       `\.collection-lightbox\[hidden\]\s*\{\s*display: none;`,
		"printed tabs":        `(?s)@media print.*?\.notion-tab-panel\[hidden\]\s*\{\s*display: grid;`,
		"printed details":     `\.notion-body details::details-content\s*\{\s*content-visibility: visible;`,
	} {
		if !regexp.MustCompile(pattern).MatchString(css) {
			t.Errorf("missing %s", name)
		}
	}
	if regexp.MustCompile(`(?m)^\s*:root[^\n{]*\s*\{`).MatchString(css) {
		t.Error("theme must not style :root")
	}
	for _, stale := range []string{".public-reader", ".reader__", ".notion-page-list", ".notion-state", "--type-", "--topbar-h"} {
		if strings.Contains(css, stale) {
			t.Errorf("unexpected host style %s", stale)
		}
	}
}

// Cross-check actual fixture output and the literals for rarer blocks. Check
// the reverse direction too, including classes constructed from data.
func TestStyleClassCoverage(t *testing.T) {
	css := StyleCSS()
	selectors := map[string]bool{}
	for _, m := range regexp.MustCompile(`\.(notion-[\w-]+)`).FindAllStringSubmatch(css, -1) {
		selectors[m[1]] = true
	}
	emitted := map[string]bool{}
	fixtures, err := filepath.Glob("testdata/reference/*.json")
	if err != nil || len(fixtures) == 0 {
		t.Fatalf("reference fixtures: %v", err)
	}
	for _, file := range fixtures {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var fixture struct {
			PageID    string          `json:"page_id"`
			RecordMap json.RawMessage `json:"record_map"`
		}
		if err := json.Unmarshal(raw, &fixture); err != nil {
			t.Fatal(err)
		}
		got, err := RenderPage(RenderInput{PageID: fixture.PageID, RecordMap: fixture.RecordMap, PageURLs: referencePageURLs(t, fixture.RecordMap)})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(` class="([^"]+)"`).FindAllStringSubmatch(got, -1) {
			for _, name := range strings.Fields(m[1]) {
				if strings.HasPrefix(name, "notion-") {
					emitted[name] = true
				}
			}
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	classes := regexp.MustCompile(`(?:^|["\x60 ])(notion-[\w-]+)`)
	prefixes := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range classes.FindAllStringSubmatch(string(raw), -1) {
			if strings.HasSuffix(m[1], "-") || m[1] == "notion-toggle-heading--h" {
				prefixes[m[1]] = true
			} else {
				emitted[m[1]] = true
			}
		}
	}
	// These modifiers identify data or state. Their base class carries the layout.
	metadata := regexp.MustCompile(`^notion-(block-with-children|bookmark|button|collection|collection-card|collection-calendar__day|collection-view-panel|embed|external-object(-mention)?|file|media|toggle-heading)--[\w-]+$`)
	for name := range emitted {
		base, _, _ := strings.Cut(name, "--")
		if !selectors[name] && !(metadata.MatchString(name) && selectors[base]) {
			t.Errorf("missing style for %s", name)
		}
	}
	for name := range selectors {
		if emitted[name] || name == "notion-body-wrap" || name == "notion-tabs--enhanced" {
			continue
		}
		if !dynamicSelector(name, prefixes) {
			t.Errorf("no emitter for %s", name)
		}
	}
}

func dynamicSelector(name string, prefixes map[string]bool) bool {
	for prefix, values := range map[string]string{
		"notion-color--":               "gray brown orange yellow green blue purple pink red teal",
		"notion-toc__item--level-":     "2 3 4 5",
		"notion-toggle-heading--h":     "1 2 3 4 5",
		"notion-collection--":          "small large contain",
		"notion-progress--":            "bar ring 0 5 10 15 20 25 30 35 40 45 50 55 60 65 70 75 80 85 90 95 100",
		"notion-tab-button__icon--":    "board calendar gallery list table timeline",
		"notion-property-head__icon--": "checkbox created_by created_time date email files formula last_edited_by last_edited_time multi_select number person phone_number relation rollup select status text title url",
		"notion-media--":               "center right",
		"notion-embed--":               "airtable codepen drive excalidraw figma gist loom maps miro pdf replit soundcloud spotify tella typeform vimeo wistia youtube",
	} {
		if suffix, ok := strings.CutPrefix(name, prefix); ok && prefixes[prefix] {
			if prefix == "notion-color--" {
				suffix = strings.TrimSuffix(suffix, "-background")
			}
			return slices.Contains(strings.Fields(values), suffix)
		}
	}
	return false
}

func TestFragmentScrollTargets(t *testing.T) {
	for _, selector := range []string{"h4, h5, .notion-toggle-heading)[id]", ".notion-column > h5:first-child", ".notion-anchor + *"} {
		if !strings.Contains(StyleCSS(), selector) {
			t.Error(selector)
		}
	}
}
