# nzblnk-turbo

A fast, small handler for [NZBLNK](https://nzblnk.github.io/) links. It searches the
Usenet headers directly and saves the NZB to a folder or hands it to SABnzbd or NZBGet.

It started as a faster direct search for
[nzb-monkey-go](https://github.com/Tensai75/nzb-monkey-go) by Tensai75 and is now a
reduced, rebuilt standalone program. Not affiliated with the NZBLNK project or with
nzb-monkey-go. If you want to keep nzb-monkey-go with all its features, the faster direct
search is also available as a fork:
[baunauhau/nzb-monkey-go](https://github.com/baunauhau/nzb-monkey-go) (branch `turbo`).

**Status:** [Released](https://github.com/baunauhau/nzblnk-turbo/releases/latest). In daily use on Linux, tested on macOS (Apple
silicon); Windows builds and passes the tests, but has not yet been tried on a real machine.

## Install

Download the archive for your system, then run `nzblnk-turbo --install` (Linux),
unzip into a folder of your choice and double-click the program there (Windows; like
nzb-monkey-go, all its files stay in that folder), or drag the app from the disk image to Applications
and open it (macOS). It replaces an earlier nzblnk handler such as nzb-monkey-go and takes
over its settings; `--uninstall` brings the earlier handler back. Details, and how to
send a debug log: [docs/INSTALL.md](docs/INSTALL.md). Which links it reads: [docs/links.md](docs/links.md). Easynews as a source: [docs/easynews.md](docs/easynews.md).
Questions and configuration examples, also for several servers: [FAQ (Deutsch)](docs/FAQ.md) ·
[FAQ (English)](docs/FAQ.en.md).

## How fast?

Time from clicking the link to the finished NZB, for the direct search on the Usenet
server (the search engines NZBIndex and Binsearch answer in well under a second when they
know a post). nzblnk-turbo the mean of two runs in the night of 26 December 2026;
nzb-monkey-go the mean of one run in the night of 25 and one in the night of 26 December.
All with the same time window (the day of the link ±12 hours), one large provider, 40
connections, 100 Mbit/s line, the programs one right after the other. All programs built
identical NZBs.

| Post (size, groups, posted) | nzb-monkey-go | **nzblnk-turbo** | **nzblnk-turbo, caches filled** |
|---|---|---|---|
| ~107 MB, 3 groups, December 2026 | 72 s | **6.6 s** (11×) | **2.5 s** (29×) |
| ~140 MB, 3 groups, January 2026 | 107 s | **12.9 s** (8×) | **1.3 s** (82×) |
| ~100 GB (252,321 segments), 2 groups, December 2026 | 1,053 s | **33.2 s** (32×) | **20.6 s** (51×) |
| ~7.8 GB, 1 group, October 2021 | 910 s | **21.0 s** (43×) | **12.2 s** (75×) |
| ~7.6 GB, 1 group, March 2017 | 336 s | **17.5 s** (19×) | **5.3 s** (63×) |

- **8–43× faster than nzb-monkey-go, 29–82× with filled caches**: new and old, small and
  large posts all gain.
- **About 170–630× less data** per search, see the table below.
- "Caches filled" is the second search in groups the program has searched before: it
  remembers where each day starts in a group, and where post names were seen. Old posts
  gain the most.
- The times of nzb-monkey-go include a 3 s countdown at the end.
- How fast the provider answers changes with the time of day; on other days the same
  searches took between about half and twice the times above. Compare only
  times taken close together.

Data received per search (whole machine, approximate; nzb-monkey-go in the night of 25
December, nzblnk-turbo on the same day in the afternoon):

| Post | nzb-monkey-go | **nzblnk-turbo** | **nzblnk-turbo, caches filled** | Finished NZB |
|---|---|---|---|---|
| ~107 MB, December 2026 | 509 MB | **3 MB** | **< 1 MB** | 33 KB |
| ~140 MB, January 2026 | 922 MB | **5 MB** | **3 MB** | 42 KB |
| ~100 GB, December 2026 | 9.2 GB | **51 MB** | **42 MB** | 27.5 MB |
| ~7.8 GB, October 2021 | 8.2 GB | **13 MB** | **11 MB** | 2.1 MB |
| ~7.6 GB, March 2017 | 3.9 GB | **13 MB** | **13 MB** | 2.1 MB |

nzb-monkey-go reads the full overview of every article in the time window; nzblnk-turbo
reads only the subjects, compressed, and stops when the post is complete. The last
column is the size of the NZB file itself: for the large posts, nzblnk-turbo with filled
caches receives only 1.5–6 times that.

The program has about 5,400 lines of Go (plus 3,000 lines of tests), nzb-monkey-go about
4,700: the new search, the own NNTP client and the caches need more than they did there,
while unused targets and search engines are gone.

## What makes it fast

nzb-monkey-go reads the complete overview (`XOVER`, about 270 bytes per article) of every
article in the time window, uncompressed, from the oldest article to the newest, and always
to the end. In a busy group that is millions of lines and gigabytes per search.
nzblnk-turbo changes this in eight steps. The savings given are measured where a number is
stated with its case, and otherwise estimates for a typical search.

1. **Only the subjects, compressed.** To recognise a post, the subject is enough
   (`XHDR Subject`, about 80 bytes instead of 270), and the server sends it compressed
   (about 8 bytes per subject). *Saves about 97 % of the data; 20,000 subjects take 0.64 s
   instead of 7.85 s.* The full overview lines are fetched only for the articles of the
   post itself. Servers without `XFEATURE COMPRESS` but with `XZHDR`/`XZVER` are read
   compressed that way. Commands, formats and measurements:
   [docs/compression.md](docs/compression.md).
2. **Start at the date, read outward.** The program turns the date of the link into an
   article number with a few parallel probes (a few seconds), then reads 2,500-article
   chunks in order of their distance to it. *A post near its date is reached in seconds
   instead of after the whole window.*
3. **Stop when complete.** The subjects carry file and part counters
   (`[3/13] … (12/40)`). As soon as every part of every file is found, the search ends.
   *Saves everything after the post: the ~107 MB post was complete in the first of its
   three groups, so the other two were not read at all.*
4. **Battleship probing.** In a large window, all connections first read small samples
   on a coarse grid. Large posts span millions of articles, so a sample hits them long
   before the outward scan would. *A large post 43.5 M articles from the start: 20 s
   instead of 3 min 52 s.*
5. **Slow requests are taken over.** A chunk that receives nothing for a few seconds gets
   a second copy on another connection, starting after the last line received; whichever
   finishes first wins. *Measured: 30–100 % more subjects per second; the overview phase
   of the ~100 GB post went from 39–66 s to 12–22 s.* Chunks that keep failing are split
   and read again in pieces before they are given up.
6. **A workaround for a server bug.** One large provider sometimes leaves compressed
   answers unfinished. The program uses the compression mode in which the server marks the
   end itself, checks every answer, and requests a cut answer again.
   *Without it, searches hang or lose lines.*
7. **Remembering.** A date cache keeps, per group and day, where the articles start; the
   next search skips the date lookup. A local index remembers when and in which group
   post names were seen (10 bytes a name), so a repost or a post with a wrong date in the
   link is found at once. *The ~107 MB post: 6.2 s → 1.3 s.* Both grow by themselves
   during normal searches and stay small: a few MB after weeks of daily use.
8. **Asking before searching wider, and reading only what is new.** If the window held no
   complete post, the program offers once to search a window twice as large (yes after 5
   seconds) and then reads only the new edges. *Measured: 361,000 instead of 1.14 M
   articles, 18.8 s instead of 38.8 s.*
9. **Several servers.** Further servers (`[directsearch.<name>]`, for example a block
   account) are searched one after the other, in the order you set, only while nothing
   complete was found. When a source before found part of the post, the next one reads
   only around the time its files were posted, not the whole window.
   Examples: [docs/FAQ.en.md](docs/FAQ.en.md).

It also adapts to the provider: if the server refuses connections (because another
program uses some, or the configured number is above the plan), it uses only as many as
the server allows and says so at the end. A connection it cuts off itself (a slow request
taken over, the search finished) still counts on the server for a moment, so its place is
kept free for a few seconds before a new one is opened; refusals in that moment are
retried soon and not reported.

A SABnzbd or NZBGet that downloads from the same provider is paused while the direct
search reads (with a timer, so it resumes by itself after 5 minutes if nzblnk-turbo
crashes) and resumed right after; a pause by hand is left alone. With
`pause_downloader = false` the search takes only the connections the downloader leaves.
The local index never pauses it and also takes only the rest.

## Layout

| Package | Task |
|---|---|
| `cmd/nzblnk-turbo` | entry point |
| `internal/app` | one request: link → sources in order → best NZB → target |
| `internal/ui` | the only package that writes to the terminal |
| `internal/engines` | direct search, NZBIndex, Binsearch, NZBKing, Easynews behind one interface |
| `internal/nzb` | NZB assembly and completeness check |
| `internal/targets` | folder, SABnzbd, NZBGet |
| `internal/search` | direct search: planning, date lookup, scanner, overviews |
| `internal/index` | date cache (and the old header index, converted once) |
| `internal/tiles` | the local index: names by group and minute |
| `internal/share` | several nzblnk-turbo programs on one server: turns and connections |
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
