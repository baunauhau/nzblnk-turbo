# FAQ

[Deutsche Version](FAQ.md)

The configuration file is `~/.config/nzblnk-turbo/nzblnk-turbo.conf` on Linux,
`~/Library/Application Support/nzblnk-turbo/nzblnk-turbo.conf` on macOS and
`%AppData%\nzblnk-turbo\nzblnk-turbo.conf` on Windows. Any text editor will do; changes
apply from the next link on.

## Configuration examples

### One server (default)

```ini
[sources]
order = "nzbindex, binsearch, directsearch"

[directsearch]
host = "news.example.com"
port = 563
ssl = true
username = "myname"
password = "secret"
connections = 20
```

The search engines are asked first, then the program searches the server itself. Keep
`connections` within your plan (a few less if SABnzbd downloads at the same time).

### A second server as a fallback (for example a block account)

```ini
[sources]
order = "nzbindex, binsearch, directsearch, directsearch.block"

[directsearch]
host = "news.example.com"
username = "myname"
password = "secret"
connections = 20

[directsearch.block]
host = "news.other-provider.example"
username = "blockname"
password = "blocksecret"
connections = 10
```

The block server is only asked when nothing complete was found before. That saves the
block account's volume: a search reads only subjects, but every search counts.

### Three servers

```ini
[sources]
order = "nzbindex, binsearch, directsearch, directsearch.eu, directsearch.block"

[directsearch]
host = "news.example.com"
username = "myname"
password = "secret"

[directsearch.eu]
host = "news-eu.example.org"
username = "secondname"
password = "secondsecret"
connections = 30

[directsearch.block]
host = "block.example.net"
username = "blockname"
password = "blocksecret"
connections = 8
hours = 24
```

### Direct search only, no search engines

```ini
[sources]
order = "directsearch, directsearch.block"
```

## Several servers

**How do I add a server?** A new section `[directsearch.<name>]`. You choose the name
after the dot (letters, digits, `-` and `_`), for example `block`, `eu`, `backup`. It shows
in the messages: "Searching Direct search (block) …". Any number of servers is possible.

**What goes into the section?** `host`, and usually `username` and `password`. Everything
else comes from `[directsearch]`: `port`, `ssl`, `connections`, `hours`, `forward_hours`,
`date_cache`, `header_index`, `header_index_max_mb`. Whatever the server needs differently
goes into its section. User name and password are deliberately *not* taken over: they
belong to each provider.

**In which order are they searched?** In the order of `order` under `[sources]`. Every
further server has to be listed there, so you decide which server is asked first and which
only as a last resort. Without an `order`: the search engines, `directsearch`, then the
further servers in the order of the file.

**My second server is not used. Why?**
- It is not in `order`. The program then says at the start: "[directsearch.block] is not
  in [sources] order: not used".
- A server before it already found the complete post. Further servers are only asked
  while nothing complete has been found.
- A typo in the name: `order` names `directsearch.blok`, the section is
  `[directsearch.block]`. The program then reports "there is no section …" and does not
  start.

**How do I test a further server?** It is normally only asked when nothing complete was
found before, so try it alone:

```bash
nzblnk-turbo --sources directsearch.block --dry-run -s "<header>" -g alt.binaries.test -d 01.12.2026
```

`--sources` replaces the order for this one run, `--dry-run` only searches and neither
saves nor sends the NZB. If the server lacks parts, the result shows it (for example
"18/18 files, 5743/6130 segments"): it does not have the complete post.

**Are the servers searched at the same time?** No, one after the other. Each one gets its
own connections (`connections`), so no plan is exceeded.

**Why is the second server often done in seconds?** When a source before it found part of
the post (another server, or NZBIndex or Binsearch with an incomplete NZB), the program
knows when the files were posted. The next server then reads only around that time (6
hours before and after) instead of the whole window around the date of the link. A link
without a date gets its date this way too, and the date prompt is skipped. If that finds
nothing complete either, the program offers, as usual, to search a window twice as large.

**What is saved in the end?** The best NZB of all sources: complete before incomplete,
then the one with the fewest missing parts. Parts from different servers are not (yet)
merged into one NZB.

**What about the date cache and the header index?** Both are kept per server (by `host`),
because article numbers differ between providers. Two accounts with the same provider and
the same `host` share them, which is correct.

**The server reports too many connections.** At the end you see, for example: "The server
of [directsearch.block] allowed only 8 of the 10 configured connections". Set
`connections` in that very section to the number given.

## Debug log and privacy

**How do I get a debug log?** Run with `--debug`, or set `debug = true` under
`[general]`. The window shows the path of the log. More in [INSTALL.md](INSTALL.md#something-does-not-work).

**Are my credentials in the log?** No. Replaced with `***`: the user names and passwords
of all servers, the SABnzbd API key and Basic auth, the extraction password of the link and
a title of its own, also URL-encoded, quoted or HTML-escaped. Header, groups, date and
server name stay, so a problem can be traced with the log. Values shorter than 3 characters
are not replaced, because that would break ordinary text.

## Search

**What do `hours` and `forward_hours` mean?** The direct search reads this many hours
before and after the date of the link (72 each by default). It reads outward from the
date, so a post near its date is found fast even in a large window.

**The link has no date.** The program asks for a date for 5 seconds. Without one it
searches the last 72 hours. If a source before found part of the post, its date is used and
nothing is asked.

**Warning "the link has 2 different headers (h=)".** The link holds more than one header.
Only the first is searched. See [links.md](links.md).

## Installation

**How do I get rid of nzblnk-turbo?** `nzblnk-turbo --uninstall` restores the earlier
handler (or removes its own entry if there was none) and deletes the program.
`--unregister` does the same for the handler but keeps the program. Configuration, caches
and logs stay. More in [INSTALL.md](INSTALL.md#uninstall).
