package notion

import (
	"errors"
	"testing"
)

func TestMissingPageIsMatchable(t *testing.T) {
	for _, raw := range []string{"", `{"block":{}}`} {
		_, err := RenderPage(RenderInput{PageID: "absent", RecordMap: []byte(raw)})
		if !errors.Is(err, ErrPageNotFound) {
			t.Errorf("missing page error: %v", err)
		}
	}
}
