package ingest

import (
	"context"
	"fmt"
	"strings"
)

func ExampleRenderURL() {
	client := &fakePageClient{getPageRecordMap: recordMap(pageBlock(exampleID, "First page", nil))}
	html, err := RenderURL(context.Background(), "https://www.notion.so/"+exampleID, FetchOptions{Client: client})
	fmt.Println(strings.Contains(html, "First page"), err)
	// Output: true <nil>
}

func ExampleStandardLimits() {
	limits := RequestLimitsForRequest(FetchRequest{MaxAssets: 50}, StandardLimits())
	fmt.Println(limits.MaxAssets, limits.MaxBlocks)
	// Output: 50 5000
}
