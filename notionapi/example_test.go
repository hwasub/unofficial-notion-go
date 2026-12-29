package notionapi_test

import (
	"fmt"
	"time"

	"github.com/hwasub/unofficial-notion-go/notionapi"
)

func ExampleRetryAfterToMS() {
	fmt.Println(notionapi.RetryAfterToMS("7", time.Unix(0, 0)))
	// Output: 7000
}
