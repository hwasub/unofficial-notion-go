#!/bin/sh
# Run from the module root. Compile examples without contacting Notion.
set -eu
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
awk -v dir="$dir" '
    /^```go$/ { file = dir "/example" ++n ".go"; next }
    /^```$/ { file = ""; next }
    file { print > file }
    END { if (!n || file) exit 1 }
' README.md CHANGELOG.md
for example in "$dir"/example*.go; do
    go build -o "$dir/sample" "$example"
done

# Check inline field names as well as complete Go programs.
{
    cat <<'GO'
package fields
import (
 "github.com/hwasub/unofficial-notion-go/ingest"
 "github.com/hwasub/unofficial-notion-go/notion"
 "github.com/hwasub/unofficial-notion-go/notionapi"
)
GO
    awk -F'`' '{
        for(i=2;i<=NF;i+=2) {
            ref=$i
            sub(/^(ingest|notion|notionapi)\./,"",ref)
            if (ref !~ /^(FetchRequest|FetchOptions|RequestLimits|RenderInput|PageOptions|PageWarnings|Snapshot)\.[A-Z][a-zA-Z]+$/) continue
            pkg=ref ~ /^Page/ ? "notionapi" : ref ~ /^RenderInput/ ? "notion" : "ingest"
            sub(/\./,"{}.",ref)
            print "var _ = (&" pkg "." substr(ref,1,index(ref,"}") ) ")" substr(ref,index(ref,"}")+1)
        }
    }' README.md CHANGELOG.md
} > "$dir/fields.go"
go build "$dir/fields.go"
