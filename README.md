# nzblnk-turbo

A fast, small handler for [NZBLNK](https://nzblnk.github.io/) links. It searches the
Usenet headers directly and saves the NZB to a folder or hands it to SABnzbd.

**Status: under construction.** It is a reduced rebuild of the direct search of
[nzb-monkey-go](https://github.com/Tensai75/nzb-monkey-go) by Tensai75. Not affiliated with the NZBLNK project or with nzb-monkey-go.

## Layout

| Package | Task |
|---|---|
| `cmd/nzblnk-turbo` | entry point |
| `internal/app` | one request: link → sources in order → best NZB → target |
| `internal/ui` | the only package that writes to the terminal |
| `internal/engines` | direct search, NZBIndex, Binsearch, Easynews behind one interface |
| `internal/nzb` | NZB assembly and completeness check |
| `internal/targets` | folder, SABnzbd |
| `internal/search` | direct search: planning, date lookup, scanner, overviews |
| `internal/index` | date cache and header index |
| `internal/pool`, `internal/nntp` | connection pool and NNTP client |
| `internal/config`, `internal/link`, `internal/platform` | configuration, link parsing, OS specifics |
| `internal/testkit` | fake NNTP server for tests |

Dependencies point downwards only; there is no global state.

## Build

```bash
go build ./cmd/nzblnk-turbo
go test -race ./...
```

## License

MIT, see `LICENSE`. Parts are taken from nzb-monkey-go (MIT, Tensai75).
