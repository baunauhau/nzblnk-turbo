# nzblnk-turbo

A fast, small handler for [NZBLNK](https://nzblnk.github.io/) links. It searches the
Usenet headers directly and saves the NZB to a folder or hands it to SABnzbd.

**Status: under construction.** It is a reduced rebuild of the direct search of
[nzb-monkey-go](https://github.com/Tensai75/nzb-monkey-go) by Tensai75. Not affiliated with the NZBLNK project or with nzb-monkey-go.

## Install

Download the archive for your system, then run `nzblnk-turbo --install` (Linux), or
double-click the program (Windows) or the app (macOS). It replaces an earlier nzblnk
handler such as nzb-monkey-go and takes over its settings; `--uninstall` brings the
earlier handler back. Details, and how to send a debug log: [docs/INSTALL.md](docs/INSTALL.md).

## Layout

| Package | Task |
|---|---|
| `cmd/nzblnk-turbo` | entry point |
| `internal/app` | one request: link → sources in order → best NZB → target |
| `internal/ui` | the only package that writes to the terminal |
| `internal/engines` | direct search, NZBIndex, Binsearch behind one interface |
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
scripts/release.sh v0.1.0   # archives for Linux and Windows, programs for macOS, in dist/
```

The macOS app (`nzblnk-turbo.app`) needs macOS tools: `packaging/macos/build-app.sh`, run
by the release workflow (`.github/workflows/release.yml`) on a macOS runner.

## License

MIT, see `LICENSE`. Parts are taken from nzb-monkey-go (MIT, Tensai75).
