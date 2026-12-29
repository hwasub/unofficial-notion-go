package notion

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"strings"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// Decode the schema in source order for pages without an explicit order.
type orderedSchema struct {
	fields map[string]collectionProperty
	order  []string
}

func (schema *orderedSchema) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	*schema = orderedSchema{}
	if d.PeekKind() != '{' {
		return d.SkipValue()
	}
	if _, err := d.ReadToken(); err != nil {
		return err
	}
	schema.fields = make(map[string]collectionProperty)
	for d.PeekKind() != '}' {
		key, err := d.ReadToken()
		if err != nil {
			return err
		}
		if d.PeekKind() != '{' {
			if err := d.SkipValue(); err != nil {
				return err
			}
			continue
		}
		id := key.String()
		var value collectionProperty
		if err := jsonv2.UnmarshalDecode(d, &value); err != nil {
			return err
		}
		if _, exists := schema.fields[id]; !exists {
			schema.order = append(schema.order, id)
		}
		schema.fields[id] = value
	}
	_, err := d.ReadToken()
	return err
}

// Roles, icons and page visibility settings do not require arithmetic.
// Keep numbers as tokens so even a malformed value outside float64's
// range reaches the field's normal type check.
type collectionMetadata struct{ value any }

func (m *collectionMetadata) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewBuffer(data))
	decoder.UseNumber()
	return decoder.Decode(&m.value)
}

func (c *collection) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	type plain collection
	start := d.InputOffset()
	raw := struct {
		*plain
		Role   collectionMetadata `json:"role"`
		Icon   collectionMetadata `json:"icon"`
		Format collectionMetadata `json:"format"`
		Schema orderedSchema      `json:"schema"`
	}{plain: (*plain)(c), Role: collectionMetadata{value: ""}}
	if err := jsonv2.UnmarshalDecode(d, &raw); err != nil {
		return err
	}
	if notionrecordmap.DeniedRole(raw.Role.value) {
		*c = collection{Role: "none"}
		return nil
	}
	c.Role, _ = raw.Role.value.(string)
	c.Icon = raw.Icon.value
	c.bytes = int(d.InputOffset() - start)
	c.Format, _ = raw.Format.value.(map[string]any)
	c.Schema, c.SchemaOrder = raw.Schema.fields, raw.Schema.order
	return nil
}

func renderRowProperties(out *strings.Builder, rm recordMap, row block, input RenderInput) {
	if !input.ShowRowProperties || row.Type != "page" || row.ParentTable != "collection" {
		return
	}
	coll, ok := rm.Collection[NormalizeID(row.ParentID)]
	if !ok {
		return
	}
	order, hidden := notionrecordmap.PageProperties(coll.Format)
	var properties []string
	for _, id := range append(order, coll.SchemaOrder...) {
		schema, exists := coll.Schema[id]
		if !exists || hidden[id] || id == "title" || schema.Type == "title" {
			continue
		}
		hidden[id] = true
		switch schema.Type {
		case "created_time", "last_edited_time", "formula", "rollup":
		default:
			if collectionPropertyValueEmpty(row.Properties[id]) {
				continue
			}
		}
		properties = append(properties, id)
	}
	renderCollectionInlineProperties(out, rm, row, coll, properties, input)
}

func (v *collectionView) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	type plain collectionView
	start := d.InputOffset()
	raw := struct {
		*plain
		Format any `json:"format"`
	}{plain: (*plain)(v)}
	err := jsonv2.UnmarshalDecode(d, &raw)
	v.bytes = int(d.InputOffset() - start)
	if err != nil {
		*v = collectionView{Role: v.Role, Type: "unsupported", bytes: v.bytes}
		return nil
	}
	v.Format, _ = raw.Format.(map[string]any)
	return nil
}
