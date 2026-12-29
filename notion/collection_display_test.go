package notion

import (
	"strings"
	"testing"
)

func TestCollectionNumberFormats(t *testing.T) {
	for format, want := range map[string]string{
		"number": "1234.5", "number_with_commas": "1,234.5", "percent": "123450%",
		"dollar": "$1,234.50", "euro": "€1,234.50", "pound": "£1,234.50", "yen": "¥1,234", "rupee": "₹1,234.50", "won": "₩1,234", "yuan": "CN¥1,234.50",
		"argentine_peso": "ARS 1,234.50", "baht": "฿1,234.50", "canadian_dollar": "C$1,234.50", "chilean_peso": "CLP 1,234", "colombian_peso": "COP 1,234",
		"danish_krone": "kr 1,234.50", "dirham": "AED 1,234.50", "forint": "Ft 1,234.50", "franc": "Fr 1,234.50", "hong_kong_dollar": "HK$1,234.50", "koruna": "Kč 1,234.50",
		"krona": "kr 1,234.50", "leu": "lei 1,234.50", "lira": "₺1,234.50", "mexican_peso": "MX$1,234.50", "new_taiwan_dollar": "NT$1,234.50", "new_zealand_dollar": "NZ$1,234.50", "norwegian_krone": "kr 1,234.50",
		"philippine_peso": "₱1,234.50", "peruvian_sol": "S/ 1,234.50", "rand": "R 1,234.50", "real": "R$1,234.50", "ringgit": "RM 1,234.50", "riyal": "SAR 1,234.50", "ruble": "₽1,234.50",
		"rupiah": "Rp 1,234", "shekel": "₪1,234.50", "singapore_dollar": "S$1,234.50", "uruguayan_peso": "$U 1,234.50", "zloty": "zł 1,234.50",
	} {
		if got := formatCollectionNumber(1234.5, format); got != want {
			t.Errorf("%s = %s want %s", format, got, want)
		}
	}
	for _, format := range []string{"yen", "won"} {
		if got := formatCollectionNumber(-0.126, format); strings.HasPrefix(got, "-") {
			t.Errorf("negative zero %s", got)
		}
	}
}

func TestCollectionDisplayValues(t *testing.T) {
	page := collectionPage{view: map[string]any{"type": "table"}, schema: map[string]any{
		"task":     map[string]any{"type": "auto_increment_id", "auto_increment_id": map[string]any{"prefix": "TASK"}},
		"calc":     map[string]any{"type": "formula", "formula": formulaCall("add", 0.1, 0.2)},
		"progress": map[string]any{"type": "number", "show_as": map[string]any{"type": "bar", "maxValue": 10, "color": "green", "showValue": true}},
		"percent":  map[string]any{"type": "formula", "formula": formulaCall("divide", 1, 4), "number_format": "percent", "show_as": map[string]any{"type": "ring", "maxValue": 1, "color": "blue", "showValue": false}},
	}, rows: []map[string]any{{"task": [][]string{{"12"}}, "progress": [][]string{{"12"}}}}}
	got, err := RenderPage(RenderInput{RecordMap: page.marshal(t), PageID: collectionPageRootID})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TASK-12", ">Untitled<", ">0.3<", "notion-progress--bar notion-progress--100 notion-color--green", "notion-progress--ring notion-progress--25 notion-color--blue", `aria-label="25%"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s", want)
		}
	}
	assertNotContains(t, got, ">25%<")
}

func TestCollectionCardFormat(t *testing.T) {
	p := collectionPage{view: map[string]any{"type": "gallery", "format": map[string]any{"gallery_cover_size": "small", "gallery_cover_aspect": "contain"}}, rows: []map[string]any{{}}}
	got, err := RenderPage(RenderInput{RecordMap: p.marshal(t), PageID: collectionPageRootID})
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, got, "notion-collection--small notion-collection--contain")
}

func TestCollectionLayout(t *testing.T) {
	for selector, rule := range map[string]string{
		".notion-collection-board__lane":       "min-width: 0;",
		".notion-collection-card":              "align-content: start;",
		".notion-property-number":              "white-space: nowrap;",
		":where(.notion-property-pill)":        "overflow-wrap: normal;",
		".notion-collection .notion-page-icon": "vertical-align: middle;",
	} {
		_, rest, _ := strings.Cut(StyleCSS(), "\n"+selector+" {")
		block, _, _ := strings.Cut(rest, "}")
		if !strings.Contains(block, rule) {
			t.Errorf("%s missing %s", selector, rule)
		}
	}
}

func TestCollectionMentionSeparators(t *testing.T) {
	rm, _, _ := rollupFixture(t)
	for _, kind := range []string{"u", "p"} {
		parts := richMentions(kind, databaseRowID, databaseRowID)
		parts[1] = []any{" , "}
		render := renderCollectionRelation
		if kind == "u" {
			render = renderCollectionPeople
		}
		got := render(parts, rm, RenderInput{})
		if !strings.Contains(got, "</span>, <span") {
			t.Errorf("%s separators = %s", kind, got)
		}
	}
}

func TestCollectionRelationOmitsUnavailableNames(t *testing.T) {
	rm, _, _ := rollupFixture(t)
	rm.Block[databaseRowID] = block{ID: databaseRowID, Type: "page", Properties: map[string]any{"title": []any{[]any{"Read"}}}}
	got := renderCollectionRelation(richMentions("p", databasePageID, databaseRowID, databaseBlockID), rm, RenderInput{})
	assertContains(t, got, "Read")
	assertContains(t, got, "2 linked pages")
	assertNotContains(t, got, ">Page<")
}
