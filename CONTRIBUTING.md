# Contributing

Read the [README](README.md) and [code of conduct](CODE_OF_CONDUCT.md).
Use the [private reporting process](SECURITY.md) for security problems.

For a bug, include the module version, your Go version and a minimal example
of the expected and actual behavior. Replace private page data and temporary
URLs with synthetic values. For a larger API change, describe the use case
and compatibility implications in an issue first.

## Development

Use Go 1.27.5 to match CI. The module uses the standard library. Keep tests
offline with fake clients, local HTTP servers and small sanitized fixtures.
Preserve the license and attribution of any reference data.

1. Add a test that reproduces the problem. Keep changes to fetching in
   `notionapi` or `ingest` and rendering in `notion`. Keep rendering offline.
2. Document exported names and preserve snapshot compatibility. Match renderer
   class changes in `notion/style.css`. Update both copies of `notion.js` together.
3. Run the checks below from the repository root. Install the staticcheck
   version from the [CI workflow](.github/workflows/ci.yml). Race tests need
   a supported platform with cgo and a C compiler.
4. For layout changes, check a narrow phone and desktop in both color schemes.
   Try keyboard navigation and print preview. Include the checks you ran and
   any visible behavior changes in your pull request.

```sh
gofmt -l .
go mod tidy -diff
go build ./...
scripts/check-docs.sh
go vet ./...
go test -race ./...
staticcheck ./...
```
