package notion

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/hwasub/unofficial-notion-go/internal/notionrecordmap"
)

// BuildPagePaths returns the PagePaths membership map for every page that can
// be linked from a normalized record map. The root maps to the empty path and
// every other page maps to its normalized ID, matching RenderInput's safe
// ResourceSlug routing contract. It includes page records (including database
// rows), full-page databases, alias targets, and rich-text page references. It
// applies the same default record map size limit as RenderPage.
func BuildPagePaths(rawRecordMap json.RawMessage, pageID string) (paths map[string]string, err error) {
	defer recoverRender(&err)
	rm, err := parseRecordMap(rawRecordMap, DefaultMaxRecordMapBytes)
	if err != nil {
		return nil, err
	}
	rootID := NormalizeID(pageID)
	if root, ok := rm.Block[rootID]; !ok || root.invalid {
		return nil, fmt.Errorf("%w: %q", ErrPageNotFound, pageID)
	}

	paths = map[string]string{rootID: ""}
	add := func(rawID string) {
		id, ok := normalizedPageID(rawID)
		if !ok || id == rootID || rm.deniedBlocks[id] {
			return
		}
		paths[id] = id
	}
	for id, blk := range rm.Block {
		if isPageBlock(blk.Type) {
			add(id)
		}
		if linkedID, ok := linkedPageID(blk); ok {
			add(linkedID)
		}
		if linkedID, ok := imageHyperlinkPageID(imageHyperlinkValue(blk.Format["image_hyperlink"])); ok {
			add(linkedID)
		}
		for _, candidate := range richTextSubpageLinkCandidates(blk.Properties) {
			add(candidate.PageID)
		}
	}
	return paths, nil
}

// DirectSubpageLinks returns the child pages directly linked from the page
// identified by pageID within rawRecordMap. It collects child pages, full-page
// databases, aliases and inline mentions or links to direct children,
// de-duplicating by normalized page ID and skipping the root itself. It returns
// an error if the record map cannot be parsed or the root page is missing, and
// refuses a record map that RenderPage refuses with its default limits.
func DirectSubpageLinks(rawRecordMap json.RawMessage, pageID string) (links []SubpageLink, err error) {
	defer recoverRender(&err)
	rm, err := parseRecordMap(rawRecordMap, DefaultMaxRecordMapBytes)
	if err != nil {
		return nil, err
	}
	rootID := NormalizeID(pageID)
	root, ok := rm.Block[rootID]
	if !ok || root.invalid {
		return nil, fmt.Errorf("%w: %q", ErrPageNotFound, pageID)
	}

	seen := map[string]struct{}{}
	out := make([]SubpageLink, 0)
	appendLink := func(linkID string, title string) {
		if !IsNormalizedID(linkID) || linkID == rootID {
			return
		}
		if _, exists := seen[linkID]; exists {
			return
		}
		seen[linkID] = struct{}{}
		out = append(out, SubpageLink{PageID: linkID, Title: firstNonBlank(title, "Page")})
	}
	walked := map[string]struct{}{}
	var walk func([]string, int)
	walk = func(ids []string, depth int) {
		if depth > maxRenderDepth {
			return
		}
		for _, rawID := range ids {
			id := NormalizeID(rawID)
			blk, ok := rm.Block[id]
			if !ok {
				continue
			}
			// Guard against block-content cycles (A.content=[B], B.content=[A]),
			// which would otherwise drive walk into unbounded recursion.
			if _, done := walked[id]; done {
				continue
			}
			walked[id] = struct{}{}
			if isPageBlock(blk.Type) || blk.Type == "alias" {
				linkID, ok := linkedPageID(blk)
				if _, exists := seen[linkID]; !ok || exists || linkID == rootID {
					continue
				}
				appendLink(linkID, firstNonBlank(plainText(pageTitleValue(rm, blk)), plainText(pageTitleValue(rm, rm.Block[linkID]))))
				continue
			}
			for _, candidate := range richTextSubpageLinkCandidates(blk.Properties) {
				if _, exists := seen[candidate.PageID]; exists {
					continue
				}
				target, ok := rm.Block[candidate.PageID]
				if !ok || !isPageBlock(target.Type) {
					continue
				}
				parentID := NormalizeID(target.ParentID)
				if parentID != "" && parentID != rootID {
					continue
				}
				appendLink(candidate.PageID, firstNonBlank(plainText(pageTitleValue(rm, target)), candidate.Title))
			}
			if blk.Type == "tab" {
				// Tabs render their content one level down; the tabs
				// themselves are not a rendered level.
				for _, tabID := range blk.Content {
					if tab, ok := rm.Block[NormalizeID(tabID)]; ok {
						walk(tab.Content, depth+1)
					}
				}
				continue
			}
			walk(blk.Content, depth+1)
		}
	}
	walk(root.Content, 0)
	return out, nil
}

func richTextSubpageLinkCandidates(properties map[string]any) []subpageLinkCandidate {
	if len(properties) == 0 {
		return nil
	}
	keys := make([]string, 0, len(properties))
	for key := range properties {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]subpageLinkCandidate, 0)
	for _, key := range keys {
		out = append(out, richTextValueSubpageLinkCandidates(properties[key])...)
	}
	return out
}

func richTextValueSubpageLinkCandidates(value any) []subpageLinkCandidate {
	raw, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]subpageLinkCandidate, 0)
	for _, part := range raw {
		arr, ok := part.([]any)
		if !ok || len(arr) < 2 {
			continue
		}
		label, _ := arr[0].(string)
		if notionrecordmap.Suggested(arr) {
			label = ""
		}
		out = append(out, decorationSubpageLinkCandidates(arr[1], label)...)
	}
	return out
}

func decorationSubpageLinkCandidates(decorations any, label string) []subpageLinkCandidate {
	raw, ok := decorations.([]any)
	if !ok {
		return nil
	}
	out := make([]subpageLinkCandidate, 0)
	for _, deco := range raw {
		item, ok := deco.([]any)
		if !ok || len(item) == 0 {
			continue
		}
		kind := stringValue(item[0])
		switch kind {
		case "a", "lm":
			if len(item) > 1 {
				if pageID, ok := notionPageIDFromLink(stringValue(item[1])); ok {
					out = append(out, subpageLinkCandidate{PageID: pageID, Title: mentionRawTextLabel(label)})
				}
			}
		case "p":
			if len(item) > 1 {
				if pageID, ok := normalizedPageID(stringValue(item[1])); ok {
					out = append(out, subpageLinkCandidate{PageID: pageID, Title: mentionRawTextLabel(label)})
				}
			}
		case "‣":
			if len(item) > 1 {
				href, mentionLabel := externalLinkMentionValue(item[1])
				if pageID, ok := notionPageIDFromLink(href); ok {
					out = append(out, subpageLinkCandidate{PageID: pageID, Title: firstNonBlank(mentionRawTextLabel(label), mentionRawTextLabel(mentionLabel))})
				}
			}
		}
	}
	return out
}
