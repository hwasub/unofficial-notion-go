package notion

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"slices"

	"github.com/hwasub/unofficial-notion-go/internal/notionasset"
	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// ScrubSnapshotForStorage copies a snapshot, normalizes IDs and clears
// SignedURL fields and the record map's signed_urls entry. A signed Notion
// file URL stored as a complete value becomes its stable source, or an empty
// string if unavailable. Author text can still contain temporary URLs.
// A nil snapshot returns nil.
func ScrubSnapshotForStorage(snapshot *Snapshot) (*Snapshot, error) {
	if snapshot == nil {
		return nil, nil
	}
	out := *snapshot
	out.Errors = slices.Clone(snapshot.Errors)
	page := snapshot.Page
	recordMap, err := scrubRecordMapSignedURLs(page.RecordMap)
	if err != nil {
		return nil, err
	}
	page.RecordMap = recordMap
	page.PageID = NormalizeID(page.PageID)
	out.Page = page
	out.Assets = make([]AssetSnapshot, len(snapshot.Assets))
	for i, asset := range snapshot.Assets {
		clean := asset
		clean.BlockID = notionrecordmap.NormalizeAssetKey(clean.BlockID)
		clean.PageID = NormalizeID(clean.PageID)
		clean.SignedURL = ""
		clean.Source = notionasset.ForStorage(clean.Source)
		out.Assets[i] = clean
	}
	out.RootPageID = NormalizeID(out.RootPageID)
	return &out, nil
}

func scrubRecordMapSignedURLs(recordMap json.RawMessage) (json.RawMessage, error) {
	if len(recordMap) == 0 {
		return recordMap, nil
	}
	decoder := jsontext.NewDecoder(bytes.NewBuffer(recordMap))
	if first := decoder.PeekKind(); first != '{' && first != 'n' {
		return nil, errors.New("snapshot record map must be an object")
	}
	var clean bytes.Buffer
	clean.Grow(len(recordMap) + len(recordMap)/4 + 2)
	encoder := jsontext.NewEncoder(&clean, jsontext.AllowDuplicateNames(true), jsontext.EscapeForHTML(true), jsontext.EscapeForJS(true))
	for {
		level := decoder.StackDepth()
		parent, n := decoder.StackIndex(level)
		token, err := decoder.ReadToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		kind := token.Kind()
		if level == 0 && n != 0 {
			return nil, errors.New("multiple snapshot record maps")
		}
		if level > 128 && kind != '}' && kind != ']' {
			return nil, errors.New("snapshot exceeds storage nesting limit")
		}
		if kind == '"' {
			if parent == '{' && n%2 == 0 {
				if level == 1 && token.String() == "signed_urls" {
					if err := decoder.SkipValue(); err != nil {
						return nil, err
					}
					continue
				}
			} else if value := token.String(); value != "" {
				if source := notionasset.ForStorage(value); source != value {
					token = jsontext.String(source)
				}
			}
		}
		if err := encoder.WriteToken(token); err != nil {
			return nil, err
		}
	}
	return bytes.TrimSpace(clean.Bytes()), nil
}
